import { scopedResourceSetter } from './resource-scope';
import { loadApplicationInventory, loadApplicationCatalog, loadPlatformSnapshot, loadApplicationActivitySnapshot, loadTopologySnapshot, loadClusterSummarySnapshot } from './platform-snapshots';
import { listApplications, listTags } from '../api/applications';
import { listRestorePoints } from '../api/restore-points';
import { listPolicies } from '../api/policies';
import { listStorageRepositories } from '../api/storage';
import { listClusters, listClusterIdentities } from '../api/clusters';
import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react';
import type { Cluster } from '../features/clusters/types';
import { listItems, type ApiApplication, type ApiList, type ApiPolicy, type ApiProtectionPlan, type ApiRestorePoint, type ApiRestorePointView, type ApiTask, type PolicyItem, type StorageRepo, type TagItem } from '../features/recovery/types';
import type { ApiCluster, ApiStorageRepo } from '../features/recovery/platform-types';
import { mapRestorePoint, buildAppTaskMap, mergeTaskMapKeepingActive, mapApps, mapCluster, mapStorageRepo } from './platform-data';
const STORAGE_REQUEST_TIMEOUT_MS = 10_000;
const APPLICATION_REQUEST_TIMEOUT_MS = 10_000;
const SELECTED_CLUSTER_KEY = 'hypercdr.selectedClusterId';
function selectWorkspaceCluster(previous: Cluster | null, clusters: Cluster[]): Cluster | null {
  const selected = previous && clusters.find(cluster => cluster.id === previous.id);
  if (selected) return selected;
  let storedId = '';
  try {
    storedId = localStorage.getItem(SELECTED_CLUSTER_KEY) || '';
  } catch {
    storedId = '';
  }
  return clusters.find(cluster => cluster.id === storedId)
    || clusters.find(cluster => cluster.isDefault)
    || clusters[0]
    || null;
}
const PLATFORM_DATA_VIEWS = new Set<string>([
  'dashboard',
  'applications',
  'dr_tasks',
  'failback',
  'clusters',
  'storage',
  'policies',
  'restore_points',
  'tags',
]);

export function usePlatformResources({ sessionToken, view, resourceSessionOwnerRef, mapPolicy }: { sessionToken: string; view: string; resourceSessionOwnerRef: RefObject<string>; mapPolicy: (policy: ApiPolicy) => PolicyItem }) {
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [liveClusters, setLiveClusters] = useState<Cluster[] | null>(null);
  const [resourceLoadError, setResourceLoadError] = useState('');
  const [applicationInventoryLoaded, setApplicationInventoryLoaded] = useState(false);
  const [applicationLoadError, setApplicationLoadError] = useState(false);
  const [applicationCatalogReady, setApplicationCatalogReady] = useState(false);
  const [applicationCatalogError, setApplicationCatalogError] = useState(false);
  const [storage, setStorage] = useState<StorageRepo[]>([]);
  const [liveStorage, setLiveStorage] = useState<StorageRepo[] | null>(null);
  const [storageLoading, setStorageLoading] = useState(false);
  const [storageLoadError, setStorageLoadError] = useState(false);
  const storageRequestRef = useRef<Promise<void> | null>(null);
  const [policies, setPolicies] = useState<PolicyItem[]>([]);
  const [policyLoadState, setPolicyLoadState] = useState<'loading' | 'ready' | 'error'>('loading');
  const policyRequestRef = useRef<Promise<void> | null>(null);
  const [livePolicies, setLivePolicies] = useState<PolicyItem[] | null>(null);
  const [tags, setTags] = useState<TagItem[]>([]);
  const [tagListState, setTagListState] = useState<'loading' | 'ready' | 'error'>('loading');
  const [tagAttachmentsState, setTagAttachmentsState] = useState<'loading' | 'ready' | 'error'>('loading');
  const [restorePointCount, setRestorePointCount] = useState(0);
  const [liveRestorePoints, setLiveRestorePoints] = useState<ApiRestorePointView[]>([]);
  const [liveApiClusters, setLiveApiClusters] = useState<ApiCluster[]>([]);
  const [liveApiStorageRepos, setLiveApiStorageRepos] = useState<ApiStorageRepo[]>([]);
  const [dashboardTasks, setDashboardTasks] = useState<ApiTask[]>([]);
  const [liveApiTasks, setLiveApiTasks] = useState<ApiTask[]>([]);
  const [liveApiRestorePointViews, setLiveApiRestorePointViews] = useState<ApiRestorePointView[]>([]);
  const [liveApiRestorePoints, setLiveApiRestorePoints] = useState<ApiRestorePoint[]>([]);

  const [liveApiPolicies, setLiveApiPolicies] = useState<ApiPolicy[]>([]);
  const [liveApiPlans, setLiveApiPlans] = useState<ApiProtectionPlan[]>([]);
  const [liveApiApps, setLiveApiApps] = useState<ApiApplication[]>([]);
  const liveApiAppsRef = useRef<ApiApplication[]>([]);
  const [liveAppTasks, setLiveAppTasks] = useState<Record<string, ApiTask>>({});
  const [liveRecoveryTasks, setLiveRecoveryTasks] = useState<Record<string, ApiTask>>({});
  const [selectedCluster, setSelectedCluster] = useState<Cluster | null>(null);
  const [defaultClusterId, setDefaultClusterId] = useState<string | null>(null);
  const refreshInFlightRef = useRef<Promise<Cluster[]> | null>(null);
  const refreshInFlightViewRef = useRef<string | null>(null);
  const refreshLastStartedAtRef = useRef(0);
  const refreshLastResultRef = useRef<Cluster[]>([]);

  const clearResources = useCallback(() => {
    refreshInFlightRef.current = null;
    refreshInFlightViewRef.current = null;
    refreshLastStartedAtRef.current = 0;
    refreshLastResultRef.current = [];
    setClusters([]);
    setLiveClusters(null);
    setResourceLoadError('');
    setApplicationInventoryLoaded(false);
    setApplicationLoadError(false);
    setApplicationCatalogReady(false);
    setApplicationCatalogError(false);
    setStorage([]);
    setLiveStorage(null);
    setStorageLoading(false);
    setStorageLoadError(false);
    storageRequestRef.current = null;
    policyRequestRef.current = null;
    setPolicyLoadState('loading');
    setPolicies([]);
    setLivePolicies(null);
    setTags([]);
    setTagListState('loading');
    setTagAttachmentsState('loading');
    setRestorePointCount(0);
    setLiveRestorePoints([]);
    setLiveApiClusters([]);
    setLiveApiStorageRepos([]);
    setLiveApiTasks([]);
    setDashboardTasks([]);
    setLiveApiRestorePointViews([]);
    setLiveApiRestorePoints([]);
    setLiveApiPolicies([]);
    setLiveApiPlans([]);
    liveApiAppsRef.current = [];
    setLiveApiApps([]);
    setLiveAppTasks({});
    setLiveRecoveryTasks({});
    setSelectedCluster(null);
    setDefaultClusterId(null);
  }, []);
  const refreshStorage = useCallback(() => {
    const owner = sessionToken;
    if (!owner || resourceSessionOwnerRef.current !== owner) return Promise.resolve();
    if (storageRequestRef.current) return storageRequestRef.current;
    setStorageLoading(true);
    setStorageLoadError(false);
    const request = listStorageRepositories(AbortSignal.timeout(STORAGE_REQUEST_TIMEOUT_MS)).then(response => {
      if (storageRequestRef.current !== request || resourceSessionOwnerRef.current !== owner) return;
      const apiStorage = listItems(response);
      const nextStorage = apiStorage.map(mapStorageRepo);
      setLiveApiStorageRepos(apiStorage);
      setLiveStorage(nextStorage);
      setStorage(nextStorage);
    }).catch(() => {
      if (storageRequestRef.current === request && resourceSessionOwnerRef.current === owner) setStorageLoadError(true);
    }).finally(() => {
      if (storageRequestRef.current !== request) return;
      storageRequestRef.current = null;
      if (resourceSessionOwnerRef.current === owner) setStorageLoading(false);
    });
    storageRequestRef.current = request;
    return request;
  }, [sessionToken, resourceSessionOwnerRef]);

  const refreshPolicies = useCallback(() => {
    const owner = sessionToken;
    if (!owner || resourceSessionOwnerRef.current !== owner) return Promise.resolve();
    if (policyRequestRef.current) return policyRequestRef.current;
    setPolicyLoadState('loading');
    const isCurrent = () => policyRequestRef.current === request && resourceSessionOwnerRef.current === owner;
    const request = listPolicies(AbortSignal.timeout(APPLICATION_REQUEST_TIMEOUT_MS)).then(response => {
      if (!isCurrent()) return;
      const apiPolicies = listItems(response);
      const nextPolicies = apiPolicies.map(mapPolicy);
      setLiveApiPolicies(apiPolicies);
      setLivePolicies(nextPolicies);
      setPolicies(nextPolicies);
      setPolicyLoadState('ready');
    }).catch(() => {
      if (isCurrent()) setPolicyLoadState('error');
    }).finally(() => {
      if (policyRequestRef.current === request) policyRequestRef.current = null;
    });
    policyRequestRef.current = request;
    return request;
  }, [sessionToken, resourceSessionOwnerRef, mapPolicy]);

  const refreshPlatformData = useCallback((targetView: string = view) => {
    const owner = sessionToken;
    if (!owner || resourceSessionOwnerRef.current !== owner) return Promise.resolve([]);
    const now = Date.now();
    if (refreshInFlightRef.current && refreshInFlightViewRef.current === targetView) return refreshInFlightRef.current;
    if (refreshInFlightViewRef.current === targetView && refreshLastResultRef.current.length > 0 && now - refreshLastStartedAtRef.current < 1200) {
      return Promise.resolve(refreshLastResultRef.current);
    }
    refreshLastStartedAtRef.current = now;
    setResourceLoadError('');
    if (targetView === 'applications') {
      setApplicationLoadError(false);
      setApplicationCatalogError(false);
    }
    const request: Promise<Cluster[]> = Promise.resolve().then(async () => {
      if (targetView === 'clusters' || targetView === 'dr_tasks' || targetView === 'restore_points' || targetView === 'failback') {
        const isCurrent = () => resourceSessionOwnerRef.current === owner && refreshInFlightRef.current === request;
        const publishClusters = (apiClusters: ApiCluster[]) => {
          const mappedClusters = apiClusters.map(cluster => mapCluster(cluster, []));
          const preserveApplications = (previous: Cluster[] | null) => {
            const appsById = new Map(previous?.map(cluster => [cluster.id, cluster.apps]));
            return mappedClusters.map(cluster => {
              const apps = appsById.get(cluster.id);
              return apps?.length ? {
                ...cluster,
                apps,
                applications: cluster.applications || apps.length,
                namespaces: cluster.namespaces || apps.length,
              } : cluster;
            });
          };
          setLiveApiClusters(apiClusters);
          // Keep applications already loaded for the DR topology drawer.
          setLiveClusters(preserveApplications);
          setClusters(preserveApplications);
          return mappedClusters;
        };
        if (targetView === 'clusters') {
          let mappedClusters: Cluster[] = [];
          const summary = await loadClusterSummarySnapshot(isCurrent, apiClusters => {
            mappedClusters = publishClusters(apiClusters);
          });
          if (!summary || !isCurrent()) return [];
          setLiveApiPlans(summary.plans);
          return mappedClusters;
        }
        const clusterRes = await listClusters();
        if (!isCurrent()) return [];
        const apiClusters = listItems(clusterRes);
        return publishClusters(apiClusters);
      }
      if (targetView === 'storage') {
        void refreshStorage();
        const clusterRes = await listClusters(AbortSignal.timeout(STORAGE_REQUEST_TIMEOUT_MS));
        if (resourceSessionOwnerRef.current !== owner) return [];
        const apiClusters = listItems(clusterRes);
        setLiveApiClusters(apiClusters);
        setLiveClusters(previous => apiClusters.map(cluster => mapCluster(
          cluster,
          previous?.find(item => item.id === cluster.id)?.apps || [],
        )));
        setClusters(previous => apiClusters.map(cluster => mapCluster(
          cluster,
          previous.find(item => item.id === cluster.id)?.apps || [],
        )));
        return apiClusters.map(cluster => mapCluster(cluster, []));
      }
      if (targetView === 'policies') {
        await refreshPolicies();
        return refreshLastResultRef.current;
      }
      if (targetView === 'tags') {
        const isCurrent = () => resourceSessionOwnerRef.current === owner && refreshInFlightRef.current === request;
        setTagListState(previous => previous === 'ready' ? previous : 'loading');
        setTagAttachmentsState(previous => previous === 'ready' ? previous : 'loading');
        const signal = AbortSignal.timeout(APPLICATION_REQUEST_TIMEOUT_MS);
        const catalog = listTags(signal).then(response => {
          if (!isCurrent()) return;
          setTags(listItems(response));
          setTagListState('ready');
        }).catch(() => {
          if (isCurrent()) setTagListState('error');
        });
        const attachments = Promise.all([listClusters(signal), listApplications(true, '', signal)]).then(([clusterRes, appRes]) => {
          if (!isCurrent()) return [];
          const apiClusters = listItems(clusterRes);
          const apiApps = listItems(appRes);
          const nextClusters = apiClusters.map(cluster => mapCluster(cluster, mapApps(
            apiApps.filter(app => app.clusterId === cluster.id), [], [], [], apiClusters,
          )));
          setLiveApiApps(apiApps);
          setLiveApiClusters(apiClusters);
          setLiveClusters(nextClusters);
          setClusters(nextClusters);
          setTagAttachmentsState('ready');
          return nextClusters;
        }).catch(() => {
          if (isCurrent()) setTagAttachmentsState('error');
          return [];
        });
        const [, nextClusters] = await Promise.all([catalog, attachments]);
        return nextClusters;
      }
      if (targetView === 'applications') {
        const isCurrent = () => resourceSessionOwnerRef.current === owner && refreshInFlightRef.current === request;
        const inventory = await loadApplicationInventory(isCurrent, AbortSignal.timeout(APPLICATION_REQUEST_TIMEOUT_MS), apiClusters => {
          setLiveApiClusters(apiClusters);
          setLiveClusters(previous => apiClusters.map(cluster => mapCluster(
            cluster, previous?.find(item => item.id === cluster.id)?.apps || [],
          )));
        });
        if (!inventory || !isCurrent()) return [];
        const { clusters: apiClusters, applications: apiApps, plans: apiPlans } = inventory;
        const nextClusters = apiClusters.map(cluster => mapCluster(cluster, mapApps(
          apiApps.filter(app => app.clusterId === cluster.id), apiPlans, [], [], apiClusters,
        )));
        const preserveCatalogNames = (previous: Cluster[] | null) => nextClusters.map(cluster => ({
          ...cluster,
          apps: cluster.apps.map(app => {
            const existing = previous?.find(item => item.id === cluster.id)?.apps.find(item => item.apiId === app.apiId && item.protectionPlanId === app.protectionPlanId);
            return existing ? { ...app, policy: existing.policy, storage: existing.storage } : app;
          }),
        }));
        refreshLastResultRef.current = nextClusters;
        liveApiAppsRef.current = apiApps;
        setLiveApiApps(apiApps);
        setLiveApiPlans(apiPlans);
        setSelectedCluster(previous => selectWorkspaceCluster(previous, nextClusters));
        setDefaultClusterId(nextClusters.find(cluster => cluster.isDefault)?.id || null);
        setClusters(preserveCatalogNames);
        setLiveClusters(preserveCatalogNames);
        setApplicationInventoryLoaded(true);

        const [repositories, policies, tagCatalog] = await loadApplicationCatalog(AbortSignal.timeout(APPLICATION_REQUEST_TIMEOUT_MS));
        if (!isCurrent()) return nextClusters;
        if (repositories.status === 'fulfilled') {
          const mappedStorage = repositories.value.map(mapStorageRepo);
          setLiveApiStorageRepos(repositories.value);
          setLiveStorage(mappedStorage);
          setStorage(mappedStorage);
        }
        if (policies.status === 'fulfilled') {
          const mappedPolicies = policies.value.map(mapPolicy);
          setLiveApiPolicies(policies.value);
          setLivePolicies(mappedPolicies);
          setPolicies(mappedPolicies);
        }
        if (tagCatalog.status === 'fulfilled') setTags(tagCatalog.value);
        const plansById = new Map(apiPlans.map(plan => [plan.id, plan]));
        const repositoryNames = repositories.status === 'fulfilled' ? new Map(repositories.value.map(repo => [repo.id, repo.name])) : null;
        const policyNames = policies.status === 'fulfilled' ? new Map(policies.value.map(policy => [policy.id, policy.name])) : null;
        const applyCatalogNames = (previous: Cluster[]) => previous.map(cluster => ({
          ...cluster,
          apps: cluster.apps.map(app => {
            const plan = app.protectionPlanId ? plansById.get(app.protectionPlanId) : undefined;
            if (!plan) return app;
            return {
              ...app,
              storage: repositoryNames ? repositoryNames.get(plan.storageRepoId || '') : app.storage,
              policy: policyNames ? policyNames.get(plan.policyId || '') : app.policy,
            };
          }),
        }));
        setClusters(applyCatalogNames);
        setLiveClusters(previous => previous && applyCatalogNames(previous));
        setApplicationCatalogReady(repositories.status === 'fulfilled' && policies.status === 'fulfilled');
        setApplicationCatalogError([repositories, policies, tagCatalog].some(result => result.status === 'rejected'));
        return nextClusters;
      }
      const snapshot = await loadPlatformSnapshot(() => resourceSessionOwnerRef.current === owner, apiClusters => {
        setLiveApiClusters(apiClusters);
        setLiveClusters(previous => apiClusters.map(cluster => mapCluster(cluster, previous?.find(item => item.id === cluster.id)?.apps || [])));
      }, targetView === 'dashboard', inventory => {
        const apiClusters = inventory.clusters;
        setLiveApiApps(inventory.applications);
        liveApiAppsRef.current = inventory.applications;
        setLiveApiPlans(inventory.plans);
        const nextClusters = apiClusters.map(cluster => mapCluster(cluster, mapApps(
          inventory.applications.filter(app => app.clusterId === cluster.id), inventory.plans, [], [], apiClusters,
        )));
        setSelectedCluster(previous => selectWorkspaceCluster(previous, nextClusters));
        setClusters(previous => nextClusters.map(cluster => ({
          ...cluster,
          apps: cluster.apps.map(app => {
            const existing = previous.find(item => item.id === cluster.id)?.apps.find(item => item.apiId === app.apiId);
            return existing ? { ...existing, ...app, policy: existing.policy, storage: existing.storage, targetCluster: existing.targetCluster } : app;
          }),
        })));
        setLiveClusters(previous => nextClusters.map(cluster => ({
          ...cluster,
          apps: cluster.apps.map(app => {
            const existing = previous?.find(item => item.id === cluster.id)?.apps.find(item => item.apiId === app.apiId);
            return existing ? { ...existing, ...app, policy: existing.policy, storage: existing.storage, targetCluster: existing.targetCluster } : app;
          }),
        })));
      }, false, targetView !== 'dashboard');
      if (!snapshot || resourceSessionOwnerRef.current !== owner) return [];
      const { clusters: apiClusters, applications: apiApps, storage: apiStorage, policies: apiPolicies, plans: apiPlans, tasks: apiTasks } = snapshot;
      const apiRestorePoints = snapshot.restorePoints.map(mapRestorePoint);
      if (snapshot.tags) setTags(snapshot.tags);

      const nextStorage = apiStorage.map(mapStorageRepo);
      const nextPolicies = apiPolicies.map(mapPolicy);
      const nextClusters = apiClusters.map(cluster => {
        const apps = mapApps(
          apiApps.filter(app => app.clusterId === cluster.id),
          apiPlans,
          apiPolicies,
          apiStorage,
          apiClusters,
        );
        return mapCluster(cluster, apps);
      });
      refreshLastResultRef.current = nextClusters;
      setLiveClusters(nextClusters);
      setLiveStorage(nextStorage);
      setLivePolicies(nextPolicies.length > 0 ? nextPolicies : null);
      setLiveApiClusters(apiClusters);
      setLiveApiStorageRepos(apiStorage);

      setClusters(nextClusters);
      setStorage(nextStorage);
      setPolicies(nextPolicies);
      if (targetView !== 'applications') {
        setRestorePointCount(apiRestorePoints.length);
        setLiveRestorePoints(apiRestorePoints);
        setLiveApiRestorePointViews(apiRestorePoints);
        setLiveApiRestorePoints(snapshot.restorePoints);
      }
      if (targetView === 'dashboard') setDashboardTasks(apiTasks);
      else {
        setLiveApiTasks(apiTasks);
        setLiveAppTasks(previous => mergeTaskMapKeepingActive(previous, buildAppTaskMap(apiTasks, apiApps, ['backup'], apiRestorePoints, apiPlans)));
        setLiveRecoveryTasks(previous => mergeTaskMapKeepingActive(previous, buildAppTaskMap(apiTasks, apiApps, ['restore', 'drill', 'takeover'], apiRestorePoints, apiPlans)));
      }
      setLiveApiPolicies(apiPolicies);
      setLiveApiPlans(apiPlans);
      setLiveApiApps(apiApps);
      setSelectedCluster(previous => selectWorkspaceCluster(previous, nextClusters));
      setDefaultClusterId(() => {
        const apiDefault = nextClusters.find(cluster => cluster.isDefault);
        return apiDefault?.id || null;
      });
      return nextClusters;
    }).then(result => {
      if (resourceSessionOwnerRef.current === owner) setResourceLoadError('');
      return result;
    }).catch(error => {
      if (resourceSessionOwnerRef.current === owner && refreshInFlightRef.current === request) {
        if (targetView === 'applications') setApplicationLoadError(true);
        else setResourceLoadError('Cluster data could not be loaded. Check the connection and retry.');
      }
      throw error;
    }).finally(() => {
      if (refreshInFlightRef.current === request) {
        refreshInFlightRef.current = null;
        refreshInFlightViewRef.current = null;
      }
    });
    refreshInFlightRef.current = request;
    refreshInFlightViewRef.current = targetView;
    return request;
  }, [sessionToken, view, refreshStorage, refreshPolicies]);

  const loadClusterTopology = useCallback(async () => {
    const owner = sessionToken;
    if (!owner || resourceSessionOwnerRef.current !== owner) return;
    const snapshot = await loadTopologySnapshot(() => resourceSessionOwnerRef.current === owner);
    if (!snapshot || resourceSessionOwnerRef.current !== owner) return;
    const { clusters: apiClusters, applications: apiApps, plans: apiPlans } = snapshot;
    const nextClusters = apiClusters.map(cluster => mapCluster(cluster, mapApps(
      apiApps.filter(app => app.clusterId === cluster.id), apiPlans, [], [], apiClusters,
    )));
    setLiveApiClusters(apiClusters);
    setLiveApiApps(apiApps);
    setLiveApiPlans(apiPlans);
    setLiveClusters(nextClusters);
    setClusters(nextClusters);
  }, [sessionToken, resourceSessionOwnerRef]);

  useEffect(() => {
    liveApiAppsRef.current = liveApiApps;
  }, [liveApiApps]);

  const awaitingFirstCluster = view === 'applications' && liveClusters?.length === 0;
  const inventoryCluster = liveClusters?.find(cluster => cluster.id === selectedCluster?.id)
    || liveClusters?.find(cluster => cluster.isDefault) || liveClusters?.[0];
  const awaitingInitialInventory = view === 'applications' && inventoryCluster?.connectionStatus === 'online'
    && inventoryCluster.namespaces === 0 && inventoryCluster.apps.length === 0;
  useEffect(() => {
    if (!sessionToken || !PLATFORM_DATA_VIEWS.has(view)) return;
    let cancelled = false;
    const owner = sessionToken;
    const realtimeViews = new Set<string>(['dashboard', 'clusters', 'applications']);
    const loadPlatformData = async () => {
      if (document.visibilityState === 'hidden') return;
      try {
        await refreshPlatformData(view);
      } catch {
        if (!cancelled) {
          // Keep the current state visible if the backend is temporarily unavailable.
        }
      }
    };
    const loadApplicationActivity = async () => {
      if (document.visibilityState === 'hidden') return;
      try {
        // Task identity is owned by the persisted plan pointers. A recovery
        // can be submitted by another browser or directly through the API, so
        // poll the plan and restore-point lists with tasks. A completed backup
        // publishes its restore point asynchronously; keeping this list in
        // the activity snapshot prevents rows from staying on “creating”
        // until the user manually refreshes the page.
        const snapshot = await loadApplicationActivitySnapshot(() => !cancelled && resourceSessionOwnerRef.current === owner, view === 'dashboard', view === 'applications', true);
        if (!snapshot || cancelled || resourceSessionOwnerRef.current !== owner) return;
        const { tasks: apiTasks, plans: apiPlans, restorePoints: apiRestorePoints } = snapshot;
        const apiRestorePointViews = apiRestorePoints ? apiRestorePoints.map(mapRestorePoint) : liveApiRestorePointViews;
        setLiveApiTasks(apiTasks);
        setLiveApiPlans(apiPlans);
        const nextAppTasks = buildAppTaskMap(apiTasks, liveApiAppsRef.current, ['backup'], apiRestorePointViews, apiPlans);
        const nextRecoveryTasks = buildAppTaskMap(apiTasks, liveApiAppsRef.current, ['restore', 'drill', 'takeover'], apiRestorePointViews, apiPlans);
        setLiveAppTasks(previous => mergeTaskMapKeepingActive(previous, nextAppTasks));
        setLiveRecoveryTasks(previous => mergeTaskMapKeepingActive(previous, nextRecoveryTasks));
        if (apiRestorePoints) {
          setRestorePointCount(apiRestorePointViews.length);
          setLiveRestorePoints(apiRestorePointViews);
          setLiveApiRestorePointViews(apiRestorePointViews);
          setLiveApiRestorePoints(apiRestorePoints);
        }
      } catch {
        // Keep the current application state visible if a status poll fails.
      }
    };
    loadPlatformData();
    const shouldPoll = realtimeViews.has(view) || awaitingFirstCluster || awaitingInitialInventory;
    const pollIntervalMs = awaitingFirstCluster ? 3000 : 10000;
    let checkingRegistration = false;
    const poll = awaitingFirstCluster ? async () => {
      if (checkingRegistration || document.visibilityState === 'hidden') return;
      checkingRegistration = true;
      try {
        const response = await listClusterIdentities();
        if (!cancelled && resourceSessionOwnerRef.current === owner && listItems(response).length > 0) await loadPlatformData();
      } catch {
        if (!cancelled && resourceSessionOwnerRef.current === owner) setApplicationLoadError(true);
      } finally {
        checkingRegistration = false;
      }
    } : view === 'applications' && !awaitingInitialInventory ? loadApplicationActivity : loadPlatformData;
    const timer = shouldPoll ? window.setInterval(poll, pollIntervalMs) : undefined;
    return () => {
      cancelled = true;
      if (timer) window.clearInterval(timer);
    };
  }, [sessionToken, refreshPlatformData, view, awaitingFirstCluster, awaitingInitialInventory]);

  const loadApplicationRecoveryData = useCallback(async () => {
    const owner = sessionToken;
    if (!owner || resourceSessionOwnerRef.current !== owner) return;
    const response = await listRestorePoints(true, 500);
    if (resourceSessionOwnerRef.current !== owner) return;
    const points = listItems(response);
    const views = points.map(mapRestorePoint);
    setRestorePointCount(views.length);
    setLiveRestorePoints(views);
    setLiveApiRestorePointViews(views);
    setLiveApiRestorePoints(points);
  }, [sessionToken, resourceSessionOwnerRef]);

  const scopedSetters = useMemo(() => ({
    setClusters: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setClusters),
    setLiveClusters: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveClusters),
    setStorage: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setStorage),
    setLiveStorage: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveStorage),
    setPolicies: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setPolicies),
    setLivePolicies: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLivePolicies),
    setTags: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setTags),
    setRestorePointCount: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setRestorePointCount),
    setLiveRestorePoints: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveRestorePoints),
    setLiveApiClusters: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiClusters),
    setLiveApiStorageRepos: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiStorageRepos),
    setLiveApiTasks: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiTasks),
    setLiveApiRestorePointViews: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiRestorePointViews),
    setLiveApiRestorePoints: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiRestorePoints),
    setLiveApiPolicies: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiPolicies),
    setLiveApiPlans: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiPlans),
    setLiveApiApps: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveApiApps),
    setLiveAppTasks: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveAppTasks),
    setLiveRecoveryTasks: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setLiveRecoveryTasks),
    setSelectedCluster: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setSelectedCluster),
    setDefaultClusterId: scopedResourceSetter(resourceSessionOwnerRef, sessionToken, setDefaultClusterId),
  }), [sessionToken, resourceSessionOwnerRef]);

  return {
    ...scopedSetters,
    clusters,
    liveClusters,
    resourceLoadError,
    applicationInventoryLoaded,
    applicationLoadError,
    applicationCatalogReady,
    applicationCatalogError,
    storage,
    liveStorage,
    storageLoading,
    storageLoadError,
    refreshStorage,
    refreshPolicies,
    policyLoadState,
    policies,
    livePolicies,
    tags,
    tagListState,
    tagAttachmentsState,
    restorePointCount,
    liveRestorePoints,
    liveApiClusters,
    liveApiStorageRepos,
    dashboardTasks,
    liveApiTasks,
    liveApiRestorePointViews,
    liveApiRestorePoints,
    liveApiPolicies,
    liveApiPlans,
    liveApiApps,
    liveAppTasks,
    liveRecoveryTasks,
    selectedCluster,
    defaultClusterId,
    clearResources,
    refreshPlatformData,
    loadClusterTopology,
    loadApplicationRecoveryData,
  };
}
