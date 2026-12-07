import type { ApiTask } from './types';

export function isActiveTaskStatus(status: string | undefined): boolean {
  return ['queued', 'dispatched', 'accepted', 'running', 'syncing', 'finalizing', 'canceling'].includes((status || '').toLowerCase());
}

export function isCompletedTaskStatus(status: string | undefined): boolean {
  return ['succeeded', 'completed', 'success'].includes((status || '').toLowerCase());
}

export function isSucceededStatus(status?: string) {
  return status === 'succeeded' || status === 'completed';
}

export function isFailedStatus(status?: string) {
  return status === 'failed' || status === 'canceled' || status === 'cancelled' || status === 'error' || status === 'timeout' || status === 'timed_out';
}

export function taskHasWarning(task?: ApiTask) {
  if (taskAbortPending(task)) return false;
  return Boolean(task?.errorCode || task?.errorMessage);
}

export function taskAbortPending(task?: ApiTask): boolean {
  return Boolean(task && isActiveTaskStatus(task.status) && !task.payload?.abortFailed &&
    (task.errorCode === 'TASK_ABORT_REQUESTED' || task.payload?.abortRequested));
}

export function taskAbortUnconfirmed(task?: ApiTask): boolean {
  return Boolean(task && isActiveTaskStatus(task.status) && (task.payload?.abortFailed || task.errorCode === 'TASK_ABORT_FAILED'));
}

export function taskTerminationPresentation(task?: ApiTask): { title: string; detail: string; warning: boolean } | null {
  if (taskAbortUnconfirmed(task)) return {
    title: 'Abort not confirmed',
    detail: 'Background operations or cleanup could not be confirmed stopped. Retry Force Abort; do not start another recovery in the same namespace.',
    warning: true,
  };
  if (taskAbortPending(task)) return {
    title: 'Aborting',
    detail: 'Stopping background operations and cleaning up this task’s resources. The task is not finished until the agent confirms termination.',
    warning: false,
  };
  if (task?.payload?.abortConfirmed && !isActiveTaskStatus(task.status)) return {
    title: 'Aborted by user',
    detail: 'Task execution stopped and this task’s cleanup was confirmed.',
    warning: true,
  };
  return null;
}
