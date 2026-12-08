import type { ApiTask, ApiTaskEvent } from './types';
import { preferTaskSnapshot } from './progress-snapshot.ts';

// Merge by task identity, retaining progress/terminal evidence across delayed polls.
export function mergeTaskSnapshots(...groups: ApiTask[][]): ApiTask[] {
  const tasks = new Map<string, ApiTask>();
  for (const group of groups) for (const task of group) {
    const current = tasks.get(task.id);
    let selected = preferTaskSnapshot(current, task);
    // Dispatch/accept snapshots can share createdAt before lastStatusAt exists.
    // Do not let an older lifecycle phase win just because these times tie.
    const phase: Record<string, number> = { queued: 0, dispatched: 1, accepted: 2, running: 3, syncing: 3, finalizing: 4, canceling: 5 };
    const evidenceAt = (item: ApiTask) => Math.max(...[item.createdAt, item.dispatchedAt, item.acceptedAt, item.startedAt, item.payload?.lastStatusAt].map(value => Date.parse(String(value || '')) || 0));
    if (current && phase[current.status] > phase[task.status] && evidenceAt(current) >= evidenceAt(task)) selected = current;
    tasks.set(task.id, selected);
  }
  return [...tasks.values()];
}

export function taskStartupPresentation(task: ApiTask, events: ApiTaskEvent[]) {
  const label = { backup: 'Starting sync', drill: 'Starting drill', takeover: 'Starting takeover', restore: 'Starting recovery' }[task.type];
  if (!label || !['queued', 'dispatched'].includes(task.status) || task.startedAt || task.errorCode || task.errorMessage) return null;
  if (events.some(event => (!event.taskId || event.taskId === task.id) && !['queued', 'created', 'dispatched'].includes(event.reason))) return null;
  return { stage: label, detail: 'Task accepted by the platform. Preparing to start on the cluster.', dataTransfer: false };
}
