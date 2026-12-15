import assert from 'node:assert/strict';
import test from 'node:test';
import { loadApplicationInventory, loadApplicationCatalog, loadPlatformSnapshot, loadApplicationActivitySnapshot, loadTopologySnapshot, loadClusterSummarySnapshot } from './platform-snapshots.ts';
import { buildDRTopology } from '../features/clusters/dr-topology.ts';
import { writeStoredAuthSession } from '../auth/session.ts';
import { scopedResourceSetter } from './resource-scope.ts';
import { listApplications, updateApplicationProtection } from '../api/applications.ts';

const deferred = () => { let resolve; const promise = new Promise(done => { resolve = done; }); return { promise, resolve }; };
const response = body => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });

test('application inventory and activity do not fan out historical tasks', async t => {
  setup(t);
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    if (path === '/api/v1/protection-plans') return response({ items: [{ id: 'plan', latestSyncTaskId: 'historical-backup', latestRecoveryTaskId: 'historical-drill' }] });
    return response({ items: [] });
  });
  await loadPlatformSnapshot(() => true, undefined, false, undefined, true);
  await loadApplicationActivitySnapshot(() => true, false, true);
  assert.equal(paths.filter(path => path.startsWith('/api/v1/tasks')).length, 0);
});

test('first Application DR inventory excludes catalogs and history', async t => {
  setup(t);
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    return response({ items: [{ id: path }] });
  });
  const published = [];
  const inventory = await loadApplicationInventory(() => true, new AbortController().signal, clusters => published.push(clusters));
  assert.deepEqual(paths, ['/api/v1/clusters', '/api/v1/applications', '/api/v1/protection-plans']);
  assert.deepEqual(published, [inventory.clusters]);
  assert.equal(inventory.applications[0].id, '/api/v1/applications');
  assert.equal(inventory.plans[0].id, '/api/v1/protection-plans');
});

test('an Application DR catalog failure leaves other resources available', async t => {
  setup(t);
  globalThis.fetch.mock.mockImplementation(async path =>
    path === '/api/v1/policies'
      ? new Response('{}', { status: 503 })
      : response({ items: [{ id: path }] }));
  const [storage, policies, tags] = await loadApplicationCatalog(new AbortController().signal);
  assert.equal(policies.status, 'rejected');
  assert.deepEqual(storage, { status: 'fulfilled', value: [{ id: '/api/v1/storage-repositories' }] });
  assert.deepEqual(tags, { status: 'fulfilled', value: [{ id: '/api/v1/tags' }] });
});

test('cluster namespace details read persisted inventory without requesting an agent scan', async t => {
  setup(t);
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    return response({ items: [{ id: 'namespace', clusterId: 'target-cluster', namespace: 'demo' }] });
  });
  const result = await listApplications(false, 'target-cluster');
  assert.equal(result.items[0].namespace, 'demo');
  assert.deepEqual(paths, ['/api/v1/applications?clusterId=target-cluster']);
  paths.length = 0;
  await listApplications();
  assert.deepEqual(paths, ['/api/v1/applications']);
});

test('DR entry skips recovery history and lightweight activity preserves unloaded points', async t => {
  setup(t);
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    return response({ items: [] });
  });
  await loadPlatformSnapshot(() => true, undefined, false, undefined, true);
  const activity = await loadApplicationActivitySnapshot(() => true, false, true, false);
  assert.equal(activity.restorePoints, null);
  assert.equal(paths.some(path => /\/tasks|\/restore-points|cache-settings|inventory-requests/.test(path)), false);
  assert.ok(paths.includes('/api/v1/applications'));
  assert.ok(paths.includes('/api/v1/protection-plans'));
});

test('namespace inventory is published before slow activity and restore-point history', async t => {
  setup(t);
  const pending = deferred();
  const published = deferred();
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    if (path.startsWith('/api/v1/tasks?') || path.startsWith('/api/v1/restore-points?')) { await pending.promise; return response({ items: [] }); }
    if (path === '/api/v1/applications') return response({ items: [{ id: 'app', clusterId: 'cluster', namespace: 'demo' }] });
    if (path === '/api/v1/clusters') return response({ items: [{ id: 'cluster' }] });
    if (path === '/api/v1/protection-plans') return response({ items: [{ id: 'plan', appIds: ['app'] }] });
    return response({ items: [] });
  });
  const snapshot = loadPlatformSnapshot(() => true, undefined, false, inventory => published.resolve(inventory));
  const inventory = await published.promise;
  assert.equal(inventory.applications[0].namespace, 'demo');
  assert.equal(inventory.plans[0].id, 'plan');
  assert.equal(paths.filter(path => path === '/api/v1/applications').length, 1);
  pending.resolve();
  assert.equal((await snapshot).applications[0].id, 'app');
});

test('late namespace inventory is not published after the session changes', async t => {
  setup(t);
  const pending = deferred();
  let current = true;
  const published = [];
  globalThis.fetch.mock.mockImplementation(async path => path === '/api/v1/applications' ? pending.promise : response({ items: [] }));
  const snapshot = loadPlatformSnapshot(() => current, undefined, false, inventory => published.push(inventory));
  current = false;
  pending.resolve(response({ items: [{ id: 'old' }] }));
  assert.equal(await snapshot, null);
  assert.deepEqual(published, []);
});

function setup(t) {
  const storage = new Map();
  const oldStorage = globalThis.localStorage;
  const oldWindow = globalThis.window;
  globalThis.localStorage = { getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) };
  globalThis.window = { dispatchEvent: () => {} };
  t.after(() => { globalThis.localStorage = oldStorage; globalThis.window = oldWindow; });
  const signIn = token => writeStoredAuthSession({ user: { email: 'snapshot-test' }, session: { token, expiresAt: new Date(Date.now() + 60000).toISOString() } });
  signIn('snapshot-session-1');
  t.mock.method(globalThis, 'fetch', async () => response({ items: [] }));
  return signIn;
}

test('session replacement during pointed-task lookup discards the entire old snapshot', async t => {
  const signIn = setup(t);
  const started = deferred();
  const pending = deferred();
  let owner = 'snapshot-session-1';
  const headers = [];
  globalThis.fetch.mock.mockImplementation(async (path, options) => {
    headers.push(options.headers.Authorization);
    if (path === '/api/v1/protection-plans') return response({ items: [{ id: 'plan', latestSyncTaskId: 'pointed-task' }] });
    if (path === '/api/v1/tasks/pointed-task') { started.resolve(); return pending.promise; }
    return response({ items: [] });
  });
  const snapshot = loadApplicationActivitySnapshot(() => owner === 'snapshot-session-1');
  await started.promise;
  owner = 'snapshot-session-2';
  signIn(owner);
  pending.resolve(response({ id: 'pointed-task', status: 'running' }));
  assert.equal(await snapshot, null);
  assert.ok(headers.every(header => header === 'Bearer snapshot-session-1'));
});

test('scope expiry during the initial batch prevents dependent task lookups', async t => {
  setup(t);
  const started = deferred();
  const pending = deferred();
  const paths = [];
  let current = true;
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    if (path === '/api/v1/protection-plans') return response({ items: [{ latestRecoveryTaskId: 'old-task' }] });
    if (path.startsWith('/api/v1/tasks?')) { started.resolve(); return pending.promise; }
    return response({ items: [] });
  });
  const snapshot = loadApplicationActivitySnapshot(() => current);
  await started.promise;
  current = false;
  pending.resolve(response({ items: [] }));
  assert.equal(await snapshot, null);
  assert.equal(paths.some(path => path === '/api/v1/tasks/old-task'), false);
});

test('late partial cluster results cannot populate an expired session', async t => {
  setup(t);
  const pending = deferred();
  let current = true;
  const partial = [];
  globalThis.fetch.mock.mockImplementation(async path => path === '/api/v1/clusters' ? pending.promise : response({ items: [] }));
  const snapshot = loadPlatformSnapshot(() => current, items => partial.push(items));
  current = false;
  pending.resolve(response({ items: [{ id: 'old-cluster', name: 'Old workspace' }] }));
  assert.equal(await snapshot, null);
  assert.deepEqual(partial, []);
});

test('persisted plan pointers hydrate tasks omitted by the bounded summary query', async t => {
  setup(t);
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    if (path === '/api/v1/protection-plans') return response({ items: [{ id: 'plan', latestSyncTaskId: 'recent', latestRecoveryTaskId: 'older-recovery' }] });
    if (path.startsWith('/api/v1/tasks?')) return response({ items: [{ id: 'recent', status: 'running' }] });
    if (path === '/api/v1/tasks/older-recovery') return response({ id: 'older-recovery', status: 'succeeded' });
    return response({ items: [] });
  });
  const snapshot = await loadApplicationActivitySnapshot(() => true);
  assert.deepEqual(snapshot.tasks.map(task => task.id), ['recent', 'older-recovery']);
  assert.equal(paths.includes('/api/v1/tasks/recent'), false);
  assert.equal(snapshot.plans[0].latestRecoveryTaskId, 'older-recovery');
});

test('a missing pointed task preserves the remaining successful snapshot', async t => {
  setup(t);
  globalThis.fetch.mock.mockImplementation(async path => {
    if (path === '/api/v1/protection-plans') return response({ items: [{ id: 'plan', latestSyncTaskId: 'missing' }] });
    if (path === '/api/v1/tasks/missing') return new Response('{"error":"resource_not_found"}', { status: 404 });
    return response({ items: [] });
  });
  const snapshot = await loadApplicationActivitySnapshot(() => true);
  assert.deepEqual(snapshot.tasks, []);
  assert.equal(snapshot.plans[0].id, 'plan');
});

test('inactive scopes do not launch platform, activity, or topology requests', async t => {
  setup(t);
  assert.equal(await loadPlatformSnapshot(() => false), null);
  assert.equal(await loadApplicationActivitySnapshot(() => false), null);
  assert.equal(await loadTopologySnapshot(() => false), null);
  assert.equal(globalThis.fetch.mock.callCount(), 0);
});

test('a late mutation response cannot update the resource state of a replacement session', async t => {
  const signIn = setup(t);
  const pending = deferred();
  globalThis.fetch.mock.mockImplementation(async (_path, options) => {
    assert.equal(options.headers.Authorization, 'Bearer snapshot-session-1');
    assert.equal(options.method, 'PATCH');
    return pending.promise;
  });
  const owner = { current: 'snapshot-session-1' };
  let state = ['previous-user'];
  const setOldResources = scopedResourceSetter(owner, owner.current, update => { state = typeof update === 'function' ? update(state) : update; });
  const mutation = updateApplicationProtection('application', 'protected').then(app => setOldResources([app.id]));
  owner.current = 'snapshot-session-2';
  signIn(owner.current);
  state = ['current-user'];
  pending.resolve(response({ id: 'old-user-application', protectionStatus: 'protected' }));
  await mutation;
  assert.deepEqual(state, ['current-user']);
});

test('session-bound setters preserve functional updates for the owning session', () => {
  const owner = { current: 'current-session' };
  let state = ['existing'];
  const setResources = scopedResourceSetter(owner, owner.current, update => { state = typeof update === 'function' ? update(state) : update; });
  setResources(previous => [...previous, 'new']);
  assert.deepEqual(state, ['existing', 'new']);
  owner.current = '';
  setResources(['late-after-signout']);
  assert.deepEqual(state, ['existing', 'new']);
});

test('fresh cluster summary restores source and target roles without visiting DR first', async t => {
  setup(t);
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    paths.push(path);
    if (path === '/api/v1/clusters') return response({ items: [{ id: 'source', name: 'Source' }, { id: 'target', name: 'Target' }] });
    if (path === '/api/v1/protection-plans') return response({ items: [{ id: 'plan', sourceClusterId: 'source', targetClusterId: 'target', appId: 'app', status: 'ready' }] });
    throw new Error(`Unexpected request ${path}`);
  });
  const snapshot = await loadClusterSummarySnapshot(() => true);
  const topology = buildDRTopology(snapshot.clusters.map(cluster => ({ ...cluster, apps: [] })), snapshot.plans);
  assert.equal(topology.summaries.source.outboundRelationships, 1);
  assert.equal(topology.summaries.target.inboundRelationships, 1);
  assert.deepEqual(paths.sort(), ['/api/v1/clusters', '/api/v1/protection-plans']);
});

test('cluster summary publishes inventory before a slow protection plan request', async t => {
  setup(t);
  const plans = deferred();
  const published = deferred();
  globalThis.fetch.mock.mockImplementation(async path => {
    if (path === '/api/v1/protection-plans') return plans.promise;
    return response({ items: [{ id: 'cluster' }] });
  });
  const result = loadClusterSummarySnapshot(() => true, published.resolve);
  assert.deepEqual(await published.promise, [{ id: 'cluster' }]);
  plans.resolve(response({ items: [{ id: 'plan' }] }));
  assert.deepEqual((await result).plans, [{ id: 'plan' }]);
});

test('cluster summary still publishes inventory when plans fail first', async t => {
  setup(t);
  const clusters = deferred();
  const seen = [];
  globalThis.fetch.mock.mockImplementation(async path => {
    if (path === '/api/v1/protection-plans') throw new Error('Plans unavailable');
    return clusters.promise;
  });
  const result = loadClusterSummarySnapshot(() => true, items => seen.push(...items));
  clusters.resolve(response({ items: [{ id: 'cluster' }] }));
  await assert.rejects(result, /Plans unavailable/);
  assert.deepEqual(seen, [{ id: 'cluster' }]);
});

test('cluster summary discards relationships when the session changes during loading', async t => {
  setup(t);
  const started = deferred();
  const pending = deferred();
  let current = true;
  globalThis.fetch.mock.mockImplementation(async path => {
    if (path === '/api/v1/protection-plans') { started.resolve(); return pending.promise; }
    return response({ items: [{ id: 'old-cluster' }] });
  });
  const snapshot = loadClusterSummarySnapshot(() => current);
  await started.promise;
  current = false;
  pending.resolve(response({ items: [{ id: 'old-plan' }] }));
  assert.equal(await snapshot, null);
});

test('dashboard snapshots read complete lightweight history; other views stay bounded', async t => {
  setup(t);
  const paths = [];
  globalThis.fetch.mock.mockImplementation(async path => { paths.push(path); return response({ items: [] }); });
  const snapshot = await loadPlatformSnapshot(() => true, undefined, true, undefined, false, false);
  assert.equal(snapshot.tags, null);
  assert.ok(!paths.includes('/api/v1/tags'));
  await loadApplicationActivitySnapshot(() => true, true);
  assert.ok(paths.filter(path => path.startsWith('/api/v1/tasks?')).every(path => path.includes('view=dashboard') && !path.includes('limit=')));
  paths.length = 0;
  await loadApplicationActivitySnapshot(() => true);
  assert.ok(paths.some(path => path.includes('limit=500')));
});
