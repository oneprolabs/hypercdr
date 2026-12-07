import assert from 'node:assert/strict';
import test from 'node:test';
import { groupTaskEventsByStage, keyTaskEvents, latestVisibleTaskEvent, reachedTaskStages } from './task-stage-model.ts';

const recoveryStages = [
  ['preparing_restore', 'Preparing Restore'],
  ['restoring_resources', 'Restoring Kubernetes Resources'],
  ['restoring_data', 'Restoring Persistent Data'],
  ['waiting_for_workloads', 'Waiting for Workloads'],
  ['application_validation', 'Validating Application'],
  ['finalizing_drill', 'Finalizing Drill'],
];

test('terminal failures cannot retain spinning stages from an older snapshot', () => {
  const current = task('failed', { errorCode: 'RESTORE_TEMPORARY_VOLUME_UNAVAILABLE', payload: { recoveryStages: recoveryStages.map(([id, name], index) => ({ id, name, status: index < 2 ? 'succeeded' : index === 2 ? 'running' : 'pending' })) } });
  const groups = groupTaskEventsByStage(current, [event('failure', 'RESTORE_TEMPORARY_VOLUME_UNAVAILABLE', '2026-12-07T03:00:00Z', { level: 'error' })]);
  assert.ok(!groups.some(group => group.status === 'in_progress'));
  assert.equal(groups.find(group => group.id === 'restoring_data').status, 'failed');
});

test('termination failures belong to cleanup, not restore preparation', () => {
  const current = task('running', { errorCode: 'TASK_ABORT_FAILED', payload: { abortFailed: true, recoveryStages: recoveryStages.map(([id, name], index) => ({ id, name, status: index < 2 ? 'succeeded' : index === 2 ? 'running' : 'pending' })) } });
  const groups = groupTaskEventsByStage(current, [
    event('data', 'progress', '2026-12-07T03:00:00Z'),
    event('abort', 'abort_requested', '2026-12-07T03:00:01Z', { level: 'warning' }),
    event('failed', 'TASK_ABORT_FAILED', '2026-12-07T03:01:31Z', { level: 'error' }),
  ]);
  assert.equal(groups.find(group => group.id === 'preparing_restore').status, 'completed');
  assert.equal(groups.find(group => group.id === 'restoring_data').status, 'warning');
  assert.deepEqual(groups.find(group => group.id === 'task_termination').events.map(item => item.id), ['abort', 'failed']);
  assert.equal(groups.find(group => group.id === 'task_termination').status, 'warning');
  assert.ok(!groups.some(group => group.status === 'in_progress'));
});

test('confirmed termination finishes cleanup without pretending data restoration completed', () => {
  const current = task('failed', { errorCode: 'TASK_ABORTED_BY_USER', payload: { abortConfirmed: true, recoveryStages: recoveryStages.map(([id, name], index) => ({ id, name, status: index < 2 ? 'succeeded' : index === 2 ? 'running' : 'pending' })) } });
  const groups = groupTaskEventsByStage(current, [event('data', 'progress', '2026-12-07T03:00:00Z')]);
  assert.equal(groups.find(group => group.id === 'restoring_data').status, 'warning');
  assert.equal(groups.find(group => group.id === 'task_termination').status, 'completed');
});

test('resource startup progress retains its authoritative resource stage', () => {
  const event = { id: 'resources', reason: 'progress', message: 'Waiting for the restore operation to start.', createdAt: '2026-10-23T09:00:00Z', payload: { velero: { recoveryStages: recoveryStages.map(([id, name], index) => ({ id, name, status: index === 1 ? 'running' : 'pending' })) } } };
  const groups = groupTaskEventsByStage(task(), [event]);
  assert.ok(groups.find(group => group.id === 'restoring_resources').events.some(item => item.id === 'resources'));
});

test('readiness success remains in the workload stage and task completion stays final', () => {
  const events = [
    { id: 'ready', reason: 'progress', message: 'Readiness completed.', payload: { velero: { readinessStage: 'succeeded' } } },
    { id: 'done', reason: 'completed', payload: { velero: { readinessStage: 'succeeded' } } },
  ];
  const groups = groupTaskEventsByStage(task('succeeded'), events);
  assert.ok(groups.find(group => group.id === 'waiting_for_workloads').events.some(item => item.id === 'ready'));
  assert.ok(groups.find(group => group.id === 'finalizing_drill').events.some(item => item.id === 'done'));
});

test('readiness transitions retain history in the workload stage', () => {
  const events = [
    { id: 'ready-1', taskId: 'task-current', reason: 'workload_readiness_changed', level: 'info', message: 'nextcloud: ImagePullBackOff', createdAt: '2026-10-23T08:00:00Z' },
    { id: 'ready-2', taskId: 'task-current', reason: 'workload_readiness_changed', level: 'info', message: 'nextcloud: Waiting for readiness', createdAt: '2026-10-23T08:01:00Z' },
  ];
  const groups = groupTaskEventsByStage(task('running', { payload: { recoveryStages: recoveryStages.map(([id, name], index) => ({ id, name, status: index < 3 ? 'succeeded' : index === 3 ? 'running' : 'pending' })) } }), keyTaskEvents(events));
  assert.equal(groups.find(group => group.id === 'waiting_for_workloads').events.length, 2);
});

function task(status = 'running', overrides = {}) {
  return {
    id: 'task-current', type: 'drill', status, progress: 10, clusterId: 'target',
    payload: { recoveryStages: recoveryStages.map(([id, name], index) => ({ id, name, status: index === 0 ? 'succeeded' : index === 1 ? 'running' : 'pending' })) },
    ...overrides,
  };
}

function event(id, reason, createdAt, overrides = {}) {
  return { id, taskId: 'task-current', level: 'info', reason, message: reason, createdAt, ...overrides };
}

test('groups each recovery event once and keeps future stages not started', () => {
  const groups = groupTaskEventsByStage(task(), [
    event('1', 'storage_preflight_started', '2026-08-26T01:00:00Z'),
    event('2', 'accepted', '2026-08-26T01:00:01Z'),
    event('3', 'restore_progress', '2026-08-26T01:00:02Z'),
  ]);
  assert.equal(groups[0].status, 'completed');
  assert.equal(groups[2].status, 'in_progress');
  assert.equal(groups[3].status, 'not_started');
  assert.equal(groups[3].events.length, 0);
  assert.deepEqual(groups.flatMap(group => group.events.map(item => item.id)).sort(), ['1', '2', '3']);
  assert.equal(groups.filter(group => group.currentEventId).length, 1);
  assert.equal(groups[2].currentEventId, '3');
});

test('filters events from another task before selecting the current event', () => {
  const groups = groupTaskEventsByStage(task(), [
    event('mine', 'restore_progress', '2026-08-26T01:00:02Z'),
    event('other', 'application_ready', '2026-08-26T01:00:03Z', { taskId: 'task-other' }),
  ]);
  assert.equal(groups[2].currentEventId, 'mine');
  assert.equal(groups.flatMap(group => group.events).some(item => item.id === 'other'), false);
});

test('opens the stage containing a failed event and leaves later stages not started', () => {
  const failedStages = recoveryStages.map(([id, name], index) => ({ id, name, status: index < 3 ? 'succeeded' : index === 3 ? 'failed' : 'pending' }));
  const groups = groupTaskEventsByStage(task('failed', { payload: { recoveryStages: failedStages } }), [
    event('1', 'restore_progress', '2026-08-26T01:00:00Z'),
    event('2', 'application_readiness_failed', '2026-08-26T01:00:01Z', { level: 'error', payload: { errorCode: 'RESTORE_WORKLOAD_IMAGE_PULL_FAILED' } }),
  ]);
  assert.equal(groups[3].status, 'failed');
  assert.equal(groups[3].currentEventId, '2');
  assert.equal(groups[4].status, 'not_started');
});

test('classifies volume and Velero stall failures in persistent data restoration', () => {
  for (const reason of ['RESTORE_VOLUME_FILESYSTEM_READ_ONLY', 'RESTORE_VOLUME_DATA_PATH_FAILED', 'RESTORE_VOLUME_PROGRESS_STALLED', 'RESTORE_VELERO_STALLED']) {
    const failedStages = recoveryStages.map(([id, name], index) => ({ id, name, status: index < 2 ? 'succeeded' : index === 2 ? 'failed' : 'pending' }));
    const groups = groupTaskEventsByStage(task('failed', { payload: { recoveryStages: failedStages } }), [
      event('1', 'accepted', '2026-08-26T01:00:00Z'),
      event('2', reason, '2026-08-26T01:00:01Z', { level: 'error' }),
    ]);
    assert.equal(groups[0].status, 'completed', reason);
    assert.equal(groups[2].status, 'failed', reason);
    assert.equal(groups[2].currentEventId, '2', reason);
    assert.equal(groups[3].status, 'not_started', reason);
  }
});

test('collapses progress updates to the newest payload while preserving stable order', () => {
  const events = keyTaskEvents([
    event('2', 'restore_progress', '2026-08-26T01:00:02Z', { payload: { percent: 20 } }),
    event('1', 'restore_progress', '2026-08-26T01:00:01Z', { payload: { percent: 10 } }),
    event('3', 'application_readiness_check_started', '2026-08-26T01:00:03Z'),
  ]);
  assert.equal(events.length, 2);
  assert.equal(events[0].id, '1');
  assert.equal(events[0].payload.percent, 20);
  assert.equal(latestVisibleTaskEvent(events).id, '3');
});

test('derives compact sync stages from the same ordered event stream', () => {
  const syncTask = { id: 'task-current', type: 'backup', status: 'running', progress: 42, clusterId: 'source' };
  const groups = groupTaskEventsByStage(syncTask, [
    event('1', 'accepted', '2026-08-26T01:00:00Z'),
    event('2', 'backup_progress', '2026-08-26T01:00:01Z'),
  ]);
  assert.deepEqual(groups.map(group => group.status), ['completed', 'in_progress', 'not_started', 'not_started']);
  assert.equal(groups[1].currentEventId, '2');
});

test('marks sync finalization completed when persisted task outcome is successful', () => {
  const syncTask = { id: 'task-current', type: 'backup', status: 'succeeded', progress: 100, clusterId: 'source' };
  const groups = groupTaskEventsByStage(syncTask, [
    event('1', 'accepted', '2026-08-26T01:00:00Z'),
    event('2', 'backup_progress', '2026-08-26T01:00:01Z'),
    event('3', 'backup_completed', '2026-08-26T01:00:02Z'),
  ]);
  assert.deepEqual(groups.map(group => group.status), ['completed', 'completed', 'completed', 'completed']);
});

test('quota replacement belongs to restore point creation after completed data transfer', () => {
  for (const quotaStage of ['data_ready', 'deleting_old_point']) {
    const syncTask = { id: 'task-current', type: 'backup', status: 'finalizing', payload: { quotaStage } };
    const events = [
      event('1', 'accepted', '2026-11-05T02:03:11Z'),
      event('2', 'backup_progress', '2026-11-05T02:03:13Z'),
      event('3', 'quota_replacement', '2026-11-05T02:03:38Z'),
    ];
    const groups = groupTaskEventsByStage(syncTask, events);
    assert.deepEqual(groups.map(group => group.status), ['completed', 'completed', 'in_progress', 'not_started']);
    assert.equal(groups[2].events[0].id, '3');
    assert.equal(groups[2].currentEventId, '3');
    assert.equal(reachedTaskStages(groups).length, 3);
    assert.deepEqual(groupTaskEventsByStage(syncTask, []).map(group => group.status), ['completed', 'completed', 'in_progress', 'not_started']);
  }
});

test('replacement warnings and publication stay in restore point creation without regressing on late preparation events', () => {
  const syncTask = { id: 'task-current', type: 'backup', status: 'finalizing' };
  for (const reason of ['quota_replacement', 'quota_replacement_pending', 'restore_point_published']) {
    const groups = groupTaskEventsByStage(syncTask, [
      event('1', reason, '2026-11-05T02:03:38Z'),
      event('2', 'accepted', '2026-11-05T02:03:39Z'),
    ]);
    assert.equal(groups[2].events[0].id, '1');
    assert.deepEqual(groups.map(group => group.status), ['completed', 'completed', 'in_progress', 'not_started']);
  }
});

test('persisted transfer keeps its stage visible while event history is loading', () => {
  const syncTask = { id: 'task-current', type: 'backup', status: 'running', payload: { volumeProgress: { knownTotal: false } } };
  assert.deepEqual(groupTaskEventsByStage(syncTask, []).map(group => group.status), ['completed', 'in_progress', 'not_started', 'not_started']);
});

test('uses storage configuration stages for storage-sync tasks', () => {
  const storageTask = { id: 'storage-task', type: 'storage-sync', status: 'failed', progress: 100, clusterId: 'source' };
  const groups = groupTaskEventsByStage(storageTask, [
    event('1', 'dispatched', '2026-08-26T01:00:00Z'),
    event('2', 'accepted', '2026-08-26T01:00:01Z'),
    { ...event('3', 'failed', '2026-08-26T01:00:02Z'), level: 'error' },
  ]);
  assert.deepEqual(groups.map(group => group.name), [
    'Preparing Storage Configuration',
    'Validating Object Storage',
    'Completing DR Configuration',
  ]);
  assert.equal(groups.some(group => group.name.includes('Backup') || group.name.includes('Backing Up')), false);
});

test('timeline reveals stages only after execution reaches them', () => {
  const groups = groupTaskEventsByStage(task(), [
    event('1', 'accepted', '2026-08-26T01:00:00Z'),
    event('2', 'restore_progress', '2026-08-26T01:00:01Z'),
  ]);
  const reached = reachedTaskStages(groups);
  assert.deepEqual(reached.map(group => group.id), ['preparing_restore', 'restoring_resources', 'restoring_data']);
  assert.equal(reached.some(group => group.status === 'not_started'), false);
});

test('current byte-transfer snapshot takes precedence over old resource event', () => {
 const current = task('running', {payload: {lastStatusAt: '2026-08-26T01:00:03Z', recoveryStages: recoveryStages.map(([id,name]) => ({id,name,status: ['restoring_resources','restoring_data'].includes(id) ? 'running' : id === 'preparing_restore' ? 'succeeded' : 'pending'}))}});
 const groups = groupTaskEventsByStage(current, [event('1','accepted','2026-08-26T01:00:00Z')]);
 assert.equal(groups.find(group => group.id === 'restoring_data').status, 'in_progress');
});
