import assert from 'node:assert/strict';
import { test } from 'node:test';
import { snapshotScopeIncludesPVCs, snapshotStorageConflicts, snapshotStorageRows, snapshotStorageSupport } from './snapshot-storage-model.ts';

const driver = 'disk.csi.everest.io';
const volume = (name, storageClass, candidates) => ({ name, driver, fields: { storageClass, snapshotStorageCandidates: JSON.stringify(candidates) } });
const check = (volumes, namespace = 'app') => ({ namespace, status: 'configured', volumes });
const task = (id, storageClass, snapshotClass, savedAt, pvc = 'data') => ({
  id, createdAt: '2026-12-11T04:00:00Z', status: 'succeeded',
  payload: {
    selection: { namespace: 'app', pvc, snapshotClass },
    storageClasses: [storageClass], snapshotStorageSavedAt: savedAt,
    storageValidation: { results: [{ driver, storageClass, snapshotClass, fingerprint: `${snapshotClass}-proof`, status: 'passed' }] },
  },
});

test('scope excludes volumes only for the corresponding PVC rule', () => {
  assert.equal(snapshotScopeIncludesPVCs({ mode: 'exclude', namespaceScoped: ['persistentvolumeclaims'] }, false), false);
  assert.equal(snapshotScopeIncludesPVCs({ mode: 'exclude', namespaceScoped: ['persistentvolumeclaims'] }, true), true);
  assert.equal(snapshotScopeIncludesPVCs({ mode: 'custom', namespaceScoped: ['deployments.apps'] }, false), false);
});

test('reuse passed proof only after saving and only with the same resource fingerprint', () => {
  const checks = [check([volume('other-app-data', 'everest', { daily: 'daily-proof', weekly: 'weekly-proof' })], 'other-app')];
  const pending = task('check', 'everest', 'daily');
  assert.equal(snapshotStorageRows(checks, [pending])[0].canSave, true);
  assert.equal(snapshotStorageRows(checks, [pending])[0].ready, false);
  const saved = task('check', 'everest', 'daily', '2026-12-11T04:01:00Z');
  assert.equal(snapshotStorageRows(checks, [saved])[0].ready, true);
  const replaced = [check([volume('other-app-data', 'everest', { daily: 'new-uid' })], 'other-app')];
  assert.equal(snapshotStorageRows(replaced, [saved])[0].changed, true);
});

test('detects same-driver conflicts within merged backups and across rows in one namespace', () => {
  const tasks = [task('a', 'first', 'daily', '2026-12-11T04:01:00Z'), task('b', 'second', 'weekly', '2026-12-11T04:01:00Z')];
  const rows = snapshotStorageRows([check([volume('data', 'first', { daily: 'daily-proof' })]), check([volume('data2', 'second', { weekly: 'weekly-proof' })], 'other')], tasks);
  assert.equal(snapshotStorageConflicts(rows, false), '');
  assert.match(snapshotStorageConflicts(rows, true), /first and second/);
});

test('CSI support distinguishes incomplete and unsupported scopes from saved proof', () => {
  const verified = check([volume('data', 'disk', { daily: 'daily-proof' })]);
  const saved = task('saved', 'disk', 'daily', '2026-12-11T04:01:00Z');
  assert.equal(snapshotStorageSupport([verified], [saved], ['app']), 'Supported');
  assert.equal(snapshotStorageSupport([verified], [saved], ['app', 'another']), 'Not checked');
  assert.equal(snapshotStorageSupport([verified], [], ['app']), 'Not checked');
  const nonCSI = check([{ name: 'local-volume', fields: { reasonCode: 'non-csi-volume' } }]);
  assert.equal(snapshotStorageSupport([nonCSI], [], ['app']), 'Unsupported');
});

test('a shared StorageClass with distinct bound drivers occupies separate rows', () => {
  const source = volume('data', 'disk', { daily: 'daily-proof' });
  const another = { ...volume('archive', 'disk', { weekly: 'weekly-proof' }), driver: 'archive.csi.example' };
  const alsoSource = volume('logs', 'disk', { daily: 'daily-proof' });
  const rows = snapshotStorageRows([check([source, another, alsoSource])], []);
  assert.deepEqual(rows.map(row => [row.storageClass, row.driver, row.volumes.length]), [
    ['disk', driver, 2], ['disk', 'archive.csi.example', 1],
  ]);
});
