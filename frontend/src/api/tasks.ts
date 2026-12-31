import { apiGet, apiPost } from './client.ts';
import type { ApiList, ApiTask, ApiTaskCancelResponse, ApiTaskEvent, ApiTaskResponse } from '../features/recovery/types.ts';

export interface TaskQuery {
  clusterId?: string;
  protectionPlanId?: string;
  protectionPlanIds?: string[];
  latestPerPlanType?: boolean;
  view?: 'summary' | 'dashboard';
  types?: string[];
  statuses?: string[];
  limit?: number;
}

export function listTasks(query: TaskQuery = {}) {
  const params = new URLSearchParams();
  if (query.clusterId) params.set('clusterId', query.clusterId);
  if (query.protectionPlanId) params.set('protectionPlanId', query.protectionPlanId);
  if (query.protectionPlanIds?.length) params.set('protectionPlanIds', [...new Set(query.protectionPlanIds)].join(','));
  if (query.latestPerPlanType) params.set('latestPerPlanType', 'true');
  if (query.view) params.set('view', query.view);
  if (query.types?.length) params.set('types', query.types.join(','));
  if (query.statuses?.length) params.set('statuses', query.statuses.join(','));
  if (query.limit) params.set('limit', String(query.limit));
  const suffix = params.size ? `?${params}` : '';
  return apiGet<ApiList<ApiTask>>(`/api/v1/tasks${suffix}`);
}
export const getTask = (id: string) => apiGet<ApiTask>(`/api/v1/tasks/${encodeURIComponent(id)}`);
export const listTaskEvents = (id: string) => apiGet<ApiList<ApiTaskEvent>>(`/api/v1/tasks/${encodeURIComponent(id)}/events`);
export const createBackupTask = (input: Record<string, unknown>) => apiPost<ApiTaskResponse>('/api/v1/tasks/backup', input);
export const createRecoveryTask = (mode: 'restore' | 'drill' | 'takeover', input: Record<string, unknown>) => apiPost<ApiTask>(`/api/v1/tasks/${mode}`, input);
export const cancelTask = (id: string) => apiPost<ApiTaskCancelResponse>(`/api/v1/tasks/${encodeURIComponent(id)}/cancel`, {});
export const abortTask = (id: string) => apiPost<ApiTaskCancelResponse>(`/api/v1/tasks/${encodeURIComponent(id)}/abort`, {});
export const skipTaskReadiness = (id: string) => apiPost<{ taskId: string; skipWaitForWorkloadReady: boolean }>(`/api/v1/tasks/${encodeURIComponent(id)}/skip-readiness`, {});
export const retryTemporaryCleanup = (id: string) => apiPost<{ status: string }>(`/api/v1/tasks/${encodeURIComponent(id)}/retry-temporary-cleanup`, {});
export const cleanupDrillTask = (id: string, namespaces?: string[]) => apiPost<ApiTaskResponse>(`/api/v1/tasks/${encodeURIComponent(id)}/cleanup-drill`, namespaces ? { namespaces } : {});

export type TakeoverStepId = 'business_validation' | 'traffic_switch' | 'source_isolation';
export type TakeoverStep = { step: TakeoverStepId; confirmedBy: string; confirmedLogin?: string; confirmedAt: string };
export type TakeoverLifecycle = {
  state: 'restoring' | 'restore_failed' | 'awaiting_confirmation' | 'taken_over' | 'retiring' | 'retirement_failed' | 'retired';
  confirmed: boolean;
  confirmation: { taskId: string; confirmedBy: string; confirmedLogin?: string; confirmedAt: string };
  cleanupTask?: ApiTask;
  steps?: TakeoverStep[];
};
export const getTakeoverLifecycle = (id: string) => apiGet<TakeoverLifecycle>(`/api/v1/tasks/${encodeURIComponent(id)}/takeover-confirmation`);
export const confirmTakeover = (id: string) => apiPost<TakeoverLifecycle>(`/api/v1/tasks/${encodeURIComponent(id)}/takeover-confirmation`, { sourceIsolated: true, businessValidated: true, trafficSwitched: true });
export const confirmTakeoverStep = (id: string, step: TakeoverStepId) => apiPost<TakeoverStep>(`/api/v1/tasks/${encodeURIComponent(id)}/takeover-confirmation`, { step, acknowledged: true });
export const retireTakeover = (id: string, namespaces: string[]) => apiPost<{ task: ApiTask; warning?: string; reused?: boolean }>(`/api/v1/tasks/${encodeURIComponent(id)}/retire-takeover`, { confirmNamespaces: namespaces, businessMoved: true, trafficRemoved: true, dataLossAcknowledged: true });
