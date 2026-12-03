import type { ApiTask } from './types.ts';

const presentations = {
  restoring: { label: 'Restoring', tone: 'running', detail: 'Restoring Kubernetes resources; external handover is not confirmed.' },
  restore_failed: { label: 'Restore failed', tone: 'fail', detail: 'Review restore errors before retrying or retiring residual resources.' },
  awaiting_confirmation: { label: 'Awaiting business handover', tone: 'warn', detail: 'Recovery is complete. Open details to validate business, switch traffic, recheck source isolation, and complete takeover.' },
  taken_over: { label: 'Taken over', tone: 'ok', detail: 'Production handover was explicitly confirmed by an operator.' },
  retiring: { label: 'Retiring', tone: 'running', detail: 'Deleting only namespaces created by this takeover. Recovery points are retained.' },
  retirement_failed: { label: 'Retirement failed', tone: 'fail', detail: 'Cleanup did not finish. Review the retirement error and retry.' },
  retired: { label: 'Retired', tone: 'muted', detail: 'The takeover environment was deleted. Task history and recovery points are retained.' },
} as const;

export function takeoverPresentation(task: Pick<ApiTask, 'type' | 'status' | 'payload'>) {
  if (task.type !== 'takeover') return null;
  const state = String(task.payload?.takeoverLifecycle?.state || '');
  const resolved = Object.hasOwn(presentations, state) ? state as keyof typeof presentations
    : task.status === 'succeeded' ? 'awaiting_confirmation'
      : ['failed', 'canceled', 'cancelled'].includes(task.status) ? 'restore_failed' : 'restoring';
  return { ...presentations[resolved], state: resolved };
}
