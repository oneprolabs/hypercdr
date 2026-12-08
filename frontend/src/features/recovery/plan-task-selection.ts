export type PlanTaskCandidate = { id: string; createdAt?: string };

export function selectPointedPlanTask<T extends PlanTaskCandidate>(candidates: T[], pointedTaskId?: string, submission?: { id: string; previousTaskId?: string }): T | undefined {
  // A successful POST is newer evidence than the pointer captured before it.
  // Only override that old pointer; a different pointer belongs to a later task.
  if (submission && (!pointedTaskId || pointedTaskId === submission.previousTaskId || pointedTaskId === submission.id)) {
    const submitted = candidates.find(task => task.id === submission.id);
    if (submitted) return submitted;
  }
  if (pointedTaskId) return candidates.find(task => task.id === pointedTaskId);
  return [...candidates].sort((left, right) =>
    String(right.createdAt || '').localeCompare(String(left.createdAt || '')) ||
    String(right.id || '').localeCompare(String(left.id || '')),
  )[0];
}
