import assert from 'node:assert/strict';
import test from 'node:test';
import { isDRInternalNamespace } from './dr-namespace-visibility.ts';

const clusters = [{ id: 'k8s', clusterType: 'kubernetes' }, { id: 'ocp', clusterType: 'openshift' }];

test('DR hides the agent namespace in all three stages without changing inventory', () => {
  const inventory = ['select', 'config', 'run'].flatMap(stage => [
    { name: 'hypercdr-agent', namespace: 'hypercdr-agent', clusterId: 'k8s', stage },
    { name: 'business', namespace: 'business', clusterId: 'k8s', stage, resourceSummary: { drSupport: { status: 'unsupported' } } },
  ]);
  const visible = inventory.filter(app => !isDRInternalNamespace(app, clusters));
  for (const stage of ['select', 'config', 'run']) {
    assert.deepEqual(visible.filter(app => app.stage === stage).map(app => app.name), ['business']);
  }
  assert.equal(inventory.length, 6);
  assert.equal(visible.filter(app => app.name.includes('hypercdr')).length, 0);
});

test('OpenShift internal namespace follows each application cluster type', () => {
  assert.equal(isDRInternalNamespace({ namespace: 'openshift-adp', clusterId: 'ocp' }, clusters, clusters[0]), true);
  assert.equal(isDRInternalNamespace({ namespace: 'openshift-adp', clusterId: 'k8s' }, clusters, clusters[1]), false);
  assert.equal(isDRInternalNamespace({ namespace: 'hypercdr-agent', clusterId: 'ocp' }, clusters), true);
  assert.equal(isDRInternalNamespace({ namespace: 'openshift-adp' }, clusters, clusters[1]), true);
});

test('matches exact namespace, supports legacy name fallback and preserves business namespaces', () => {
  assert.equal(isDRInternalNamespace({ name: 'hypercdr-agent' }, []), true);
  for (const namespace of ['default', 'hypercdr-agent-business', 'velero', 'longhorn-system', 'kube-system']) {
    assert.equal(isDRInternalNamespace({ name: 'hypercdr-agent', namespace }, clusters), false);
  }
});
