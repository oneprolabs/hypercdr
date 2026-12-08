import test from 'node:test';
import assert from 'node:assert/strict';
import { mergeTaskSnapshots, taskStartupPresentation } from './submission-feedback.ts';

for (const [type, stage] of [['drill', 'Starting drill'], ['takeover', 'Starting takeover'], ['backup', 'Starting sync']]) {
  test(`${type} shows startup only for accepted but not yet executing tasks`, () => {
    const task = { id: 'new', type, status: 'queued', payload: {} };
    for (const status of ['queued', 'dispatched']) assert.equal(taskStartupPresentation({ ...task, status }, [])?.stage, stage);
    for (const status of ['accepted', 'running', 'succeeded', 'failed', 'canceling']) assert.equal(taskStartupPresentation({ ...task, status }, []), null);
    assert.equal(taskStartupPresentation({ ...task, startedAt: '2026-12-08T01:00:00Z' }, []), null);
    assert.equal(taskStartupPresentation({ ...task, errorCode: 'QUOTA_EXCEEDED' }, []), null);
    assert.equal(taskStartupPresentation(task, [{ taskId: task.id, reason: 'accepted' }]), null);
    assert.equal(taskStartupPresentation(task, [{ taskId: 'other', reason: 'accepted' }])?.stage, stage);
  });
}

test('delayed polls cannot revert execution or terminal results for the accepted task', () => {
  const accepted = { id: 'new', type: 'drill', status: 'queued', createdAt: '2026-12-08T01:00:00Z', payload: {} };
  const running = { ...accepted, status: 'running', startedAt: '2026-12-08T01:00:01Z' };
  const terminal = { ...running, status: 'failed', completedAt: '2026-12-08T01:00:02Z' };
  assert.equal(mergeTaskSnapshots([running], [accepted])[0], running);
  assert.equal(mergeTaskSnapshots([terminal], [accepted], [running])[0], terminal);
  assert.equal(mergeTaskSnapshots([accepted], [running], [terminal])[0], terminal);
  assert.equal(mergeTaskSnapshots([accepted], [{ ...accepted, id: 'other' }]).length, 2);
});


test('dispatch and acceptance do not regress when initial snapshots share a timestamp', () => {
  const queued = { id: 'new', type: 'drill', status: 'queued', createdAt: '2026-12-08T01:00:00Z', payload: {} };
  for (const status of ['dispatched', 'accepted', 'running', 'finalizing', 'canceling']) {
    const progressed = { ...queued, status };
    assert.equal(mergeTaskSnapshots([progressed], [queued])[0], progressed);
  }
});
