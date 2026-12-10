import { useEffect, useState } from 'react';
import { listNamespaceRestorePoints, listNamespaceTasks } from '../../api/namespace-detail';
import type { AppItem } from '../clusters/types';
import { listItems, type ApiProtectionPlan, type ApiRestorePointView, type ApiTask } from '../recovery/types';

export const namespaceTaskPageSize = 10;

// Prefetch restore points and the first task page independently. Tab switches
// reuse pending or loaded data, and reopening the drawer refreshes both.
export function useNamespaceDetail(protectionPlans: ApiProtectionPlan[]) {
  const [selectedDetailApp, setSelectedDetailApp] = useState<AppItem | null>(null);
  const [namespaceDetailTab, setNamespaceDetailTab] = useState<'overview' | 'restorePoints' | 'tasks' | 'storage'>('overview');
  const [namespaceDetailTaskId, setNamespaceDetailTaskId] = useState('');
  const [namespaceRestorePointPage, setNamespaceRestorePointPage] = useState(1);
  const [restorePointMenuId, setRestorePointMenuId] = useState('');
  const [taskPage, setTaskPage] = useState({ planId: '', number: 1 });
  const [namespaceDetailRestorePoints, setNamespaceDetailRestorePoints] = useState<ApiRestorePointView[] | null>(null);
  const [taskResult, setTaskResult] = useState<{
    planId: string;
    page: number;
    items: ApiTask[];
    total: number;
  } | null>(null);
  const [taskError, setTaskError] = useState<{ planId: string; page: number; message: string } | null>(null);
  const [restorePointError, setRestorePointError] = useState('');
  const [refreshVersion, setRefreshVersion] = useState(0);
  const [taskRefreshVersion, setTaskRefreshVersion] = useState(0);
  const refreshNamespaceRestorePoints = () => {
    setRestorePointMenuId('');
    setNamespaceDetailRestorePoints(null);
    setRestorePointError('');
    setRefreshVersion(version => version + 1);
  };
  const openNamespaceDetail = (app: AppItem, tab: 'overview' | 'restorePoints' | 'tasks' | 'storage' = 'overview') => {
    setSelectedDetailApp(app);
    setTaskRefreshVersion(version => version + 1);
    setRefreshVersion(version => version + 1);
    setRestorePointMenuId('');
    setNamespaceDetailTab(tab);
    setNamespaceDetailTaskId('');
    setNamespaceRestorePointPage(1);
    setTaskPage({ planId: '', number: 1 });
    setNamespaceDetailRestorePoints(null);
    setTaskResult(null);
    setTaskError(null);
    setRestorePointError('');
  };
  const selectedDetailPlanId = selectedDetailApp?.protectionPlanId
    || protectionPlans.find(plan => plan.appId === selectedDetailApp?.apiId || plan.appIds?.includes(selectedDetailApp?.apiId || ''))?.id
    || '';
  const detailIsRunning = (selectedDetailApp?.stage || (selectedDetailApp?.isProtected ? 'run' : 'select')) === 'run';
  const taskPlanId = detailIsRunning ? selectedDetailPlanId : '';
  const namespaceTaskPage = taskPage.planId === taskPlanId ? taskPage.number : 1;
  const namespaceTaskTotal = taskPlanId && taskResult?.planId === taskPlanId ? taskResult.total : undefined;
  const namespaceDetailTasks = taskPlanId && taskResult?.planId === taskPlanId && taskResult.page === namespaceTaskPage
    ? taskResult.items : [];
  const setNamespaceTaskPage = (page: number) => {
    setTaskError(null);
    setNamespaceDetailTaskId('');
    setTaskPage({ planId: taskPlanId, number: page });
  };
  const namespaceDetailLoadError = namespaceDetailTab === 'restorePoints' ? restorePointError
    : namespaceDetailTab === 'tasks' && taskError?.planId === taskPlanId && taskError.page === namespaceTaskPage ? taskError.message : '';
  const namespaceDetailLoading = !namespaceDetailLoadError && (
    (namespaceDetailTab === 'restorePoints' && Boolean(selectedDetailApp && (selectedDetailPlanId || selectedDetailApp.apiId)) && namespaceDetailRestorePoints === null)
    || (namespaceDetailTab === 'tasks' && Boolean(taskPlanId) && (taskResult?.planId !== taskPlanId || taskResult.page !== namespaceTaskPage)));
  useEffect(() => {
    if (!selectedDetailApp || (!selectedDetailPlanId && !selectedDetailApp.apiId)) return;
    if (!detailIsRunning) {
      setNamespaceDetailRestorePoints([]);
      return;
    }
    let cancelled = false;
    setRestorePointError('');
    void listNamespaceRestorePoints(selectedDetailPlanId, selectedDetailApp.apiId, selectedDetailApp.clusterId).then(response => {
      if (!cancelled) setNamespaceDetailRestorePoints(listItems(response).map(point => ({
            id: point.id,
            sourceClusterId: point.sourceClusterId,
            protectionPlanId: point.protectionPlanId,
            appId: point.appId,
            storageRepoId: point.storageRepoId,
            backupTaskId: String(point.metadata?.backupTaskId || ''),
            sourceNamespace: point.sourceNamespace || String(point.metadata?.sourceNamespace || ''),
            taskCreatedAt: point.taskCreatedAt,
            createdAt: point.createdAt,
            title: point.veleroBackupName || point.id,
            time: point.completedAt || point.createdAt,
            pointType: point.pointType?.toLowerCase().includes('local') ? 'local' : 'remote',
            status: point.status,
            sizeBytes: point.sizeBytes,
            completedAt: point.completedAt,
            expiresAt: point.expiresAt,
            backupStorageName: point.backupStorageName || String(point.metadata?.backupStorageName || ''),
            veleroBackupName: point.veleroBackupName,
            includedNamespaces: Array.isArray(point.metadata?.includedNamespaces) ? point.metadata.includedNamespaces as string[] : [],
            metadata: point.metadata || {},
            sizeMetricsV2: point.sizeMetricsV2 || point.metadata?.sizeMetricsV2,
          })));
    }).catch(error => {
      if (!cancelled) setRestorePointError(error instanceof Error ? error.message : 'Unable to load restore points.');
    });
    return () => { cancelled = true; };
  }, [selectedDetailApp, selectedDetailPlanId, detailIsRunning, refreshVersion]);

  useEffect(() => {
    if (!taskPlanId) return;
    setTaskPage(previous => previous.planId === taskPlanId ? previous : { planId: taskPlanId, number: 1 });
    const controller = new AbortController();
    setTaskError(null);
    void listNamespaceTasks(taskPlanId, namespaceTaskPage, namespaceTaskPageSize, controller.signal).then(response => {
      if (controller.signal.aborted) return;
      const lastPage = Math.max(1, Math.ceil(response.total / namespaceTaskPageSize));
      setTaskResult({ planId: taskPlanId, page: namespaceTaskPage, items: response.items, total: response.total });
      if (namespaceTaskPage > lastPage) setNamespaceTaskPage(lastPage);
    }).catch(error => {
      if (!controller.signal.aborted) setTaskError({
        planId: taskPlanId,
        page: namespaceTaskPage,
        message: error instanceof Error ? error.message : 'Unable to load tasks.',
      });
    });
    return () => controller.abort();
  }, [taskRefreshVersion, taskPlanId, namespaceTaskPage]);

  return { selectedDetailApp, setSelectedDetailApp, namespaceDetailTab, setNamespaceDetailTab,
    namespaceDetailTaskId, setNamespaceDetailTaskId, namespaceRestorePointPage, setNamespaceRestorePointPage,
    restorePointMenuId, setRestorePointMenuId, namespaceTaskPage, setNamespaceTaskPage, namespaceTaskTotal,
    namespaceDetailRestorePoints, namespaceDetailTasks, namespaceDetailLoading, namespaceDetailLoadError,
    openNamespaceDetail, refreshNamespaceRestorePoints,
    retryNamespaceTasks: () => setTaskRefreshVersion(version => version + 1) };
}
