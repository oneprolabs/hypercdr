import type { TakeoverLifecycle } from '../../api/tasks';

export const handoverSteps = [
  { id: 'business_validation', title: 'Validate business', description: 'Verify critical data, core functions, and application dependencies.', acknowledgement: 'Business validation passed in the recovered environment.' },
  { id: 'traffic_switch', title: 'Switch traffic', description: 'Update DNS or load balancers, then verify client access to the recovered environment.', acknowledgement: 'Traffic switching is complete and service access is verified.' },
  { id: 'source_isolation', title: 'Recheck source isolation', description: 'Verify the source remains isolated and cannot cause conflicting writes.', acknowledgement: 'The source remains isolated; there is no dual-write risk.' },
] as const;

export function handoverProgress(lifecycle: TakeoverLifecycle | null) {
  const completed = handoverSteps.map(step => lifecycle?.steps?.find(item => item.step === step.id));
  const next = completed.findIndex(step => !step);
  return { completed, next, canComplete: lifecycle?.state === 'awaiting_confirmation' && next === -1 };
}
