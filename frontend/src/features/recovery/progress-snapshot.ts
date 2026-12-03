import type { ApiTask } from './types';

export function preferTaskSnapshot(current: ApiTask | undefined, incoming: ApiTask): ApiTask {
  if (!current || current.id !== incoming.id) return incoming;
  const terminal = (task: ApiTask) => ['succeeded', 'completed', 'success', 'failed', 'canceled', 'cancelled', 'error', 'timeout', 'timed_out'].includes(task.status.toLowerCase());
  if (terminal(current) && !terminal(incoming)) return current;
  if (terminal(incoming) && !terminal(current)) return incoming;
  const timestamp = (task: ApiTask) => Math.max(
    Date.parse(String(task.payload?.lastStatusAt || task.completedAt || task.startedAt || task.createdAt)) || 0,
    task.type === 'takeover' ? Date.parse(String(task.payload?.takeoverLifecycle?.confirmedAt || '')) || 0 : 0,
  );
  return timestamp(current) > timestamp(incoming) ? current : incoming;
}

export function transferPercent(progress: Record<string, unknown>): number | undefined {
  const total = Number(progress.totalBytes);
  const done = Number(progress.bytesDone);
  if (!progress.knownTotal || !progress.allTotalsKnown || !Number.isFinite(total) || total <= 0 || !Number.isFinite(done) || done < 0) return undefined;
  return Math.max(0, Math.min(100, done * 100 / total));
}
