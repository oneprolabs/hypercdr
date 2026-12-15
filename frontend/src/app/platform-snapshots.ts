import { listClusters } from '../api/clusters.ts';
import { listApplications, listTags } from '../api/applications.ts';
import { listPolicies } from '../api/policies.ts';
import { listStorageRepositories } from '../api/storage.ts';
import { listProtectionPlans } from '../api/protection-plans.ts';
import { listRestorePoints } from '../api/restore-points.ts';
import { getTask, listTasks } from '../api/tasks.ts';
import { listItems, type ApiTask, type ApiProtectionPlan, type ApiApplication } from '../features/recovery/types.ts';
import type { ApiCluster } from '../features/recovery/platform-types.ts';

type CurrentScope = () => boolean;
const activityTypes = ['backup', 'restore', 'drill', 'takeover', 'storage-sync', 'schedule-sync', 'protection-cleanup', 'retention-cleanup', 'task-abort'];
// Dashboard totals need the complete summary history, not the first 500 global tasks.
// Other views keep their bounded activity feed and richer summaries.
const readActivityTasks = (completeHistory = false) => listTasks({ view: completeHistory ? 'dashboard' : 'summary', types: activityTypes, ...(completeHistory ? {} : { limit: 500 }) });

async function completePlanTasks(tasks: ApiTask[], plans: ApiProtectionPlan[], isCurrent: CurrentScope) {
  if (!isCurrent()) return null;
  const present = new Set(tasks.map(task => task.id));
  const missing = Array.from(new Set(plans.flatMap(plan => [plan.latestSyncTaskId, plan.latestRecoveryTaskId]).filter((id): id is string => Boolean(id) && !present.has(id))));
  const fetched = await Promise.all(missing.map(id => getTask(id).catch(() => null)));
  if (!isCurrent()) return null;
  return [...tasks, ...fetched.filter((task): task is ApiTask => Boolean(task) && !present.has(task.id))];
}

// These loaders own dependency ordering and session checks. They return domain
// data; mapping and React state commits belong to usePlatformResources.
export async function loadApplicationInventory(isCurrent: CurrentScope, signal: AbortSignal, onClusters: (clusters: ApiCluster[]) => void) {
  const clusters = listClusters(signal).then(response => {
    const items = listItems(response);
    if (isCurrent()) onClusters(items);
    return items;
  });
  const [items, apps, plans] = await Promise.all([
    clusters, listApplications(false, '', signal), listProtectionPlans(signal),
  ]);
  return isCurrent() ? { clusters: items, applications: listItems(apps), plans: listItems(plans) } : null;
}

export function loadApplicationCatalog(signal: AbortSignal) {
  return Promise.allSettled([
    listStorageRepositories(signal).then(listItems),
    listPolicies(signal).then(listItems),
    listTags(signal).then(listItems),
  ]);
}

export async function loadPlatformSnapshot(isCurrent: CurrentScope, onClusters?: (clusters: ApiCluster[]) => void, completeHistory = false, onInventory?: (inventory: { clusters: ApiCluster[]; applications: ApiApplication[]; plans: ApiProtectionPlan[] }) => void, planActivity = false, includeTags = true) {
  if (!isCurrent()) return null;
  const clusterRequest = listClusters();
  void clusterRequest.then(response => { if (isCurrent()) onClusters?.(listItems(response)); }).catch(() => undefined);
  const appRequest = listApplications();
  const planRequest = listProtectionPlans();
  const inventoryRequest = Promise.all([clusterRequest, appRequest, planRequest]).then(([clusters, applications, plans]) => {
    if (isCurrent()) onInventory?.({ clusters: listItems(clusters), applications: listItems(applications), plans: listItems(plans) });
  });
  void inventoryRequest.catch(() => undefined);
  const [clusterRes, appRes, storageRes, policyRes, planRes, taskRes, tagRes, pointRes] = await Promise.all([
    clusterRequest, appRequest, listStorageRepositories(), listPolicies(), planRequest, planActivity ? Promise.resolve({ items: [] }) : readActivityTasks(completeHistory), includeTags ? listTags().then(listItems) : Promise.resolve(null), planActivity ? Promise.resolve({ items: [] }) : listRestorePoints(true, completeHistory ? 0 : 500),
  ]);
  await inventoryRequest;
  if (!isCurrent()) return null;
  const plans = listItems(planRes);
  const tasks = planActivity ? listItems(taskRes) : await completePlanTasks(listItems(taskRes), plans, isCurrent);
  if (tasks === null) return null;
  return {
    clusters: listItems(clusterRes), applications: listItems(appRes), storage: listItems(storageRes), policies: listItems(policyRes),
    plans, tasks, tags: tagRes, restorePoints: listItems(pointRes),
  };
}

export async function loadApplicationActivitySnapshot(isCurrent: CurrentScope, completeHistory = false, planActivity = false, includeRestorePoints = true) {
  if (!isCurrent()) return null;
  const planRequest = listProtectionPlans();
  const [taskRes, pointRes, planRes] = await Promise.all([
    planActivity ? Promise.resolve({ items: [] }) : readActivityTasks(completeHistory),
    includeRestorePoints ? listRestorePoints(true, completeHistory ? 0 : 500) : Promise.resolve({ items: [] }),
    planRequest,
  ]);
  if (!isCurrent()) return null;
  const plans = listItems(planRes);
  const tasks = planActivity ? listItems(taskRes) : await completePlanTasks(listItems(taskRes), plans, isCurrent);
  return tasks === null ? null : { tasks, plans, restorePoints: includeRestorePoints ? listItems(pointRes) : null };
}

export async function loadTopologySnapshot(isCurrent: CurrentScope) {
  if (!isCurrent()) return null;
  const [clusterRes, appRes, planRes] = await Promise.all([listClusters(), listApplications(true), listProtectionPlans()]);
  if (!isCurrent()) return null;
  return { clusters: listItems(clusterRes), applications: listItems(appRes), plans: listItems(planRes) };
}

// Cluster cards need persisted DR relationships even on a fresh page load.
// Inventory and activity remain on demand; roles require only the plan list.
export async function loadClusterSummarySnapshot(isCurrent: CurrentScope, onClusters?: (clusters: ApiCluster[]) => void) {
  if (!isCurrent()) return null;
  const clustersRequest = listClusters().then(response => {
    const clusters = listItems(response);
    if (isCurrent()) onClusters?.(clusters);
    return clusters;
  });
  const [clusters, plans] = await Promise.allSettled([clustersRequest, listProtectionPlans()]);
  if (!isCurrent()) return null;
  if (clusters.status === 'rejected') throw clusters.reason;
  if (plans.status === 'rejected') throw plans.reason;
  return { clusters: clusters.value, plans: listItems(plans.value) };
}
