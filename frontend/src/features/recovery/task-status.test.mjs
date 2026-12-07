import assert from 'node:assert/strict';
import test from 'node:test';
import { taskAbortPending, taskAbortUnconfirmed, taskHasWarning, taskTerminationPresentation } from './task-status.ts';

test('an abort request is activity, not a failed Drill warning', () => {
  const task = { status: 'canceling', errorCode: 'TASK_ABORT_REQUESTED', errorMessage: 'Waiting for the agent', payload: { abortRequested: true } };
  assert.equal(taskAbortPending(task), true);
  assert.equal(taskHasWarning(task), false);
  assert.equal(taskTerminationPresentation(task).title, 'Aborting');
});

test('unconfirmed termination stays visible and retryable', () => {
  const task = { status: 'running', errorCode: 'TASK_ABORT_FAILED', errorMessage: 'Cleanup not confirmed', payload: { abortRequested: false, abortFailed: true } };
  assert.equal(taskAbortPending(task), false);
  assert.equal(taskHasWarning(task), true);
  assert.equal(taskAbortUnconfirmed(task), true);
  assert.deepEqual(taskTerminationPresentation(task), {
    title: 'Abort not confirmed',
    detail: 'Background operations or cleanup could not be confirmed stopped. Retry Force Abort; do not start another recovery in the same namespace.',
    warning: true,
  });
});

test('completed abort and unrelated errors are not suppressed', () => {
  for (const task of [
    { status: 'failed', errorCode: 'TASK_ABORTED_BY_USER', payload: { abortRequested: true, abortConfirmed: true } },
    { status: 'running', errorCode: 'RESTORE_TEMPORARY_VOLUME_UNAVAILABLE', payload: {} },
  ]) {
    assert.equal(taskAbortPending(task), false);
    assert.equal(taskHasWarning(task), true);
  }
});
