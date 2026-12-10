import { apiGet } from './client.ts';
import type { ApiList, ApiRestorePoint, ApiTask } from '../features/recovery/types.ts';

export function listNamespaceRestorePoints(planId: string, appId?: string, clusterId?: string) {
  if (!planId && !appId) throw new Error('A protection plan or application is required to load restore points.');
  const scope = planId ? `protectionPlanId=${encodeURIComponent(planId)}` : `appId=${encodeURIComponent(appId || '')}&clusterId=${encodeURIComponent(clusterId || '')}`;
  return apiGet<ApiList<ApiRestorePoint>>(`/api/v1/restore-points?${scope}&pageSize=500`);
}

export function listNamespaceTasks(planId: string, page: number, pageSize: number, signal: AbortSignal) {
  const query = new URLSearchParams({
    protectionPlanId: planId,
    view: 'summary',
    types: 'backup,restore,drill,takeover,retention-cleanup,protection-cleanup',
    page: String(page),
    pageSize: String(pageSize),
  });
  return apiGet<ApiList<ApiTask> & { total: number }>(`/api/v1/tasks?${query}`, signal);
}
