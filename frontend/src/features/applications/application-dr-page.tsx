import { PRESERVE_SESSION_DRAFT_EVENT, rememberDRSessionDraft, restoreDRSessionDraft } from '../../auth/dr-session-draft';
import { useDrTaskEvents } from './use-dr-task-events';
import { takeoverPresentation } from '../recovery/takeover-lifecycle-model';
import { isDRInternalNamespace } from './dr-namespace-visibility';
import { recoveryNamespaceMappings } from '../../lib/drill-wizard';
import { getRestorePointContents } from '../../api/restore-points';
import { RecoveryTaskContext } from '../recovery/recovery-task-context';
import { recoveryNamespaces } from '../recovery/recovery-detail-model';
import { getTask, listTaskEvents, listTasks, createBackupTask, createRecoveryTask, abortTask, cleanupDrillTask } from '../../api/tasks';
import { createTaskDetailLoader } from '../recovery/task-detail-loader';
import { listProtectionPlans, createProtectionPlan, updateProtectionPlan, activateProtectionPlan, reconfigureProtectionPlanStorage, deleteProtectionPlan } from '../../api/protection-plans';
import { useBusinessPermission } from '../../auth/business-access';
import { listApplications, updateApplicationProtection } from '../../api/applications';
import { requestClusterInventory, getInventoryRequestStatus } from '../../api/inventory';
import { listClusters } from '../../api/clusters';
import NamespaceDetailDrawer from './namespace-detail-drawer';
import { useNamespaceDetail } from './use-namespace-detail';
import NamespaceResourcesDrawer from './namespace-resources-drawer';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { AnimatePresence, motion } from 'motion/react';
import {
  AlertCircle, AlertTriangle, Archive, ArrowLeft, Check, CheckCircle2, ChevronDown, ChevronRight,
  Clock, Database, DatabaseBackup, Edit2, Eye, FileCode, Filter, Grid3X3, HardDrive,
  History, Layers, ListChecks, MoreVertical, Play, Plus, RefreshCw, Search, Server,
  ShieldCheck, ShieldOff, Trash2, Upload, X, Zap,
} from 'lucide-react';
import type { Props as DrWizardProps, ProtectConfig } from '../../dr-configuration-modal';
import { useSnapshotStorageInventory } from '../../components/use-snapshot-storage-inventory';
import { useSnapshotStorageTasks } from '../../components/scoped-storage-validation';
import { snapshotStorageSupport } from '../../components/snapshot-storage-model';
import { initialDataProtection } from '../recovery/data-protection-model';
import type { BackupContentResource, RecoveryWizardConfig } from '../../recovery-wizard-modal';
import { lazyWithUpgradeRecovery } from '../../app/lazy-page';
import { DialogModuleFrame, preloadDialog, useDialogPreload } from '../../app/dialog-module';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import { SearchBar } from '../../components/search-bar';
import ListToolbarControls from '../../components/list-toolbar-controls';
import { resourceSelectionValid, type ScopedResourceOption, type ScopedResourceSelection } from '../../components/scoped-resource-selector';
import { formatDateTime, formatLocalDateTime } from '../../lib/date-time';
import { clusterCompatibilityMessage, clustersAreDRCompatible } from '../../lib/cluster-compatibility';
import type { AppItem, Cluster, DRSupportSummary, ResourceCategory, ResourceCategoryKey } from '../clusters/types';
import {
  listItems,
  type ApiApplication, type ApiList, type ApiProtectionPlan, type ApiRestorePoint, type ApiRestorePointView,
  type ApiTask, type ApiTaskCancelResponse, type ApiTaskEvent, type ApiTaskResponse,
  type PolicyItem, type StorageRepo, type TagItem,
} from '../recovery/types';
import { isActiveTaskStatus, isCompletedTaskStatus, isFailedStatus, isSucceededStatus, taskHasWarning } from '../recovery/task-status';
import { mergeTaskSnapshots } from '../recovery/submission-feedback';
import { selectPointedPlanTask } from '../recovery/plan-task-selection';
import { preferTaskSnapshot } from '../recovery/progress-snapshot';
import { protectionCleanupBlockingTasks, forceAbortCandidates, forceAbortBlockedReason } from '../recovery/protection-cleanup-guard';
import { ForceAbortTaskList, type AbortRequestResult } from './force-abort-task-list';
import { DrillCleanupTaskList } from './drill-cleanup-task-list';
import { drillCleanupCandidates, type DrillCleanupCandidate } from './drill-cleanup-model';
import { operationOutcome } from './task-operation-model';
import { useTaskOperationProgress } from './use-task-operation-progress';
import { TaskOperationActions } from './task-operation-actions';
import {
  TaskErrorDetailBlock, TaskErrorStatus, TaskFinalResult, TaskOriginLabel, TaskProcessTimeline,
  canRetryDrActivation, drStatusForPlan, formatAge, formatBytes, formatBytesPerSecond,
  formatEta, formatPercent, hasTaskEventReason, isProtectionPlanCleaning, isProtectionPlanReady,
  mapApplicationStatus, normalizeErrorCode, numberFromUnknown, recordFromUnknown,
  recoveryActionText, recoveryPreparingMessage, resourceCategoryIconMap, resourceCategoryMeta,
  resourceInventoryDetailText, resourceInventoryTitle, shortResourceKind, storageFailurePresentation,
  latestVisibleTaskEventMessage, syncPreparingMessage, taskDetailFullLabel, taskDetailLabel, taskFailureDetails,
  taskFailureSummary, taskProgressInfo, taskStatusDisplay, type ApplicationStage,
} from '../recovery/task-ui';
import {
  ErrorDetailModalFrame, appOverrideKey, buildLabelSelectorOptions, formatNextSyncTime,
  formatPolicyComposition, formatPolicyRetention, formatPolicySchedule, formatScopeLabel,
  listToolbarQueryFields, matchesColumnFilterToken, namespacesFromPayload,
  normalizeResourceCategories, parseColumnFilterToken, recoveryCompletedTargetLabel,
  recoveryCompletedTargetTitle, restorePointDisplayLabel, scriptPayload, taskRestorePointId,
} from './application-support';

const DrConfigurationModal = lazyWithUpgradeRecovery(() => import('../../dr-configuration-modal').then(module => ({ default: module.DrConfigurationModal })));
const ProtectApplicationsWizard = lazyWithUpgradeRecovery(() => import('../../protect-applications-wizard').then(module => ({ default: module.ProtectApplicationsWizard })));
const RecoveryWizardModal = lazyWithUpgradeRecovery(() => import('../../recovery-wizard-modal').then(module => ({ default: module.RecoveryWizardModal })));
const drDialogModules = [ProtectApplicationsWizard, DrConfigurationModal, RecoveryWizardModal];

export default function ApplicationDrPage(props: {
  draftOwner?: string;
  apps: AppItem[];
  clusters: Cluster[];
  currentCluster: Cluster | null;
  storage: StorageRepo[];
  policies: PolicyItem[];
  configurationCatalogReady: boolean;
  protectionPlans: ApiProtectionPlan[];
  setProtectionPlans: React.Dispatch<React.SetStateAction<ApiProtectionPlan[]>>;
  tags: TagItem[];
  stage: 'select' | 'config' | 'run';
  setStage: (stage: 'select' | 'config' | 'run') => void;
  currentClusterId: string | null;
  updateAppTags: (clusterId: string | null, appNames: string[], updater: (currentTags: string[]) => string[]) => void;
  openStorage: () => void;
  openClusters: () => void;
  openPolicies: () => void;
  openTasks: (ids: string[]) => void;
  toast: (msg: string) => void;
  refreshPlatformData: () => Promise<unknown>;
  loadApplicationRecoveryData: () => Promise<void>;
  liveAppTasks: Record<string, ApiTask>;
  setLiveAppTasks: React.Dispatch<React.SetStateAction<Record<string, ApiTask>>>;
  liveRecoveryTasks: Record<string, ApiTask>;
  setLiveRecoveryTasks: React.Dispatch<React.SetStateAction<Record<string, ApiTask>>>;
  liveRestorePoints: ApiRestorePointView[];
  platformTasks: ApiTask[];
}) {
  const { apps: inventoryApps, configurationCatalogReady, clusters, currentCluster, storage, policies, protectionPlans, setProtectionPlans, tags, stage, setStage, currentClusterId, updateAppTags, openStorage, openClusters, openPolicies, toast, refreshPlatformData, loadApplicationRecoveryData, liveAppTasks, setLiveAppTasks, liveRecoveryTasks, setLiveRecoveryTasks, liveRestorePoints } = props;
  const apps = useMemo(() => inventoryApps.filter(app => !isDRInternalNamespace(app, clusters, currentCluster)), [inventoryApps, clusters, currentCluster]);
  const [platformTasks, setPlatformTasks] = useState<ApiTask[]>([]);
  const canManageSync = useBusinessPermission('sync.manage');
  const canExecuteDrill = useBusinessPermission('drill.execute');
  const canExecuteRecovery = useBusinessPermission('recovery.execute');
  const canAbortTasks = useBusinessPermission('task.abort');
  const canDeleteBackups = useBusinessPermission('backup.delete');
  useDialogPreload(drDialogModules);
  const [selectedSelectApps, setSelectedSelectApps] = useState<string[]>([]);
  const [selectedConfigApps, setSelectedConfigApps] = useState<string[]>([]);
  const [selectedRunApps, setSelectedRunApps] = useState<string[]>([]);
  const [expandedPlanNamespaces, setExpandedPlanNamespaces] = useState<string[]>([]);
  const [submittedSyncTasks, setSubmittedSyncTasks] = useState<Record<string, ApiTask>>({});
  const [submittedRecoveryTasks, setSubmittedRecoveryTasks] = useState<Record<string, ApiTask>>({});
  const [submittedTaskPointers, setSubmittedTaskPointers] = useState<Record<string, string | undefined>>({});
  const [syncSubmitting, setSyncSubmitting] = useState(false);
  const [stageMoving, setStageMoving] = useState(false);
  const stageMovingRef = useRef(false);
  const syncSubmittingRef = useRef(false);
  const [recoverySubmitting, setRecoverySubmitting] = useState(false);
  const [protectSubmitting, setProtectSubmitting] = useState(false);
  const protectSubmittingRef = useRef(false);
	const cleanupSubmittingRef = useRef(false);
	const cleanupPollGeneration = useRef(0);
	useEffect(() => () => { cleanupPollGeneration.current += 1; }, [currentClusterId]);
	const [cleaningPlanIds, setCleaningPlanIds] = useState<string[]>([]);
	const [configuringPlanIds, setConfiguringPlanIds] = useState<string[]>([]);
	const [configuringAppNames, setConfiguringAppNames] = useState<string[]>([]);
  const [resourceCatalogLoading, setResourceCatalogLoading] = useState(false);
  const [resourceCatalogLoaded, setResourceCatalogLoaded] = useState(false);
  const resourceCatalogRequestsRef = useRef(new Map<string, { clusterId: string; requestId: string }>());
  const [configAppNames, setConfigAppNames] = useState<string[]>([]);
  const [protectedAppNames, setProtectedAppNames] = useState<string[]>(() => apps.filter(app => app.stage === 'run').map(app => app.name));
  const [appUiOverrides, setAppUiOverrides] = useState<Record<string, Partial<AppItem>>>({});
  const [protectWizardOpen, setProtectWizardOpen] = useState(false);
  const [protectWizardMode, setProtectWizardMode] = useState<'prepare' | 'create' | 'modify'>('create');
  const [protectWizardStep, setProtectWizardStep] = useState<1 | 2 | 3 | 4 | 5 | 6>(1);
  const [protectConfig, setProtectConfig] = useState<ProtectConfig>({
    dataProtection: initialDataProtection(),
    scope: 'all',
    labels: '',
    labelConditions: [] as Array<{ key: string; operator: 'Equals' | 'Not Equals'; value: string }>,
    includeRules: [] as Array<{ group: string; resource: string; name: string; version: string; labels: string }>,
    includedResources: [] as string[],
    includeAllResources: true,
    resourceSelection: { mode: 'all', namespaceScoped: [], clusterScoped: [] } as ScopedResourceSelection,
    labelSelector: { matchLabels: {} as Record<string, string>, matchExpressions: [] as Array<{ key: string; operator: string; values: string[] }> },
    excludedResources: [] as string[],
    storageType: 'local',
    storageId: '',
    policy: '',
    targetCluster: '',
    mergeNamespaces: false,
    excludeRules: [] as Array<{ group: string; resource: string; name: string; version: string; labels: string }>,
    preScripts: [] as Array<{ name: string; size: number; lastModified?: number; content: string; source: 'upload' | 'manual'; isEntry?: boolean }>,
    postScripts: [] as Array<{ name: string; size: number; lastModified?: number; content: string; source: 'upload' | 'manual'; isEntry?: boolean }>,
  });
  const [showAddRuleForm, setShowAddRuleForm] = useState(false);
  const discoveredResourceOptions = useMemo(() => {
    const wizardSelection = protectWizardMode === 'modify'
      ? selectedRunApps
      : (configAppNames.length ? configAppNames : selectedConfigApps);
    const targetNames = new Set(wizardSelection.flatMap(name => {
      const app = apps.find(item => item.name === name);
      return app ? [app.name, app.namespace] : [name];
    }));
    const seen = new Set<string>();
    const namespaceScoped: ScopedResourceOption[] = [];
    let discoveredNamespaceCatalog = false;
    const hasCoreEvents = (currentCluster?.namespaceApis || []).some(resource =>
      resource.scope !== 'cluster' && targetNames.has(resource.namespace) && !resource.group && resource.resource === 'events'
    );
    for (const resource of currentCluster?.namespaceApis || []) {
      if (resource.count <= 0) continue;
      const key = resource.group ? `${resource.resource}.${resource.group}` : resource.resource;
      const clusterResource = resource.scope === 'cluster';
      if (!targetNames.has(resource.namespace)) continue;
      if (!clusterResource) discoveredNamespaceCatalog = true;
      // Keep the UI consistent while older agents roll forward: Kasten's
      // Application endpoint is read-only, and the events.k8s.io endpoint is
      // the cohabitating alias of core/v1 Event already handled by Velero.
      if (!clusterResource && (key === 'applications.apps.kio.kasten.io' || (key === 'events.events.k8s.io' && hasCoreEvents))) continue;
      if (clusterResource) continue;
      const identity = `namespace:${key}`;
      if (seen.has(identity)) continue;
      seen.add(identity);
      namespaceScoped.push({ key, label: resource.kind, kind: resource.kind, detail: `${resource.group || 'core'}/${resource.version} · ${key}`, count: resource.count, names: resource.names, dependencies: resource.dependencies, objectLabels: resource.objectLabels });
    }
    // Older installed agents may not yet report the complete namespace API
    // catalog. Preserve currently observed standard inventory until rolling
    // upgrades deliver the discovery-based counts.
    if (!discoveredNamespaceCatalog) {
      for (const app of apps.filter(item => targetNames.has(item.name) || targetNames.has(item.namespace))) {
        for (const category of app.resourceSummary?.categories || []) {
          for (const item of category.items || []) {
            if (item.count <= 0 || !item.kind) continue;
            const candidates = (currentCluster?.apiResources || []).filter(resource => resource.namespaced && resource.kind === item.kind);
            for (const resource of candidates) {
              const key = resource.group ? `${resource.resource}.${resource.group}` : resource.resource;
              const identity = `namespace:${key}`;
              if (seen.has(identity)) continue;
              seen.add(identity);
              namespaceScoped.push({ key, label: resource.kind, kind: resource.kind, detail: `${resource.group || 'core'}/${resource.version} · ${key}` });
            }
          }
        }
      }
    }
    const byLabel = (a: { label: string; key: string }, b: { label: string; key: string }) => a.label.localeCompare(b.label) || a.key.localeCompare(b.key);
    namespaceScoped.sort(byLabel);
    return { namespaceScoped };
  }, [apps, configAppNames, currentCluster?.apiResources, currentCluster?.namespaceApis, protectWizardMode, selectedConfigApps, selectedRunApps]);
  const [newExcludeRule, setNewExcludeRule] = useState({ group: '', resource: '', name: '', version: '', labels: '' });
  const [editingRuleIndex, setEditingRuleIndex] = useState<number | null>(null);
  const syncTasks: Record<string, ApiTask> = { ...liveAppTasks, ...submittedSyncTasks };
  useEffect(() => {
    if (protectWizardMode !== 'modify' || !protectWizardOpen || discoveredResourceOptions.namespaceScoped.length === 0) return;
    setProtectConfig(previous => {
      let changed = false;
      const includeRules = (previous.resourceSelection.includeRules || []).map(rule => {
        if (rule.mode !== 'object' || rule.dependencies?.length) return rule;
        const option = discoveredResourceOptions.namespaceScoped.find(item => (item.kind || item.label) === rule.resource);
        const dependencies = (rule.names || []).flatMap(name => option?.dependencies?.[name] || []).filter((item, itemIndex, list) => list.findIndex(candidate => candidate.kind === item.kind && candidate.name === item.name) === itemIndex).map(item => ({ ...item, selected: true }));
        if (!dependencies.length) return rule;
        changed = true;
        return { ...rule, dependencies };
      });
      if (!changed) return previous;
      return { ...previous, resourceSelection: { ...previous.resourceSelection, includeRules } };
    });
  }, [protectWizardMode, protectWizardOpen, discoveredResourceOptions.namespaceScoped, setProtectConfig]);
  const recoveryTasks: Record<string, ApiTask> = { ...liveRecoveryTasks, ...submittedRecoveryTasks };
  const setSyncTasks = (updater: any) => {
    if (typeof updater === 'function') {
      setLiveAppTasks(prev => updater(prev));
    } else {
      setLiveAppTasks(updater);
    }
  };
  const [refreshedDrTasks, setRefreshedDrTasks] = useState<Record<string, ApiTask>>({});
  const [taskDetailLoader] = useState(() => createTaskDetailLoader(getTask, listTaskEvents));
  const [syncTaskDetail, updateSyncTaskDetail] = useState<{ app: AppItem; task: ApiTask; failure?: ReturnType<typeof taskFailureSummary> } | null>(null);
  const [taskDetailLoading, setTaskDetailLoading] = useState(false);
  const [taskDetailLoadError, setTaskDetailLoadError] = useState(false);
  const taskDetailRequestRef = useRef(0);
  const setSyncTaskDetail: React.Dispatch<React.SetStateAction<typeof syncTaskDetail>> = value => {
    if (typeof value === 'function') { updateSyncTaskDetail(value); return; }
    const request = ++taskDetailRequestRef.current;
    if (!value) { setTaskDetailLoading(false); updateSyncTaskDetail(null); return; }
    updateSyncTaskDetail({ ...value, task: preferTaskSnapshot(value.task, refreshedDrTasks[value.task.id] || value.task) });
    setTaskDetailLoading(true);
    setTaskDetailLoadError(false);
    void taskDetailLoader.task(value.task.id).then(latest => {
      if (request !== taskDetailRequestRef.current) return;
      setRefreshedDrTasks(prev => ({ ...prev, [latest.id]: preferTaskSnapshot(prev[latest.id], latest) }));
      updateSyncTaskDetail(prev => prev?.task.id === latest.id ? { ...prev, task: preferTaskSnapshot(prev.task, latest), failure: undefined } : prev);
      setTaskDetailLoading(false);
    }).catch(() => {
      if (request === taskDetailRequestRef.current) { setTaskDetailLoading(false); setTaskDetailLoadError(true); }
    });
  };
  const [drTaskEvents, setDrTaskEvents] = useState<Record<string, ApiTaskEvent[]>>({});
  const [resourceDetail, setResourceDetail] = useState<{ app: AppItem } | null>(null);
  const [expandedResourceCells, setExpandedResourceCells] = useState<string[]>([]);
  const [expandedResourceSummaries, setExpandedResourceSummaries] = useState<string[]>([]);
  const [resourceRefreshKey, setResourceRefreshKey] = useState('');
  const [resourceRefreshStatus, setResourceRefreshStatus] = useState<{ key: string; status: string; message?: string } | null>(null);
  const [appBulkMenuOpen, setAppBulkMenuOpen] = useState(false);
  const [drSupportErrorDetail, setDrSupportErrorDetail] = useState<AppItem | null>(null);
  const [operationConfirm, setOperationConfirm] = useState<'force-abort' | 'cleanup-drill' | 'remove-config' | null>(null);
  const [abortSubmitting, setAbortSubmitting] = useState(false);
  const abortSubmittingRef = useRef(false);
  const [abortDialogTasks, setAbortDialogTasks] = useState<ApiTask[]>([]);
  const [abortSelectedIds, setAbortSelectedIds] = useState<string[]>([]);
  const [abortResults, setAbortResults] = useState<Record<string, AbortRequestResult>>({});
  const [abortLoading, setAbortLoading] = useState(false);
  const [abortLoadError, setAbortLoadError] = useState('');
  const abortLoadGeneration = useRef(0);
  const [drillCleanupTasks, setDrillCleanupTasks] = useState<ApiTask[]>([]);
  const [drillCleanupSelected, setDrillCleanupSelected] = useState<string[]>([]);
  const [drillCleanupResults, setDrillCleanupResults] = useState<Record<string, AbortRequestResult>>({});
  const [drillCleanupLoading, setDrillCleanupLoading] = useState(false);
  const [drillCleanupError, setDrillCleanupError] = useState('');
  const [drillCleanupSubmitting, setDrillCleanupSubmitting] = useState(false);
  const drillCleanupSubmittingRef = useRef(false);
  const drillCleanupGeneration = useRef(0);
  const frozenCleanupCandidates = useRef<DrillCleanupCandidate[]>([]);
  const refreshAbortProgress = useTaskOperationProgress('abort', abortResults, setAbortResults, operationConfirm === 'force-abort');
  const refreshCleanupProgress = useTaskOperationProgress('cleanup', drillCleanupResults, setDrillCleanupResults, operationConfirm === 'cleanup-drill');
  const [forceCleanup, setForceCleanup] = useState(false);
  useEffect(() => { setForceCleanup(false); }, [operationConfirm]);
  const namespaceDetail = useNamespaceDetail(protectionPlans);
  const { selectedDetailApp, setSelectedDetailApp, setNamespaceDetailTab, namespaceDetailTaskId, setNamespaceDetailTaskId, setNamespaceRestorePointPage, setNamespaceTaskPage, openNamespaceDetail } = namespaceDetail;
  const currentClusterIdRef = useRef(currentClusterId);
  useEffect(() => {
    if (currentClusterIdRef.current === currentClusterId) return;
    currentClusterIdRef.current = currentClusterId;
    setStage('select');
    setSelectedSelectApps([]);
    setSelectedConfigApps([]);
    setSelectedRunApps([]);
    setConfigAppNames([]);
    setProtectedAppNames(apps.filter(app => app.isProtected).map(app => app.name));
    setAppUiOverrides({});
    setProtectWizardOpen(false);
    setProtectWizardStep(1);
    setSelectedDetailApp(null);
    setNamespaceDetailTab('overview');
    setNamespaceDetailTaskId('');
    setNamespaceRestorePointPage(1);
    setNamespaceTaskPage(1);
    setDrSupportErrorDetail(null);
    setSyncTaskDetail(null);
    setSubmittedSyncTasks({});
    setSubmittedRecoveryTasks({});
    setSubmittedTaskPointers({});
    setPlatformTasks([]);
    setRefreshedDrTasks({});
    setSyncSubmitting(false);
    setRecoverySubmitting(false);
	setCleaningPlanIds([]);
	setConfiguringPlanIds([]);
	setConfiguringAppNames([]);
	cleanupSubmittingRef.current = false;
    setRestoreAction(null);
    setTagAction(null);
    setShowAddRuleForm(false);
    setEditingRuleIndex(null);
    setSyncTasks({});
    setAppBulkMenuOpen(false);
    setOperationConfirm(null);
    setAbortDialogTasks([]);
    setAbortSelectedIds([]);
    setAbortResults({});
    abortLoadGeneration.current++;
    drillCleanupGeneration.current++;
    setDrillCleanupSelected([]);
    setDrillCleanupTasks([]);
    setDrillCleanupResults({});
    setAbortLoading(false);
    setAbortLoadError('');
  // Transaction-owned UI state must only be reset when the operator actually
  // changes clusters. `apps` is refreshed while configuration and cleanup are
  // running; depending on it here used to clear `cleaningPlanIds` on every
  // poll, allowing a stale plan snapshot to flash Ready/Pending mid-cleanup.
  }, [currentClusterId]);

  const [restoreAction, setRestoreAction] = useState<{ mode: 'drill' | 'takeover'; app: AppItem; config: RecoveryWizardConfig } | null>(null);
  const [tagAction, setTagAction] = useState<'attach' | 'detach' | null>(null);
  const [query, setQuery] = useState('');
  const [queryField, setQueryField] = useState('name');
  const [activeTags, setActiveTags] = useState<string[]>([]);
  const [activeFilters, setActiveFilters] = useState<string[]>([]);
  const [visibleConfigColumns, setVisibleConfigColumns] = useState(['drSupport', 'resource', 'workloads', 'network', 'storage', 'config', 'security', 'tags']);
  const [visibleRunColumns, setVisibleRunColumns] = useState(['drStatus', 'backupMethod', 'scope', 'policy', 'repository', 'targetCluster', 'task', 'recoveryTask', 'resource', 'workloads', 'network', 'storage', 'config', 'security', 'tags', 'createdAt']);
  const [wizardPolicySearchQuery, setWizardPolicySearchQuery] = useState('');
  const [wizardPolicyPage, setWizardPolicyPage] = useState(1);
  const preScriptRef = useRef<HTMLInputElement>(null);
  const postScriptRef = useRef<HTMLInputElement>(null);
  const policyOptions = policies.map(policy => ({
    id: policy.id,
    name: policy.name,
    type: formatPolicyComposition(policy.composition),
    schedule: formatPolicySchedule(policy),
    retention: formatPolicyRetention(policy),
    desc: policy.composition === 'manual'
      ? 'Create recovery points only when an operator starts a backup. Retention is not defined by this manual option.'
      : `${formatPolicyComposition(policy.composition)} · ${policy.status}`,
    status: policy.status,
    hasRetention: policy.composition !== 'manual' && policy.composition !== 'schedule',
    bound: policy.bound,
  }));
  const wizardPolicyKeyword = wizardPolicySearchQuery.trim().toLowerCase();
  const filteredPolicyOptions = policyOptions.filter(policy => {
    if (!wizardPolicyKeyword) return true;
    return [policy.name, policy.type, policy.schedule, policy.retention, policy.desc, policy.status].some(value => value.toLowerCase().includes(wizardPolicyKeyword));
  });
  const wizardPolicyPageSize = 4;
  const wizardPolicyTotalPages = Math.max(1, Math.ceil(filteredPolicyOptions.length / wizardPolicyPageSize));
  const paginatedPolicyOptions = filteredPolicyOptions.slice((wizardPolicyPage - 1) * wizardPolicyPageSize, wizardPolicyPage * wizardPolicyPageSize);
  const wizardTargetNames = protectWizardMode === 'modify' ? selectedRunApps : protectWizardMode === 'prepare' ? selectedSelectApps : selectedConfigApps;
  const wizardTargetSummary = wizardTargetNames.length === 1
    ? wizardTargetNames[0]
    : `${wizardTargetNames.length} applications selected`;
  const wizardLabelOptions = buildLabelSelectorOptions(
    wizardTargetNames
      .map(name => apps.find(item => item.name === name))
      .filter((app): app is AppItem => Boolean(app))
  );
  const targetClusterOptions = clusters.map(cluster => ({
    id: cluster.id,
    name: cluster.name,
    region: cluster.region,
    version: cluster.version,
    nodes: cluster.nodes,
    namespaces: cluster.namespaces,
    applications: cluster.applications,
    isCurrent: currentCluster?.id === cluster.id,
    clusterType: cluster.clusterType,
    compatible: clustersAreDRCompatible(currentCluster?.clusterType, cluster.clusterType),
    connectionStatus: cluster.connectionStatus,
    incompatibilityReason: clusterCompatibilityMessage(currentCluster?.clusterType),
  }));
  const displayApps = apps.map(app => ({ ...app, ...(appUiOverrides[appOverrideKey(app)] || {}) }));
  const stageOf = (app: AppItem): ApplicationStage => app.stage || (app.isProtected ? 'run' : 'select');
  const selectRows = displayApps.filter(app => stageOf(app) === 'select');
  const pendingRows = displayApps.filter(app => stageOf(app) === 'config');
  const protectedAppRows = displayApps.filter(app => stageOf(app) === 'run');
  const buildMergedProtectedRows = (rows: AppItem[]): AppItem[] => {
    const byPlan = new Map<string, AppItem[]>();
    const unplanned: AppItem[] = [];
    rows.forEach(app => {
      if (!app.protectionPlanId) {
        unplanned.push(app);
        return;
      }
      byPlan.set(app.protectionPlanId, [...(byPlan.get(app.protectionPlanId) || []), app]);
    });
    const merged: AppItem[] = [...unplanned];
    byPlan.forEach((members, planId) => {
      const ordered = [...members].sort((a, b) => (a.namespace || a.name).localeCompare(b.namespace || b.name));
      const first = ordered[0];
      const plan = protectionPlans.find(item => item.id === planId);
      const planAppCount = plan?.appIds?.length || 0;
      if (ordered.length <= 1 || planAppCount <= 1) {
        merged.push(first);
        return;
      }
      const namespaces = ordered.map(app => app.namespace || app.name);
      merged.push({
        ...first,
        name: `plan:${planId}`,
        namespace: namespaces.join(', '),
        memberApps: ordered,
        isMergedPlan: true,
        protectionPlanId: planId,
        protectionPlanCreatedAt: plan?.createdAt || first.protectionPlanCreatedAt,
        workloadCount: ordered.reduce((sum, app) => sum + (app.workloadCount || 0), 0),
        serviceCount: ordered.reduce((sum, app) => sum + (app.serviceCount || 0), 0),
        ingressCount: ordered.reduce((sum, app) => sum + (app.ingressCount || 0), 0),
        configMapCount: ordered.reduce((sum, app) => sum + (app.configMapCount || 0), 0),
        secretCount: ordered.reduce((sum, app) => sum + (app.secretCount || 0), 0),
        pvcCount: ordered.reduce((sum, app) => sum + (app.pvcCount || 0), 0),
        pvCapacityBytes: ordered.reduce((sum, app) => sum + (app.pvCapacityBytes || 0), 0),
        tags: Array.from(new Set(ordered.flatMap(app => app.tags || []))),
      });
    });
    return merged.sort((a, b) => {
      const planTimeDelta = (b.protectionPlanCreatedAt || '').localeCompare(a.protectionPlanCreatedAt || '');
      if (planTimeDelta !== 0) return planTimeDelta;
      return (a.memberApps?.[0]?.namespace || a.namespace || a.name).localeCompare(b.memberApps?.[0]?.namespace || b.namespace || b.name);
    });
  };
  const protectedRows = buildMergedProtectedRows(protectedAppRows);
  const runPlanIds = [...new Set(protectedRows.map(app => app.protectionPlanId).filter((id): id is string => Boolean(id)))].sort();
  const runPlanKey = runPlanIds.join('|');
  const planRevisionKey = protectionPlans.filter(plan => runPlanIds.includes(plan.id)).map(plan => JSON.stringify([plan.id, plan.updatedAt, plan.latestSyncTaskId, plan.latestRecoveryTaskId, plan.status])).sort().join('|');
  const submittedTaskKey = [...Object.values(submittedSyncTasks), ...Object.values(submittedRecoveryTasks)].map(task => task.id).sort().join('|');
  const completedSyncTaskKey = [...new Set([...platformTasks, ...Object.values(refreshedDrTasks)].filter(task => task.type === 'backup' && isCompletedTaskStatus(task.status) && runPlanIds.includes(task.protectionPlanId || '')).map(task => task.id))].sort().join('|');
  useEffect(() => {
    if (stage !== 'run' || !runPlanKey) return;
    void loadApplicationRecoveryData().catch(() => undefined);
  }, [stage, runPlanKey, planRevisionKey, completedSyncTaskKey, loadApplicationRecoveryData]);
  useEffect(() => {
    if (stage !== 'run' || !runPlanKey) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const load = async () => {
      try {
        const result = await listTasks({ protectionPlanIds: runPlanKey.split('|'), latestPerPlanType: true, view: 'summary', types: ['backup', 'restore', 'drill', 'takeover', 'storage-sync', 'schedule-sync', 'protection-cleanup', 'retention-cleanup', 'task-abort'] });
        if (cancelled) return;
        const tasks = listItems(result);
        setPlatformTasks(previous => mergeTaskSnapshots(previous.filter(item => tasks.some(task => task.id === item.id)), tasks));
        const awaitingSubmission = [...Object.values(submittedSyncTasks), ...Object.values(submittedRecoveryTasks)].some(task => {
          const plan = protectionPlans.find(item => item.id === task.protectionPlanId);
          const pointer = task.type === 'backup' ? plan?.latestSyncTaskId : plan?.latestRecoveryTaskId;
          return (!pointer || pointer === task.id || pointer === submittedTaskPointers[task.id]) && !tasks.some(item => item.id === task.id);
        });
        if (awaitingSubmission || tasks.some(task => isActiveTaskStatus(task.status))) timer = setTimeout(load, 2000);
      } catch {
        if (!cancelled) timer = setTimeout(load, 5000);
      }
    };
    void load();
    return () => { cancelled = true; if (timer) clearTimeout(timer); };
  }, [stage, runPlanKey, planRevisionKey, submittedTaskKey]);
  const namespaceRows = stage === 'select' ? selectRows : pendingRows;
  const protectedCount = protectedRows.length;
  const pendingCount = pendingRows.length;
  const protectionPlanForApp = (app: AppItem) => {
    if (!app.protectionPlanId) return undefined;
	const plan = protectionPlans.find(plan => plan.id === app.protectionPlanId);
	if (cleaningPlanIds.includes(app.protectionPlanId) && plan?.status !== 'cleanup_failed') {
		return { ...(plan || { id: app.protectionPlanId }), status: 'cleaning' } as ApiProtectionPlan;
	}
	if (!plan?.status && configuringPlanIds.includes(app.protectionPlanId)) {
		return { ...plan, id: app.protectionPlanId, status: 'configuring' } as ApiProtectionPlan;
	}
	return plan;
  };
  const planStorageSizeForApp = (app: AppItem) => {
    const plan = protectionPlanForApp(app);
    if (!plan) return { label: '', title: app.storage || 'Repository' };
    const size = recordFromUnknown(plan.planStorageSize);
    const totalBytes = numberFromUnknown(size.totalBytes);
    if (typeof size.totalBytes !== 'number') return { label: 'Pending collection', title: app.storage || 'Repository' };
    const metadataBytes = numberFromUnknown(size.metadataBytes);
    const kopiaBytes = numberFromUnknown(size.kopiaBytes);
    const title = [
      `Repository: ${app.storage || 'Unknown'}`,
      `Used: ${formatBytes(totalBytes)}`,
      metadataBytes > 0 ? `Metadata: ${formatBytes(metadataBytes)}` : '',
      kopiaBytes > 0 ? `Kopia: ${formatBytes(kopiaBytes)}` : '',
    ].filter(Boolean).join('; ');
    return { label: `Used ${formatBytes(totalBytes)}`, title };
  };
  const nextSyncLabelForApp = (app: AppItem) => {
    const plan = protectionPlanForApp(app);
    if (!plan || !isProtectionPlanReady(plan.status)) return '';
    const policy = policies.find(item => item.id === plan.policyId);
    const next = formatNextSyncTime(plan.nextFireAt);
    if (next) return `Next: ${next}`;
    if (policy?.composition === 'manual') return 'Manual only';
    if (!policy && plan.scheduleEnabled === false) return 'Manual only';
    return '';
  };
  const renderNextSyncHint = (app: AppItem) => {
    const label = nextSyncLabelForApp(app);
    return label ? <small className="hbdr-dr-next-sync">{label}</small> : null;
  };
  const policyLabelForApp = (app: AppItem) => app.policy || (protectionPlanForApp(app)?.policyId ? 'Policy details unavailable' : 'Manual only');
  const backupMethodForApp = (app: AppItem) => {
    switch (protectionPlanForApp(app)?.dataProtection?.mode) {
      case 'snapshot-crash-consistent': return 'CSI snapshot';
      case 'live-filesystem': return 'Live file-level';
      case 'application-consistent': return 'Application-consistent CSI';
      default: return '—';
    }
  };
  const drStatusMetaForApp = (app: AppItem) => drStatusForPlan(protectionPlanForApp(app)?.status);
  const storageFailureForApp = (app: AppItem) => {
    const plan = protectionPlanForApp(app);
    if (!plan) return null;
    const task = platformTasks
      .filter(item => item.type === 'storage-sync' && item.protectionPlanId === plan.id && item.status.toLowerCase() === 'failed')
      .sort((a, b) => (b.completedAt || b.createdAt || '').localeCompare(a.completedAt || a.createdAt || ''))[0];
    const presentation = storageFailurePresentation(task);
    return task && presentation ? { task, presentation } : null;
  };
  const cleanupFailureForApp = (app: AppItem) => {
		const plan = protectionPlanForApp(app);
		if (!plan || (plan.status || '').toLowerCase() !== 'cleanup_failed') return null;
		const task = platformTasks
			.filter(item => item.type === 'protection-cleanup' && item.protectionPlanId === plan.id && item.status.toLowerCase() === 'failed')
			.sort((a, b) => (b.completedAt || b.createdAt || '').localeCompare(a.completedAt || a.createdAt || ''))[0];
		if (!task) return null;
		const raw = (task.errorMessage || task.errorCode || '').trim();
		const transient = /etcdserver: request timed out|context deadline exceeded|temporarily unavailable|connection refused|connection reset|unexpected eof/i.test(raw);
		return {
			task,
			message: transient
				? `Source cluster Kubernetes API/etcd temporarily timed out: ${raw}`
				: raw || 'Protection resource cleanup failed.',
			solution: transient
				? 'The cleanup is safe to retry. Check source-cluster API health if it fails repeatedly.'
				: 'Open task details, correct the reported cluster, permission, or storage problem, then retry cleanup.',
		};
	};
  const retryDrActivation = async (app: AppItem) => {
    const plan = protectionPlanForApp(app);
    if (!plan) {
      toast('No protection plan is associated with this namespace');
      return;
    }
    if (!canRetryDrActivation(plan.status)) {
      toast('Protection plan activation is not retryable in the current state');
      return;
    }
    setProtectionPlans(prev => prev.map(item => item.id === plan.id ? { ...item, status: 'activating_storage' } : item));
    try {
      const updated = await activateProtectionPlan(plan.id);
      setProtectionPlans(prev => prev.map(item => item.id === plan.id ? { ...item, ...updated, status: updated.status || 'activating_storage' } : item));
      toast(updated.warning ? `Activation retry submitted: ${updated.warning}` : 'Activation retry submitted');
      void refreshPlatformData();
    } catch (error) {
      setProtectionPlans(prev => prev.map(item => item.id === plan.id ? { ...item, status: plan.status } : item));
      toast('Failed to retry activation: ' + (error instanceof Error ? error.message : 'unknown error'));
    }
  };
	const operationTaskForApp = (app: AppItem) => {
		const plan = protectionPlanForApp(app);
		if (!plan) return null;
		return platformTasks
			.filter(task => task.protectionPlanId === plan.id && ['storage-sync', 'schedule-sync', 'protection-cleanup'].includes(task.type))
			.sort((a, b) => (b.createdAt || '').localeCompare(a.createdAt || ''))[0] || null;
	};
	const openPlanExecutionLog = (app: AppItem) => {
		const task = operationTaskForApp(app);
		if (task) setSyncTaskDetail({ app, task, failure: isFailedStatus(task.status) ? taskFailureSummary(task) : undefined });
		else toast('Execution log is not available yet. Configuration has been saved and background work is starting.');
	};
  const reconfigureDrStorage = async (app: AppItem) => {
    const plan = protectionPlanForApp(app);
    if (!plan) {
      toast('No protection plan is associated with this namespace');
      return;
    }
    setProtectionPlans(prev => prev.map(item => item.id === plan.id ? { ...item, status: 'activating_storage' } : item));
    try {
      const updated = await reconfigureProtectionPlanStorage(plan.id);
      setProtectionPlans(prev => prev.map(item => item.id === plan.id ? { ...item, ...updated, status: updated.status || 'activating_storage' } : item));
      toast(updated.warning ? `Storage reconfigure submitted: ${updated.warning}` : 'Storage reconfigure submitted');
      void refreshPlatformData();
    } catch (error) {
      setProtectionPlans(prev => prev.map(item => item.id === plan.id ? { ...item, status: plan.status } : item));
      toast('Failed to reconfigure storage: ' + (error instanceof Error ? error.message : 'unknown error'));
    }
  };
  useDrTaskEvents({ syncTaskDetail, setSyncTaskDetail, namespaceDetailTaskId, drTaskEvents, setDrTaskEvents, setRefreshedTasks: setRefreshedDrTasks, taskDetailLoader });
  const unitMembers = (app: AppItem) => app.memberApps?.length ? app.memberApps : [app];
  const unitNamespaces = (app: AppItem) => unitMembers(app).map(item => item.namespace || item.name);
  const taskForUnit = (tasks: Record<string, ApiTask>, app: AppItem, allowedTypes: string[] = ['backup']) => {
    const planId = String(app.protectionPlanId || '').trim();
    if (!planId) return undefined;
    const plan = protectionPlanForApp(app);
    const localTasks = Object.values(tasks);
    const platformPlanTasks = platformTasks.filter(task => allowedTypes.includes(task.type) && String(task.protectionPlanId || task.payload?.protectionPlanId || '').trim() === planId);
    const candidates = mergeTaskSnapshots(localTasks, platformPlanTasks).map(task => preferTaskSnapshot(refreshedDrTasks[task.id], task));
    const matching = candidates
      .filter(task => {
        const taskPlanId = String(task?.protectionPlanId || task?.payload?.protectionPlanId || '').trim();
        return taskPlanId === planId && allowedTypes.includes(task.type);
      });
    const latestTaskId = allowedTypes.length === 1 && allowedTypes[0] === 'backup'
      ? plan?.latestSyncTaskId
      : allowedTypes.some(type => ['drill', 'restore', 'takeover'].includes(type))
        ? plan?.latestRecoveryTaskId
        : '';
    const submitted = selectPointedPlanTask(Object.values(allowedTypes.includes('backup') ? submittedSyncTasks : submittedRecoveryTasks)
      .filter(task => allowedTypes.includes(task.type) && String(task.protectionPlanId || task.payload?.protectionPlanId || '').trim() === planId));
    const submission = submitted && Object.hasOwn(submittedTaskPointers, submitted.id)
      ? { id: submitted.id, previousTaskId: submittedTaskPointers[submitted.id] } : undefined;
    const selected = selectPointedPlanTask(matching, latestTaskId, submission);
    return selected ? preferTaskSnapshot(refreshedDrTasks[selected.id], selected) : undefined;
  };
  const recoveryTaskForUnit = (app: AppItem) => taskForUnit(recoveryTasks, app, ['restore', 'drill', 'takeover']);
  // Keep the accepted task as an anchor until another operation replaces it.
  // Seeing it in a task poll does not mean the plan pointer has caught up yet.
  const normalizedQuery = query.trim().toLowerCase();
  const queryValueForApp = (app: AppItem, field: string) => {
    const profile = profileOf(app);
    const recoveryTask = recoveryTaskForUnit(app);
    if (field === 'namespace') return unitNamespaces(app).join(' ');
    if (field === 'policy') return app.policy || '';
    if (field === 'storage' || field === 'repository') return app.storage || '';
    if (field === 'target' || field === 'targetCluster') return app.targetCluster || 'Backup only';
    if (field === 'resource') return normalizeResourceCategories(app).map(category => `${category.label} ${category.total}`).join(' ');
    if (field === 'drStatus') return drStatusMetaForApp(app).label;
    if (field === 'backupMethod') return backupMethodForApp(app);
    if (field === 'drSupport') return drSupportMetaForApp(app).label;
    if (field === 'status') return stageOf(app) === 'run' ? 'protected' : stageOf(app) === 'config' ? 'pending_protection' : 'unprotected';
    if (field === 'scope') return formatScopeLabel(profile.scope);
    if (field === 'task') {
      const task = taskForUnit(syncTasks, app);
      return task ? `${task.type} ${task.status} ${task.progress || 0}` : app.lastBackup || '';
    }
    if (field === 'recoveryTask') return recoveryTask ? `${recoveryTask.type} ${recoveryTask.status} ${recoveryNamespaces(recoveryTask, 'target').join(', ')}` : '';
    if (field === 'createdAt') return app.protectionPlanCreatedAt ? formatDateTime(app.protectionPlanCreatedAt) : '';
    if (field === 'tags') return (app.tags || []).join(' ');
    return app.name;
  };
  const appHasTag = (app: AppItem, tag: string) => {
    return unitMembers(app).some(member => (member.tags || []).includes(tag));
  };
  const appMatchesFilter = (app: AppItem, filter: string) => {
    const profile = profileOf(app);
    // Keep the optimistic submit state visible while the refreshed row is
    // temporarily missing its protectionPlanId.
    const task = taskForUnit(syncTasks, app) || submittedSyncTasks[app.name];
    const recoveryTask = recoveryTaskForUnit(app);
    if (filter === 'active') return unitMembers(app).some(member => member.status === 'Active' || member.status === 'Running');
    if (filter === 'protected') return stageOf(app) === 'run';
    if (filter === 'pending') return stageOf(app) === 'config';
    if (filter === 'unprotected') return stageOf(app) === 'select';
    if (filter === 'syncing') return isActiveTaskStatus(task?.status);
    if (filter === 'completed') return isCompletedTaskStatus(task?.status) || Boolean(app.lastBackup);
    if (filter === 'recovering') return isActiveTaskStatus(recoveryTask?.status);
    if (filter === 'warning') return profile.taskStatus === 'warning' || profile.score < 90 || isDRUnsupported(app);
    if (filter === 'supported') return !isDRSupportUnknown(app) && !isDRUnsupported(app);
    if (filter === 'unsupported') return isDRUnsupported(app);
    if (filter === 'notChecked') return isDRSupportUnknown(app);
    if (filter === 'hasPvc') return unitMembers(app).some(member => (member.pvcCount || member.resourceSummary?.pvcs || 0) > 0);
    if (filter === 'stateless') return unitMembers(app).every(member => (member.pvcCount || member.resourceSummary?.pvcs || 0) === 0);
    if (filter === 'manualOnly') return stageOf(app) === 'run' && !protectionPlanForApp(app)?.policyId;
    if (filter === 'scheduled') return stageOf(app) === 'run' && Boolean(protectionPlanForApp(app)?.policyId);
    return true;
  };
  const matchesQuery = (app: AppItem) => {
    const queryMatched = !normalizedQuery || queryValueForApp(app, queryField).toLowerCase().includes(normalizedQuery);
    const tagsMatched = activeTags.length === 0 || activeTags.some(tag => appHasTag(app, tag));
    const filtersMatched = activeFilters.length === 0 || activeFilters.every(filter => {
      if (parseColumnFilterToken(filter)) return matchesColumnFilterToken(filter, field => queryValueForApp(app, field));
      return appMatchesFilter(app, filter);
    });
    return queryMatched && tagsMatched && filtersMatched;
  };
  const resourceProfiles: Record<string, {
    uid: string;
    resources: Array<[string, number]>;
    pvc: string;
    capacity: string;
    age: string;
    score: number;
    scope: string;
    scopeTag?: string;
    taskStatus: 'normal' | 'warning';
  }> = {};
  const profileOf = (app: AppItem) => resourceProfiles[app.name] || {
    uid: `${app.namespace.slice(0, 3)}-000`,
    resources: [['DEP', 1], ['SVC', 1]],
    pvc: app.storage ? '1 PVC mounted' : 'No persistent volume',
    capacity: app.storage ? '10.0 GB' : '0 GB',
    age: app.lastBackup || '1 days ago',
    score: app.isProtected ? 90 : 70,
    scope: app.isProtected
      ? (protectionPlanForApp(app)?.resourceSelection?.mode || 'all')
      : 'Pending Selection',
    scopeTag: undefined as string | undefined,
    taskStatus: app.isProtected ? 'normal' as const : 'warning' as const,
  };
  const resourceSummaryTotal = (app: AppItem) => normalizeResourceCategories(app).reduce((sum, category) => sum + category.total, 0);
  const resourceSummaryTotalForUnit = (app: AppItem) => unitMembers(app).reduce((sum, member) => sum + resourceSummaryTotal(member), 0);
  const drSupportForApp = (app: AppItem): DRSupportSummary | undefined => app.resourceSummary?.drSupport;
  const drSupportStatus = (app: AppItem): string => (drSupportForApp(app)?.status || '').toLowerCase();
  const isDRSupportUnknown = (app: AppItem): boolean => unitMembers(app).some(member => !drSupportStatus(member));
  const isAgentNamespace = (app: AppItem): boolean => unitMembers(app).some(member => isDRInternalNamespace(member, clusters, currentCluster));
  const isDRUnsupported = (app: AppItem): boolean => isAgentNamespace(app) || unitMembers(app).some(member => drSupportStatus(member) === 'unsupported');
  const formatUnsupportedStorageSummary = (support: DRSupportSummary): string => {
    const checks = (support.checks || []).filter(check => (check.status || '').toLowerCase() === 'unsupported');
    const detected = checks.map(check => {
      const storage = check.storageClass || 'unknown StorageClass';
      const pvType = check.volumeType || 'unknown PV type';
      const provisioner = check.provisioner ? `, provisioner ${check.provisioner}` : '';
      return `${check.name || 'PVC'}: ${storage} / ${pvType}${provisioner}`;
    });
    return [
      'Storage type is not supported for DR.',
      'Supported: stateless namespaces, or PVCs backed by portable CSI storage such as Longhorn.',
      'Unsupported: local-path, hostPath, and local PV storage.',
      detected.length > 0 ? `Detected in this namespace:\n${detected.map(item => `- ${item}`).join('\n')}` : '',
      'Impact: this namespace cannot be moved to Setup DR until its PVCs use supported storage.',
    ].filter(Boolean).join('\n');
  };
  const drSupportMetaForApp = (app: AppItem) => {
    if (isAgentNamespace(app)) {
      return { label: 'System', tone: 'unsupported' as const, sort: 0, title: 'The HyperCDR Agent namespace is managed by the platform and cannot be protected as an application.' };
    }
    const unsupported = unitMembers(app).filter(member => drSupportStatus(member) === 'unsupported');
    if (unsupported.length > 0) {
      const details = unsupported.map(member => {
        const support = drSupportForApp(member) || {};
        return `${member.namespace || member.name}\n${formatUnsupportedStorageSummary(support)}`;
      });
      return { label: 'Unsupported', tone: 'unsupported' as const, sort: 0, title: details.join('\n\n') };
    }
    const unknown = unitMembers(app).find(member => !drSupportStatus(member));
    if (unknown) {
      return {
        label: 'Not checked',
        tone: 'unknown' as const,
        sort: 1,
        title: 'DR support has not been checked yet. The system will check namespace storage before moving it to Setup DR.',
      };
    }
    const warning = unitMembers(app).find(member => drSupportStatus(member) === 'warning');
    if (warning) {
      return { label: 'Warning', tone: 'warning' as const, sort: 2, title: drSupportForApp(warning)?.reason || 'DR support needs attention' };
    }
    return { label: 'Supported', tone: 'supported' as const, sort: 3, title: 'Namespace storage is eligible for DR protection.' };
  };
  const unsupportedDRChecksForApp = (app: AppItem) => unitMembers(app).flatMap(member => {
    const support = drSupportForApp(member);
    return (support?.checks || [])
      .filter(check => (check.status || '').toLowerCase() === 'unsupported')
      .map(check => ({
        namespace: member.namespace || member.name,
        kind: check.kind || 'PVC',
        resource: check.name || 'unknown',
        reason: check.reason || 'The application uses a non-portable storage type.',
        storageClass: check.storageClass || 'unknown',
        pvType: check.volumeType || 'unknown',
        provisioner: check.provisioner || 'unknown',
      }));
  });
  const drSupportFailureForApp = (app: AppItem) => {
    const namespace = app.namespace || app.name;
    const details = drSupportMetaForApp(app).title || 'This namespace contains storage that is not eligible for DR.';
    return {
      code: '100201',
      title: 'Unsupported DR Storage',
      description: `${namespace} contains storage that is not eligible for DR.`,
      fullText: details,
    };
  };
  const drSupportFailureDetailsForApp = (app: AppItem) => {
    const checks = unsupportedDRChecksForApp(app);
    if (checks.length === 0) {
      return drSupportFailureForApp(app).fullText.split('\n').map(line => line.trim()).filter(Boolean);
    }
    return [
      'Storage type is not supported for DR.',
      'Supported: stateless namespaces, or PVCs backed by portable CSI storage such as Longhorn.',
      'Unsupported: local-path, hostPath, and local PV storage.',
      ...checks.map(check => `${check.namespace} / ${check.kind}/${check.resource}: storageClass=${check.storageClass}, volumeType=${check.pvType}, provisioner=${check.provisioner}`),
      'Impact: this namespace cannot be moved to Setup DR until its PVCs use supported storage.',
    ];
  };
  const renderDRSupportBadge = (app: AppItem) => {
    const meta = drSupportMetaForApp(app);
    const Icon = meta.tone === 'unsupported' ? AlertTriangle : meta.tone === 'warning' ? AlertCircle : meta.tone === 'unknown' ? Clock : CheckCircle2;
    const checks = unsupportedDRChecksForApp(app);
    const reasons = Array.from(new Set(checks.map(check => check.reason).filter(Boolean)));
    const recommendation = checks.some(check => check.kind.toLowerCase() === 'pvc' || check.storageClass !== 'unknown')
      ? 'Move the affected PVC to portable CSI storage, such as Longhorn.'
      : 'Replace or reconfigure the affected resource before enabling DR.';
    const badgeContent = (
      <>
        <Icon size={13} />
        <span>{meta.label}</span>
      </>
    );
    return (
      <span className="hbdr-dr-support-wrap">
        <span className={`hbdr-dr-support-badge hbdr-dr-support-${meta.tone}`} aria-label={meta.title}>
          {badgeContent}
        </span>
        {meta.tone === 'unsupported' && !isAgentNamespace(app) && (
          <span className="hbdr-dr-support-error-popover" role="tooltip">
            <strong><AlertTriangle size={15} /> DR is not supported</strong>
            <em>This application does not meet the requirements for DR.</em>
            <span className="hbdr-dr-support-error-section">
              <b>Reason</b>
              <small>{reasons[0] || 'One or more application resources are not supported for DR.'}</small>
              {reasons.length > 1 && <small>+{reasons.length - 1} more reason{reasons.length > 2 ? 's' : ''}</small>}
            </span>
            {checks.length > 0 && (
              <span className="hbdr-dr-support-error-section">
                <b>Affected resources</b>
                <span className="hbdr-dr-support-error-list">
                  {checks.slice(0, 3).map((check, index) => (
                    <small key={`${check.namespace}-${check.resource}-${index}`}>
                      {check.kind}/{check.resource} · {check.storageClass !== 'unknown' ? check.storageClass : check.pvType}
                    </small>
                  ))}
                  {checks.length > 3 && <small>+{checks.length - 3} more resources</small>}
                </span>
              </span>
            )}
            <span className="hbdr-dr-support-error-section">
              <b>Recommendation</b>
              <small>{recommendation}</small>
            </span>
          </span>
        )}
      </span>
    );
  };
  const appSortValue = (app: AppItem, column: string): string | number => {
    const profile = profileOf(app);
    const task = taskForUnit(syncTasks, app);
    const recoveryTask = recoveryTaskForUnit(app);
    if (column === 'name') return app.name;
    if (column === 'namespace') return unitNamespaces(app).join(' ');
    if (column === 'status') return app.status || '';
    if (column === 'resource') return resourceSummaryTotalForUnit(app);
    if (column === 'drSupport') return drSupportMetaForApp(app).sort;
    if (resourceCategoryMeta.some(meta => meta.key === column)) {
      return normalizeResourceCategories(app).find(category => category.key === column)?.total || 0;
    }
    if (column === 'protection') return app.stage === 'run' ? 2 : app.stage === 'config' ? 1 : 0;
    if (column === 'drStatus') return drStatusMetaForApp(app).label;
    if (column === 'score') return profile.score;
    if (column === 'scope') return profile.scopeTag ? `${formatScopeLabel(profile.scope)} ${profile.scopeTag}` : formatScopeLabel(profile.scope);
    if (column === 'policy') return app.policy || '';
    if (column === 'repository') return app.storage || '';
    if (column === 'targetCluster') return app.targetCluster || 'Backup only';
    if (column === 'task') return task ? `${task.status} ${task.progress}` : 'no task';
    if (column === 'recoveryTask') return recoveryTask ? `${recoveryTask.type} ${recoveryTask.status} ${recoveryTask.progress}` : 'no recovery task';
    if (column === 'createdAt') return app.protectionPlanCreatedAt || '';
    if (column === 'tags') return (app.tags || [])
      .map(tagId => tags.find(item => item.id === tagId)?.name || tagId)
      .join(' ');
    if (column === 'lastBackup') return app.lastBackup || '';
    return queryValueForApp(app, column);
  };
  const visibleNamespaceRows = namespaceRows.filter(matchesQuery);
  const visibleProtectedRows = protectedRows.filter(matchesQuery);
  const stageCards = [
    { key: 'select' as const, title: 'Select application', desc: 'Choose namespaces on the source cluster to protect.', count: selectRows.filter(app => !isDRUnsupported(app)).length, metric: 'Eligible', icon: Layers },
    { key: 'config' as const, title: 'Set up DR', desc: 'Set the backup scope, destination, and protection policy.', count: pendingCount, metric: 'Pending setup', icon: ShieldCheck },
    { key: 'run' as const, title: 'Run DR', desc: 'Sync data, run recovery drills, and take over when needed.', count: protectedCount, metric: 'Protected', icon: Play },
  ];
  const isRunStage = stage === 'run';
  const currentRows = isRunStage ? visibleProtectedRows : visibleNamespaceRows;
  const configSnapshotCheck = stage === 'config' && !protectWizardOpen;
  const configInventory = useSnapshotStorageInventory(currentClusterId, configSnapshotCheck ? currentRows.flatMap(unitNamespaces) : [], configSnapshotCheck);
  const configStorage = useSnapshotStorageTasks(currentClusterId, configSnapshotCheck);
  const resourceColumns = [
    { value: 'workloads', label: 'Workloads' },
    { value: 'network', label: 'Network' },
    { value: 'storage', label: 'Storage' },
    { value: 'config', label: 'Config' },
    { value: 'security', label: 'Security' },
  ];
  const appConfigColumns = [
    { value: 'drSupport', label: 'DR Support' },
    ...resourceColumns,
    { value: 'resource', label: 'Namespace / Resource Summary' },
    { value: 'tags', label: 'Tags' },
  ];
  const appRunColumns = [
    { value: 'resource', label: 'Namespace / Resource Summary' },
    { value: 'drStatus', label: 'DR Config' },
    { value: 'backupMethod', label: 'Backup Method' },
    { value: 'scope', label: 'Scope' },
    { value: 'policy', label: 'Policy' },
    { value: 'repository', label: 'Repository' },
    { value: 'targetCluster', label: 'DR Pair' },
    { value: 'task', label: 'Sync Status' },
    { value: 'recoveryTask', label: 'Recovery Status' },
    ...resourceColumns,
    { value: 'tags', label: 'Tags' },
    { value: 'createdAt', label: 'Create Time' },
  ];
  const visibleAppColumns = isRunStage ? visibleRunColumns : visibleConfigColumns;
  const appColumns = isRunStage ? appRunColumns : appConfigColumns;
  const appQueryFields = listToolbarQueryFields([
    { value: 'namespace', label: 'Namespace' },
  ], appColumns, visibleAppColumns);
  const appFilterChoices = isRunStage
    ? [
      { value: 'protected', label: 'Protected', count: currentRows.filter(app => appMatchesFilter(app, 'protected')).length },
      { value: 'syncing', label: 'Syncing', count: currentRows.filter(app => appMatchesFilter(app, 'syncing')).length },
      { value: 'recovering', label: 'Recovering', count: currentRows.filter(app => appMatchesFilter(app, 'recovering')).length },
      { value: 'completed', label: 'Has Restore Point', count: currentRows.filter(app => appMatchesFilter(app, 'completed')).length },
      { value: 'scheduled', label: 'Schedule Enabled', count: currentRows.filter(app => appMatchesFilter(app, 'scheduled')).length },
      { value: 'manualOnly', label: 'Manual Only', count: currentRows.filter(app => appMatchesFilter(app, 'manualOnly')).length },
      { value: 'warning', label: 'Needs Attention', count: currentRows.filter(app => appMatchesFilter(app, 'warning')).length },
    ]
    : [
      { value: 'active', label: 'Runtime Active', count: currentRows.filter(app => appMatchesFilter(app, 'active')).length },
      { value: 'supported', label: 'DR Supported', count: currentRows.filter(app => appMatchesFilter(app, 'supported')).length },
      { value: 'unsupported', label: 'DR Unsupported', count: currentRows.filter(app => appMatchesFilter(app, 'unsupported')).length },
      { value: 'notChecked', label: 'Not Checked', count: currentRows.filter(app => appMatchesFilter(app, 'notChecked')).length },
      { value: 'hasPvc', label: 'Has PVC', count: currentRows.filter(app => appMatchesFilter(app, 'hasPvc')).length },
      { value: 'stateless', label: 'Stateless', count: currentRows.filter(app => appMatchesFilter(app, 'stateless')).length },
      { value: 'warning', label: 'Needs Attention', count: currentRows.filter(app => appMatchesFilter(app, 'warning')).length },
    ];
  const appColumnMinWidth = (column: string) => {
    if (column === 'name') return 150;
    if (column === 'resource') return 420;
    if (column === 'drSupport') return 126;
    if (column === 'protection') return 116;
    if (column === 'drStatus') return 144;
    if (column === 'score') return 108;
    if (column === 'scope') return 96;
    if (column === 'policy') return 104;
    if (column === 'repository') return 130;
    if (column === 'targetCluster') return 140;
    if (column === 'task') return 160;
    if (column === 'recoveryTask') return 150;
    if (column === 'tags') return 96;
    if (column === 'createdAt') return 150;
    return 92;
  };
  const resourceCategoryTitle = (app: AppItem, category: ResourceCategory): string => {
    const items = (category.items || []).filter(item => item.count > 0);
    if (category.key === 'storage') {
      const capacity = app.pvCapacityBytes || app.resourceSummary?.pvCapacityBytes || 0;
      const capacityLabel = capacity > 0 ? formatBytes(capacity) : '0 B';
      const pvcItem = items.find(item => item.kind === 'PersistentVolumeClaim');
      const pvcLines = (pvcItem?.resources || []).slice(0, 8).map(resource => {
        const capacityValue = resource.fields?.CAPACITY || resource.fields?.Capacity || '';
        const statusValue = resource.fields?.STATUS || resource.fields?.Status || '';
        const storageClass = resource.fields?.STORAGECLASS || resource.fields?.StorageClass || '';
        return [resource.name, statusValue, storageClass, capacityValue].filter(Boolean).join(' · ');
      });
      return [`Storage`, `${category.total} PVC${category.total === 1 ? '' : 's'} · ${capacityLabel} total`, ...pvcLines].join('\n');
    }
    return [category.label, ...items.map(item => `${item.kind}: ${item.count}`)].join('\n');
  };
  const resourceSummaryText = (app: AppItem) => {
    const categories = normalizeResourceCategories(app).filter(category => category.total > 0);
    if (categories.length === 0) return 'No resources';
    return categories.map(category => {
      const capacity = category.key === 'storage' ? (app.pvCapacityBytes || app.resourceSummary?.pvCapacityBytes || 0) : 0;
      return `${category.label} ${category.total}${capacity > 0 ? ` · ${formatBytes(capacity)}` : ''}`;
    }).join(' · ');
  };
  const renderResourceSummaryUnit = (app: AppItem) => {
    const namespace = app.namespace || app.name;
    const text = resourceSummaryText(app);
    return <div className="hbdr-resource-summary-unit" title={`${namespace}: ${text}`}><button type="button" className="hbdr-resource-summary-namespace" title={`View resource details for ${namespace}`} aria-label={`View resource details for ${namespace}`} onClick={event => { event.stopPropagation(); setResourceRefreshStatus(null); setResourceDetail({ app }); }}>{namespace}</button><span>{text}</span></div>;
  };
  const renderResourceSummaryCell = (app: AppItem) => {
    const members = app.memberApps?.length ? app.memberApps : [app];
    const isMerged = members.length > 1;
    const summaryKey = `summary:${app.name}`;
    const isExpanded = expandedResourceSummaries.includes(summaryKey);
    return <div className={`hbdr-merged-resource-list hbdr-resource-summary-list${isExpanded ? ' is-expanded' : ''}`}>
      <div className="hbdr-resource-summary-primary">
        {renderResourceSummaryUnit(members[0])}
        {isMerged && <button type="button" className="hbdr-resource-summary-toggle" aria-label={isExpanded ? 'Collapse resource summary' : 'Expand resource summary'} aria-expanded={isExpanded} onClick={event => { event.stopPropagation(); setExpandedResourceSummaries(previous => previous.includes(summaryKey) ? previous.filter(key => key !== summaryKey) : [...previous, summaryKey]); }}><ChevronRight size={13} /></button>}
      </div>
      {isMerged && <small className="hbdr-resource-summary-count">{members.length} namespaces</small>}
      {isExpanded && isMerged && <div className="hbdr-merged-resource-list hbdr-resource-summary-members">{members.map(member => <div key={member.name}>{renderResourceSummaryUnit(member)}</div>)}</div>}
    </div>;
  };
  const resourceDetailGroups = resourceDetail
    ? normalizeResourceCategories(resourceDetail.app)
      .map(category => ({
        category,
        items: (category.items || []).filter(item => item.count > 0),
      }))
      .filter(group => group.items.length > 0)
    : [];
  const renderAppTags = (app: AppItem) => {
    const appTags = app.tags || [];
    if (appTags.length === 0) return <span className="hbdr-app-tag-empty" aria-label="No tags" />;
    return (
      <span className="hbdr-app-tag-list">
        {appTags.map(tagId => {
          const tag = tags.find(item => item.id === tagId);
          return <em key={tagId}>{tag?.name || tagId}</em>;
        })}
      </span>
    );
  };
  const selectedNames = stage === 'select' ? selectedSelectApps : stage === 'config' ? selectedConfigApps : selectedRunApps;
  const setSelectedNames = stage === 'select' ? setSelectedSelectApps : stage === 'config' ? setSelectedConfigApps : setSelectedRunApps;
  const selectableCurrentRows = stage === 'select' ? currentRows.filter(app => !isAgentNamespace(app)) : currentRows;
  const selectedApps = selectedNames
    .map(name => currentRows.find(app => app.name === name) || apps.find(app => app.name === name))
    .filter((app): app is AppItem => Boolean(app));
  const selectedUnsupportedDRApp = stage === 'select' ? selectedApps.find(isDRUnsupported) || null : null;
  const selectedHasUnsupportedDR = Boolean(selectedUnsupportedDRApp);
  const unsupportedDRSelectionMessage = selectedUnsupportedDRApp
    ? `[100201] Unsupported DR Storage. ${selectedUnsupportedDRApp.namespace || selectedUnsupportedDRApp.name} contains storage that is not eligible for DR.`
    : '';
  const waitingForApplicationSelection = canManageSync && selectedNames.length === 0;
  const primaryDisabled = !canManageSync || selectedNames.length === 0 || selectedHasUnsupportedDR;
  const selectedAttachedTagIds = Array.from(new Set(selectedApps.flatMap(app => app.tags || [])));
  const attachTagToSelected = (tagId: string) => {
    updateAppTags(currentClusterId, selectedNames, currentTags => Array.from(new Set([...currentTags, tagId])));
    setTagAction(null);
    setAppBulkMenuOpen(false);
    toast(`Tag attached to ${selectedNames.length} application${selectedNames.length === 1 ? '' : 's'}`);
  };
  const detachTagFromSelected = (tagId: string) => {
    updateAppTags(currentClusterId, selectedNames, currentTags => currentTags.filter(item => item !== tagId));
    setTagAction(null);
    setAppBulkMenuOpen(false);
    toast(`Tag detached from ${selectedNames.length} application${selectedNames.length === 1 ? '' : 's'}`);
  };
  const refreshNamespaceResources = async (app: AppItem) => {
    const clusterId = app.clusterId || currentClusterId;
    const namespace = app.namespace || app.name;
    if (!clusterId) {
      toast('Select a source cluster first');
      return;
    }
    const refreshKey = `${clusterId}:${namespace}`;
    setResourceRefreshKey(refreshKey);
    setResourceRefreshStatus({ key: refreshKey, status: 'pending', message: 'Requesting latest resources...' });
    try {
      const submitted = await requestClusterInventory(clusterId, {
        scope: 'capabilities',
        namespace,
        includeDetails: true,
        reason: 'resource_modal_refresh',
        includeRecentVeleroObjects: false,
      });
      setResourceRefreshStatus({ key: refreshKey, status: 'pending', message: 'Waiting for agent response...' });
      for (let attempt = 0; attempt < 12; attempt += 1) {
        await new Promise(resolve => window.setTimeout(resolve, 1000));
        const status = await getInventoryRequestStatus(clusterId, submitted.requestId);
        if (status.status === 'succeeded') {
          setResourceRefreshStatus({ key: refreshKey, status: 'succeeded', message: 'Resource inventory updated.' });
          await refreshPlatformData();
          toast('Resource inventory updated');
          return;
        }
        if (status.status === 'failed' || status.status === 'timeout') {
          const message = status.message || status.errorCode || 'Resource refresh failed';
          setResourceRefreshStatus({ key: refreshKey, status: status.status, message });
          toast(message);
          return;
        }
      }
      setResourceRefreshStatus({ key: refreshKey, status: 'timeout', message: 'Agent response timed out.' });
      toast('Agent response timed out');
    } catch (error) {
      setResourceRefreshStatus({ key: refreshKey, status: 'failed', message: error instanceof Error ? error.message : 'unknown error' });
      toast('Failed to request resource refresh: ' + (error instanceof Error ? error.message : 'unknown error'));
    } finally {
      window.setTimeout(() => {
        setResourceRefreshKey(current => current === refreshKey ? '' : current);
      }, 1200);
    }
  };
  const refreshCurrentClusterInventory = async () => {
    if (!currentClusterId) {
      toast('Select a source cluster first');
      return;
    }
    try {
      const submitted = await requestClusterInventory(currentClusterId, {
        scope: 'summary',
        includeDetails: true,
        reason: 'application_dr_manual_refresh',
        includeRecentVeleroObjects: false,
      });
      for (let attempt = 0; attempt < 35; attempt += 1) {
        await new Promise(resolve => window.setTimeout(resolve, 1000));
        const status = await getInventoryRequestStatus(currentClusterId, submitted.requestId);
        if (status.status === 'succeeded') {
          await refreshPlatformData();
          toast('Namespace inventory updated');
          return;
        }
        if (status.status === 'failed' || status.status === 'timeout') {
          toast(status.message || status.errorCode || 'Inventory refresh failed');
          return;
        }
      }
      toast('Inventory refresh timed out');
    } catch (error) {
      toast('Failed to request inventory refresh: ' + (error instanceof Error ? error.message : 'unknown error'));
    }
  };
  const requestResourceCatalog = async (app: AppItem, fresh = false) => {
    const clusterId = app.clusterId || currentClusterId;
    const namespace = app.namespace || app.name;
    if (!clusterId) throw new Error(`Missing cluster for ${namespace}`);
    const key = `${clusterId}:${namespace}`;
    const pending = resourceCatalogRequestsRef.current.get(key);
    if (pending && !fresh) return { ...pending, key };
    const submitted = await requestClusterInventory(clusterId, {
      scope: 'capabilities',
      namespace,
      includeDetails: true,
      reason: 'dr_configuration_resource_catalog',
      includeRecentVeleroObjects: false,
    });
    const request = { clusterId, requestId: submitted.requestId };
    if (!fresh) resourceCatalogRequestsRef.current.set(key, request);
    return { ...request, key };
  };
  const refreshResourceCatalog = async (app: AppItem, fresh = false) => {
    const submitted = await requestResourceCatalog(app, fresh);
    for (let attempt = 0; attempt < 35; attempt += 1) {
      await new Promise(resolve => window.setTimeout(resolve, 1000));
      const status = await getInventoryRequestStatus(submitted.clusterId, submitted.requestId);
      if (status.requestId !== submitted.requestId || status.clusterId !== submitted.clusterId) throw new Error('Inventory response does not match the detection request. Retry detection.');
      if (status.status === 'succeeded') {
        if (!fresh) {
          resourceCatalogRequestsRef.current.delete(submitted.key);
          await refreshPlatformData();
        }
        return status;
      }
      if (status.status === 'failed' || status.status === 'timeout') {
        if (!fresh) resourceCatalogRequestsRef.current.delete(submitted.key);
        throw new Error(status.message || status.errorCode || 'Resource discovery failed');
      }
    }
    if (!fresh) resourceCatalogRequestsRef.current.delete(submitted.key);
    throw new Error('Resource discovery timed out');
  };
  const loadWizardCustomResources = async () => {
    const selection = protectWizardMode === 'modify'
      ? selectedRunApps
      : (configAppNames.length ? configAppNames : selectedConfigApps);
    const targetRows = selection
      .map(name => apps.find(item => item.name === name))
      .filter((app): app is AppItem => Boolean(app));
    const namespaces = new Set(targetRows.map(app => app.namespace || app.name));
    if (namespaces.size !== 1 || !targetRows[0]) return false;
    setResourceCatalogLoading(true);
    try {
      await refreshResourceCatalog(targetRows[0]);
      setResourceCatalogLoaded(true);
      return true;
    } catch (error) {
      toast('Failed to load namespace resource types: ' + (error instanceof Error ? error.message : 'unknown error'));
      return false;
    } finally {
      setResourceCatalogLoading(false);
    }
  };
  const warmWizardResourceCatalog = (app: AppItem | undefined, fresh = false) => {
    if (!app) return;
    void refreshResourceCatalog(app, fresh)
      .then(async () => {
        if (fresh) await refreshPlatformData();
        setResourceCatalogLoaded(true);
      })
      .catch(() => undefined);
  };
  const allVisibleSelected = selectableCurrentRows.length > 0 && selectableCurrentRows.every(app => selectedNames.includes(app.name));
  const toggleVisibleRows = () => {
    setSelectedNames(allVisibleSelected ? [] : selectableCurrentRows.map(app => app.name));
  };
  const toggleSelectedName = (name: string) => {
    setSelectedNames(prev => prev.includes(name) ? prev.filter(item => item !== name) : [...prev, name]);
  };
  const appSelectColumn: HyperTableColumn<AppItem> = {
    id: 'select',
    header: () => (
      <input
        type="checkbox"
        checked={allVisibleSelected}
        disabled={selectableCurrentRows.length === 0}
        onClick={event => event.stopPropagation()}
        onChange={toggleVisibleRows}
      />
    ),
    cell: info => {
      return (
        <input
          type="checkbox"
          checked={selectedNames.includes(info.row.original.name)}
          disabled={stage === 'select' && isAgentNamespace(info.row.original)}
          onClick={event => event.stopPropagation()}
          onChange={() => toggleSelectedName(info.row.original.name)}
          aria-label={stage === 'select' && isAgentNamespace(info.row.original) ? 'Platform-managed namespace cannot be selected' : undefined}
        />
      );
    },
    size: 42,
    minSize: 42,
    maxSize: 54,
    enableSorting: false,
    enableResizing: false,
    meta: { align: 'center' },
  };
  const appNameColumn: HyperTableColumn<AppItem> = {
    id: 'name',
    header: stage === 'run' ? 'Protection plan' : 'Namespace',
    accessorFn: app => unitNamespaces(app).join(' '),
    // Keep the namespace column readable across the three workflow stages.
    // The first two stages have spare horizontal space; the run stage gets a
    // moderate increase without crowding progress/status columns.
    size: stage === 'run' ? 280 : 320,
    minSize: 180,
    maxSize: 560,
    cell: info => {
      const app = info.row.original;
      const namespaces = unitNamespaces(app);
      const isExpanded = expandedPlanNamespaces.includes(app.name);
      const isPlan = stage === 'run';
      const planLabel = `plan: ${namespaces[0] || app.name}`;
      return (
        <div className="hbdr-dr-name-cell-wrap">
          <button
            type="button"
            className="hbdr-dr-name-cell hbdr-dr-namespace-link"
            aria-label={`View details for ${namespaces.join(', ')}`}
            onClick={event => {
              event.stopPropagation();
              openNamespaceDetail(app);
            }}
          >
            <div className="hbdr-dr-namespace-icon">{isPlan ? <ShieldCheck size={18} /> : <Layers size={18} />}</div>
            <div className="hbdr-dr-plan-title">
              <p className="hbdr-dr-app-name">{isPlan ? planLabel : (namespaces[0] || app.name)}</p>
              {isPlan && namespaces.length > 1 && <small>{namespaces.length} namespaces</small>}
              {!isPlan && app.memberApps?.length ? <div className="hbdr-merged-namespace-list">{namespaces.map(namespace => <p key={namespace} className="hbdr-dr-app-name">{namespace}</p>)}</div> : null}
            </div>
          </button>
          {isPlan && namespaces.length > 1 && <button type="button" className="hbdr-dr-plan-expand" aria-label={isExpanded ? 'Collapse namespaces' : 'Expand namespaces'} aria-expanded={isExpanded} onClick={event => { event.stopPropagation(); setExpandedPlanNamespaces(previous => previous.includes(app.name) ? previous.filter(value => value !== app.name) : [...previous, app.name]); }}>{isExpanded ? <ChevronDown size={15} /> : <ChevronRight size={15} />}</button>}
          {isPlan && isExpanded && <div className="hbdr-dr-plan-members">{namespaces.map(namespace => <span key={namespace}>{namespace}</span>)}</div>}
        </div>
      );
    },
    meta: { title: app => unitNamespaces(app).join(', ') },
  };
  const resourceColumnsFor = (visible: string[]): HyperTableColumn<AppItem>[] => resourceColumns.filter(column => visible.includes(column.value)).map(column => {
    const inventory = (app: AppItem) => {
      const kinds = new Set({
        workloads: ['Deployment', 'StatefulSet', 'DaemonSet', 'ReplicationController'],
        network: ['Service', 'Ingress', 'NetworkPolicy'],
        storage: ['PersistentVolumeClaim', 'PersistentVolume', 'VolumeSnapshot'],
        config: ['ConfigMap', 'Secret', 'HorizontalPodAutoscaler'],
        security: ['ServiceAccount', 'Role', 'RoleBinding', 'ResourceQuota', 'LimitRange'],
      }[column.value] || []);
      const counts = new Map<string, number>();
      const resources: Array<{ kind: string; name: string; namespace: string; networkDetails?: string }> = [];
      let capacity = 0;
      for (const member of unitMembers(app)) {
        capacity += member.pvCapacityBytes ?? member.resourceSummary?.pvCapacityBytes ?? 0;
        for (const category of normalizeResourceCategories(member)) {
          for (const item of category.items || []) {
            if ((column.value === 'security' ? category.key === 'access' || category.key === 'policy' : true) && kinds.has(item.kind)) {
              counts.set(item.kind, (counts.get(item.kind) || 0) + item.count);
              for (const resource of item.resources || []) {
                const fields = resource.fields || {};
                const ports = item.kind === 'Service' ? fields['PORT(S)'] : item.kind === 'Ingress' ? fields.PORTS : undefined;
                const portLabel = ports && ports !== '<none>' ? ports.replace(/(\d+):(\d+)\/(TCP|UDP|SCTP)/g, '$1/$3 · NodePort $2').replace(/,/g, ', ') : '';
                const networkDetails = [portLabel, item.kind === 'Ingress' && fields.HOSTS !== '<none>' ? fields.HOSTS : ''].filter(Boolean).join(' · ');
                resources.push({ kind: item.kind, name: resource.name, namespace: member.namespace || member.name, networkDetails });
              }
            }
          }
        }
      }
      return { total: [...counts.values()].reduce((sum, count) => sum + count, 0), counts, capacity, resources };
    };
    return {
      id: column.value,
      header: column.label,
      accessorFn: app => inventory(app).total,
      size: ({ workloads: 280, network: 340, storage: 286, config: 260, security: 232 } as Record<string, number>)[column.value] || 180,
      minSize: ({ workloads: 248, network: 300, storage: 256, config: 232, security: 208 } as Record<string, number>)[column.value] || 156,
      maxSize: column.value === 'network' ? 640 : 320,
      cell: info => {
        const summary = inventory(info.row.original);
        const count = summary.total;
        const firstResource = summary.resources[0];
        const label = firstResource ? `${firstResource.kind} · ${firstResource.name}${firstResource.networkDetails ? ` · ${firstResource.networkDetails}` : ''}` : count > 0 ? 'Resource names unavailable' : '—';
        const canExpand = summary.resources.length > 1;
        const title = summary.resources.length > 0
          ? summary.resources.map(resource => `${resource.namespace}: ${resource.kind} · ${resource.name}${resource.networkDetails ? ` · ${resource.networkDetails}` : ''}`).join('\n')
          : count > 0 ? 'Resource names unavailable' : `No ${column.label.toLowerCase()}`;
        const cellKey = `${info.row.original.name}:${column.value}`;
        const isExpanded = expandedResourceCells.includes(cellKey);
        const resourceNames = summary.resources;
        return <div className={`hbdr-dr-resource-metric-wrap${isExpanded ? ' is-expanded' : ''}`}>
          <button
            type="button"
            className={`hbdr-dr-resource-metric hbdr-dr-resource-metric-${column.value}${count === 0 ? ' is-empty' : ''}`}
            title={title}
            aria-label={`${column.label}: ${label}`}
            aria-expanded={isExpanded}
            onClick={event => {
              event.stopPropagation();
              if (!canExpand) return;
              setExpandedResourceCells(previous => previous.includes(cellKey) ? previous.filter(key => key !== cellKey) : [...previous, cellKey]);
            }}
          >
            <span className="hbdr-dr-resource-preview">
              <span className="hbdr-dr-resource-metric-text">{label}</span>
              {count > 1 && <small>{count} {column.label.toLowerCase()}{column.value === 'storage' ? ` · ${formatBytes(summary.capacity)}` : ''}</small>}
            </span>
            {canExpand && <ChevronRight size={12} className="hbdr-dr-resource-metric-chevron" aria-hidden="true" />}
          </button>
          {isExpanded && canExpand && <div className="hbdr-dr-plan-members hbdr-dr-resource-members">
            {resourceNames.length > 0 ? resourceNames.map(resource => <span key={`${resource.namespace}:${resource.kind}:${resource.name}`} title={`${resource.namespace}: ${resource.kind} · ${resource.name}${resource.networkDetails ? ` · ${resource.networkDetails}` : ''}`}>{resource.kind} · {resource.name}{resource.networkDetails && <em className="hbdr-dr-network-ports"> · {resource.networkDetails}</em>}</span>) : <span>Resource names unavailable</span>}
          </div>}
        </div>;
      },
    };
  });
  const appConfigTableColumns = useMemo<HyperTableColumn<AppItem>[]>(() => {
    const columns: HyperTableColumn<AppItem>[] = [appSelectColumn, appNameColumn];
    if (visibleConfigColumns.includes('status')) {
      columns.push({
        id: 'status',
        header: 'Status',
        accessorFn: app => appSortValue(app, 'status'),
        size: 120,
        minSize: 92,
        maxSize: 220,
        cell: info => {
          const app = info.row.original;
          return <span className={`hbdr-dr-status hbdr-dr-status-${(app.status || 'unknown').toLowerCase()}`}>{app.status || 'Unknown'}</span>;
        },
        meta: { title: app => app.status || 'Unknown' },
      });
    }
    if (visibleConfigColumns.includes('drSupport')) {
      columns.push({
        id: 'drSupport',
        header: 'DR Support',
        accessorFn: app => appSortValue(app, 'drSupport'),
        size: 150,
        minSize: appColumnMinWidth('drSupport'),
        maxSize: 240,
        cell: info => {
          const app = info.row.original;
          return renderDRSupportBadge(app);
        },
        meta: { className: 'hbdr-dr-support-cell' },
      });
    }
    if (stage === 'config') {
      columns.push({
        id: 'csiSnapshotSupport',
        header: 'CSI Status',
        accessorFn: app => snapshotStorageSupport(configInventory || [], configStorage.tasks, unitNamespaces(app)),
        size: 148,
        minSize: 112,
        cell: ({ getValue }) => {
          const status = getValue<ReturnType<typeof snapshotStorageSupport>>();
          const meta = {
            Supported: { label: 'Configured', tone: 'supported', icon: CheckCircle2 },
            'Not checked': { label: 'Not configured', tone: 'unknown', icon: Clock },
            Unsupported: { label: 'Unsupported', tone: 'unsupported', icon: AlertTriangle },
          }[status];
          return (
            <span className={`hbdr-dr-support-badge hbdr-dr-support-${meta.tone}`}>
              <meta.icon size={13} aria-hidden="true" />
              <span>{meta.label}</span>
            </span>
          );
        },
      });
    }
    columns.push(...resourceColumnsFor(visibleConfigColumns));
    if (visibleConfigColumns.includes('resource')) {
      columns.push({
        id: 'resource',
        header: 'Namespace / Resource Summary',
        accessorFn: app => appSortValue(app, 'resource'),
        size: 520,
        minSize: 460,
        maxSize: 820,
        cell: info => renderResourceSummaryCell(info.row.original),
        meta: { title: app => `${resourceSummaryTotalForUnit(app)} namespaced resources` },
      });
    }
    if (visibleConfigColumns.includes('tags')) {
      columns.push({
        id: 'tags',
        header: 'Tags',
        accessorFn: app => appSortValue(app, 'tags'),
        size: 112,
        minSize: 96,
        maxSize: 260,
        cell: info => renderAppTags(info.row.original),
        meta: { title: app => appSortValue(app, 'tags').toString() },
      });
    }
    return columns;
  }, [allVisibleSelected, selectableCurrentRows, selectedNames, visibleConfigColumns, tags, syncTasks, liveRecoveryTasks, stage, expandedResourceCells, expandedResourceSummaries, configInventory, configStorage.tasks]);
  const appRunTableColumns = useMemo<HyperTableColumn<AppItem>[]>(() => {
    const columns: HyperTableColumn<AppItem>[] = [appSelectColumn, appNameColumn];
    if (visibleRunColumns.includes('drStatus')) {
      columns.push({
        id: 'drStatus',
        header: 'DR Config',
        accessorFn: app => appSortValue(app, 'drStatus'),
        size: 220,
        minSize: 190,
        maxSize: 300,
        cell: info => {
          const app = info.row.original;
          const plan = protectionPlanForApp(app);
          const meta = drStatusForPlan(plan?.status);
		  const retryable = canRetryDrActivation(plan?.status);
          const normalizedPlanStatus = (plan?.status || '').toLowerCase();
		  const canReconfigureStorage = ['configuration_failed', 'storage_failed', 'ready_with_warning', 'active_with_warning'].includes(normalizedPlanStatus);
          const reconfigureTitle = normalizedPlanStatus === 'active_with_warning'
            ? 'Retry target BackupStorageLocation configuration'
            : 'Reconfigure BackupStorageLocation';
          const storageFailure = canReconfigureStorage ? storageFailureForApp(app) : null;
		  const cleanupFailure = normalizedPlanStatus === 'cleanup_failed' ? cleanupFailureForApp(app) : null;
          return (
			<span className={`hbdr-dr-status-cell ${storageFailure || cleanupFailure ? 'is-storage-failure' : ''}`}>
			  {cleanupFailure ? (
				<span className="hbdr-dr-storage-failure">
				  <TaskErrorStatus
					code={cleanupFailure.task.errorCode}
					title={taskFailureSummary(cleanupFailure.task).title}
					onClick={() => setSyncTaskDetail({ app, task: cleanupFailure.task, failure: taskFailureSummary(cleanupFailure.task) })}
				  />
				</span>
			  ) : storageFailure ? (
                <span className="hbdr-dr-storage-failure">
                  <TaskErrorStatus
                    code={storageFailure.task.errorCode}
                    title={storageFailure.presentation.message}
                    onClick={() => setSyncTaskDetail({
                      app,
                      task: storageFailure.task,
                      failure: { ...taskFailureSummary(storageFailure.task), title: storageFailure.presentation.message },
                    })}
                  />
                </span>
			  ) : <span className="hbdr-dr-status-line">
				<button type="button" className={`hbdr-dr-status hbdr-dr-status-${meta.tone}`} title={`${meta.title}. Click to view execution log.`} onClick={event => { event.stopPropagation(); openPlanExecutionLog(app); }}>
                  {meta.tone === 'ok' && <CheckCircle2 size={14} />}
                  {meta.tone === 'progress' && <RefreshCw size={14} />}
                  {meta.tone === 'warn' && <AlertTriangle size={14} />}
                  {meta.label}
				</button>
              </span>}
              {retryable && !storageFailure && !cleanupFailure && (
                <span className="hbdr-dr-status-actions">
                  <button
                    type="button"
                    className="hbdr-dr-status-retry"
                    title="Retry activation"
                    onClick={event => {
                      event.stopPropagation();
                      void retryDrActivation(app);
                    }}
                  >
                    <RefreshCw size={12} />
                    Retry
                  </button>
                </span>
              )}
              {canReconfigureStorage && !storageFailure && !cleanupFailure && !retryable && (
                <span className="hbdr-dr-status-actions">
                  <button
                    type="button"
                    className="hbdr-dr-status-retry"
                    aria-label={reconfigureTitle}
                    title={storageFailure ? `${reconfigureTitle}. ${storageFailure.presentation.solution}` : reconfigureTitle}
                    onClick={event => {
                      event.stopPropagation();
                      void reconfigureDrStorage(app);
                    }}
                  >
                    <RefreshCw size={12} />
                    Retry
                  </button>
                </span>
              )}
            </span>
          );
        },
        meta: { title: app => {
          const plan = protectionPlanForApp(app);
          const normalizedPlanStatus = (plan?.status || '').toLowerCase();
          const storageFailure = ['configuration_failed', 'storage_failed', 'ready_with_warning', 'active_with_warning'].includes(normalizedPlanStatus)
            ? storageFailureForApp(app)
            : null;
          const cleanupFailure = normalizedPlanStatus === 'cleanup_failed' ? cleanupFailureForApp(app) : null;
          if (storageFailure) {
            const failure = { ...taskFailureSummary(storageFailure.task), title: storageFailure.presentation.message };
            return `[${failure.code}] ${failure.title}`;
          }
          if (cleanupFailure) {
            const failure = taskFailureSummary(cleanupFailure.task);
            return `[${failure.code}] ${failure.title}`;
          }
          return drStatusMetaForApp(app).title;
        } },
      });
    }
    if (visibleRunColumns.includes('backupMethod')) {
      columns.push({
        id: 'backupMethod',
        header: 'Backup Method',
        accessorFn: backupMethodForApp,
        size: 160,
        minSize: 125,
        cell: info => <span>{backupMethodForApp(info.row.original)}</span>,
        meta: { kind: 'secondary', title: backupMethodForApp },
      });
    }
    if (visibleRunColumns.includes('score')) {
      columns.push({
        id: 'score',
        header: 'Compliance',
        accessorFn: app => appSortValue(app, 'score'),
        size: 136,
        minSize: 108,
        maxSize: 220,
        cell: info => {
          const profile = profileOf(info.row.original);
          return <span className={`hbdr-dr-score ${profile.score === 100 ? 'hbdr-dr-score-ok' : 'hbdr-dr-score-warn'}`}><strong>{profile.score}</strong><em>POINTS</em></span>;
        },
      });
    }
    if (visibleRunColumns.includes('scope')) {
      columns.push({
        id: 'scope',
        header: 'Scope',
        accessorFn: app => appSortValue(app, 'scope'),
        size: 116,
        minSize: 96,
        maxSize: 260,
        cell: info => {
          const profile = profileOf(info.row.original);
          return <span className="hbdr-dr-scope">{formatScopeLabel(profile.scope)}{profile.scopeTag && <em>{profile.scopeTag}</em>}</span>;
        },
        meta: { title: app => String(appSortValue(app, 'scope')) },
      });
    }
    if (visibleRunColumns.includes('policy')) {
      columns.push({
        id: 'policy',
        header: 'Policy',
        accessorFn: app => appSortValue(app, 'policy'),
        size: 122,
        minSize: 104,
        maxSize: 260,
        cell: info => <span className="hbdr-dr-policy"><Clock size={15} />{policyLabelForApp(info.row.original)}</span>,
        meta: { title: policyLabelForApp },
      });
    }
    if (visibleRunColumns.includes('repository')) {
      columns.push({
        id: 'repository',
        header: 'Repository',
        accessorFn: app => appSortValue(app, 'repository'),
        size: 190,
        minSize: 170,
        maxSize: 340,
        cell: info => {
          const usage = planStorageSizeForApp(info.row.original);
          return (
            <span className="hbdr-dr-storage-cell" title={usage.title}>
              <span className="hbdr-dr-storage">
                <Database size={15} />
                <span className="hbdr-dr-storage-text">
                  <strong>{info.row.original.storage || 'AWS-...'}</strong>
                </span>
              </span>
              {usage.label && <em className="hbdr-dr-storage-used">{usage.label}</em>}
            </span>
          );
        },
        meta: { title: app => planStorageSizeForApp(app).title || app.storage || 'AWS-...' },
      });
    }
    if (visibleRunColumns.includes('targetCluster')) {
      columns.push({
        id: 'targetCluster',
		header: 'DR Pair',
        accessorFn: app => appSortValue(app, 'targetCluster'),
        size: 260,
        minSize: 240,
        maxSize: 360,
        cell: info => {
          const target = info.row.original.targetCluster;
		  const source = clusters.find(cluster => cluster.id === info.row.original.clusterId)?.name || currentCluster?.name || 'Source';
		  return (
			<div className={`hbdr-dr-pair ${target ? '' : 'hbdr-dr-pair-empty'}`} title={`${source} → ${target || 'Not configured'}`}>
			  <span className="hbdr-dr-pair-route"><strong title={source}>{source}</strong><ChevronRight size={13} /><strong title={target || 'Not configured'}>{target || 'Not configured'}</strong></span>
			</div>
		  );
        },
		meta: { title: app => app.targetCluster ? `DR pair target: ${app.targetCluster}` : 'Target cluster is not configured' },
      });
    }
    if (visibleRunColumns.includes('task')) {
      columns.push({
        id: 'task',
        header: 'Sync Status',
        accessorFn: app => appSortValue(app, 'task'),
        size: 300,
        minSize: 280,
        maxSize: 520,
        cell: info => <div className="hbdr-task-status-cell">{renderSyncTaskStatus(info.row.original)}</div>,
      });
    }
    if (visibleRunColumns.includes('recoveryTask')) {
      columns.push({
        id: 'recoveryTask',
        header: 'Recovery Status',
        accessorFn: app => appSortValue(app, 'recoveryTask'),
        size: 340,
        minSize: 300,
        maxSize: 580,
        cell: info => <div className="hbdr-task-status-cell">{renderRecoveryTaskStatus(info.row.original)}</div>,
      });
    }
    columns.push(...resourceColumnsFor(visibleRunColumns));
    if (visibleRunColumns.includes('resource')) {
      columns.push({
        id: 'resource',
        header: 'Namespace / Resource Summary',
        accessorFn: app => appSortValue(app, 'resource'),
        size: 520,
        minSize: 460,
        maxSize: 820,
        cell: info => renderResourceSummaryCell(info.row.original),
        meta: { title: app => `${resourceSummaryTotalForUnit(app)} namespaced resources` },
      });
    }
    if (visibleRunColumns.includes('tags')) {
      columns.push({
        id: 'tags',
        header: 'Tags',
        accessorFn: app => appSortValue(app, 'tags'),
        size: 112,
        minSize: 96,
        maxSize: 260,
        cell: info => renderAppTags(info.row.original),
        meta: { title: app => appSortValue(app, 'tags').toString() },
      });
    }
    if (visibleRunColumns.includes('createdAt')) {
      columns.push({
        id: 'createdAt',
        header: 'Create Time',
        accessorFn: app => appSortValue(app, 'createdAt'),
        size: 170,
        minSize: appColumnMinWidth('createdAt'),
        maxSize: 260,
        cell: info => {
          const value = info.row.original.protectionPlanCreatedAt;
          return <span className="text-xs font-semibold text-slate-500">{value ? formatDateTime(value) : '-'}</span>;
        },
        meta: { title: app => app.protectionPlanCreatedAt ? formatDateTime(app.protectionPlanCreatedAt) : '-' },
      });
    }
    return columns;
  }, [allVisibleSelected, selectedNames, visibleRunColumns, tags, syncTasks, liveRecoveryTasks, liveRestorePoints, protectionPlans, platformTasks, refreshedDrTasks, drTaskEvents, expandedPlanNamespaces, expandedResourceCells, expandedResourceSummaries]);
  const singleSelectedApp = selectedNames.length === 1 ? currentRows.find(app => app.name === selectedNames[0]) || apps.find(app => app.name === selectedNames[0]) || null : null;
  const selectedRunRows = selectedRunApps
    .map(name => protectedRows.find(app => app.name === name) || apps.find(app => app.name === name))
    .filter((app): app is AppItem => Boolean(app));
  const selectedRunNotReadyRows = selectedRunRows.filter(app => !isProtectionPlanReady(protectionPlanForApp(app)?.status));
  const selectedRunHasCleanupRunning = selectedRunRows.some(app => isProtectionPlanCleaning(protectionPlanForApp(app)?.status));
  const selectedCleanupBlockingTasks = protectionCleanupBlockingTasks(
    selectedRunRows.map(app => app.protectionPlanId || '').filter(Boolean),
    [...platformTasks, ...Object.values(syncTasks), ...Object.values(recoveryTasks), ...Object.values(submittedSyncTasks), ...Object.values(refreshedDrTasks)],
  );
  const selectedRunHasActiveTasks = selectedCleanupBlockingTasks.length > 0;
  const cleanupBlockedReason = 'Protection plan has tasks in progress. Wait for them to finish before cleanup.';
  const selectedRunActiveSyncTasks = selectedRunRows
    .map(row => taskForUnit(syncTasks, row))
    .filter((task): task is ApiTask => Boolean(task?.id && isActiveTaskStatus(task.status)));
  const selectedAbortCandidates = forceAbortCandidates(
    selectedRunRows.map(app => app.protectionPlanId || '').filter(Boolean),
    [...platformTasks, ...Object.values(syncTasks), ...Object.values(recoveryTasks), ...Object.values(submittedSyncTasks), ...Object.values(refreshedDrTasks)],
  );
  const selectedRunHasRunningSync = selectedRunActiveSyncTasks.length > 0;
  const canStartSync = canManageSync && selectedRunApps.length > 0 && !syncSubmitting && !selectedRunHasRunningSync && !selectedRunHasCleanupRunning && selectedRunNotReadyRows.length === 0;
  const canForceAbort = selectedRunRows.length > 0 && !abortSubmitting;
  const abortTaskSnapshots = [...platformTasks, ...Object.values(syncTasks), ...Object.values(recoveryTasks), ...Object.values(refreshedDrTasks)];
  const abortStarted = Object.keys(abortResults).length > 0;
  const cleanupStarted = Object.keys(drillCleanupResults).length > 0;
  const displayedAbortTasks = abortStarted ? abortDialogTasks : abortDialogTasks.map(task => abortTaskSnapshots.filter(snapshot => snapshot.id === task.id).reduce(preferTaskSnapshot, task));
  const selectedAbortTasks = displayedAbortTasks.filter(task => abortSelectedIds.includes(task.id) && !forceAbortBlockedReason(task) && (!abortResults[task.id] || abortResults[task.id].failed));
  const describeAbortTask = (task: ApiTask) => {
    const plan = protectionPlans.find(item => item.id === task.protectionPlanId);
    const app = apps.find(item => item.protectionPlanId === task.protectionPlanId);
    return [app?.namespace || app?.name || task.payload?.sourceNamespace || plan?.id || task.id,
      task.payload?.targetNamespace].filter(Boolean).filter((item, index, items) => items.indexOf(item) === index).join(' · ');
  };
  const restorePointsForApp = (app: AppItem) => {
    if (!app.protectionPlanId) return [];
    const realPoints = liveRestorePoints
      .filter(point => {
        if (point.status !== 'available') return false;
        if (point.sourceClusterId !== currentClusterId) return false;
        return point.protectionPlanId === app.protectionPlanId;
      })
      .sort((a, b) => (b.time || '').localeCompare(a.time || ''))
      .map(point => ({
        id: point.id,
        taskCreatedAt: point.taskCreatedAt,
        createdAt: point.createdAt,
        backupTaskId: point.backupTaskId,
        veleroBackupName: point.veleroBackupName,
        title: point.title || point.veleroBackupName || 'Restore point',
        rawTime: point.time,
        time: restorePointDisplayLabel(point),
        type: point.pointType === 'local' ? 'Local Snapshot' : 'Remote Snapshot',
        status: 'Available',
      }));
    if (realPoints.length > 0) return realPoints;
    return [];
  };
  const selectedRunActiveRecoveryTask = selectedRunRows.length === 1 ? recoveryTaskForUnit(selectedRunRows[0]) : undefined;
  const hasSelectedRunActiveRecoveryTask = isActiveTaskStatus(selectedRunActiveRecoveryTask?.status);
  const canCleanupDrill = selectedRunRows.length > 0 && !drillCleanupSubmitting;
  const cleanupCandidates = cleanupStarted ? frozenCleanupCandidates.current : drillCleanupCandidates(selectedRunRows.map(app => app.protectionPlanId || '').filter(Boolean), drillCleanupTasks.map(task => abortTaskSnapshots.filter(snapshot => snapshot.id === task.id).reduce(preferTaskSnapshot, task)));
  const selectedCleanupCandidates = cleanupCandidates.filter(item => drillCleanupSelected.includes(item.task.id) && !item.blockedReason && (!drillCleanupResults[item.task.id] || drillCleanupResults[item.task.id].failed));
  const canRestoreAction = selectedRunRows.length === 1 && isProtectionPlanReady(protectionPlanForApp(selectedRunRows[0])?.status) && restorePointsForApp(selectedRunRows[0]).length > 0 && !hasSelectedRunActiveRecoveryTask;
  const buildRecoveryDraft = (mode: 'drill' | 'takeover', app: AppItem, pointId: string): RecoveryWizardConfig => {
    const selectedPoint = restorePointsForApp(app).find(point => point.id === pointId);
    const sourceType = selectedPoint?.type.toLowerCase().includes('local') ? 'snapshot' : 'export';
    const currentClusterName = currentCluster?.name || clusters[0]?.name || '';
    const targetCluster = app.targetCluster || '';
    const targetMode = targetCluster && targetCluster === currentClusterName
      ? mode === 'drill' ? 'sandbox' : 'inPlace'
      : 'crossCluster';
    const primaryNamespace = unitNamespaces(app)[0] || app.name;
    return {
      pointId,
      sourceType,
      targetMode,
      targetCluster,
      namespaceMode: mode === 'takeover' ? 'original' : 'generated',
      targetNamespace: mode === 'takeover' ? primaryNamespace : `${primaryNamespace}-drill`,
      restoreMode: 'full',
      artifactMode: 'all',
      conflictPolicy: mode === 'takeover' ? 'replace' : 'skip',
      originalNamespaceConfirmed: false,
      includeClusterScoped: false,
      useTransforms: targetMode !== 'inPlace',
      transformPreset: targetMode === 'crossCluster' ? 'migration' : targetMode === 'sandbox' ? 'drill' : 'none',
      storageProfileMode: 'original',
      alternateProfileId: '',
      preflightChecks: true,
      autoStartValidation: mode === 'drill',
      notes: mode === 'drill'
        ? 'Validate service startup, storage attachment, and application smoke test after recovery.'
        : 'Confirm routing cutover, service dependencies, and production freeze before takeover.',
      forceProceed: false,
      includedResources: [],
      excludedResources: [],
      resourceSelection: { mode: 'all', namespaceScoped: [], clusterScoped: [] },
      storageClassMappings: {},
      imageMappings: {},
      serviceNodePortMappings: {},
      waitForWorkloads: true,
      runValidation: mode === 'drill',
      forceStart: false,
      contentCatalogLoaded: false,
      persistentDataExpected: false,
      restoreNamespaces: unitNamespaces(app),
      restorePackageNamespaces: unitNamespaces(app),
    };
  };
  const openRestoreAction = (mode: 'drill' | 'takeover') => {
    if (selectedRunRows.length !== 1) {
      toast('Select one namespace first');
      return;
    }
    const activeTask = recoveryTaskForUnit(selectedRunRows[0]);
    if (isActiveTaskStatus(activeTask?.status)) {
      const label = activeTask?.type === 'drill' ? 'drill' : activeTask?.type === 'takeover' ? 'takeover' : 'recovery';
      toast(`A ${label} task is already running for this namespace`);
      return;
    }
    const points = restorePointsForApp(selectedRunRows[0]);
    if (points.length === 0) {
      toast('No recovery point is available for this namespace');
      return;
    }
    setRestoreAction({ mode, app: selectedRunRows[0], config: buildRecoveryDraft(mode, selectedRunRows[0], points[0].id) });
  };
	const openRestorePointAction = (mode: 'drill' | 'takeover', app: AppItem, pointId: string) => {
		const activeTask = recoveryTaskForUnit(app);
		if (isActiveTaskStatus(activeTask?.status)) {
			toast('A recovery task is already running for this namespace');
			return;
		}
		setRestoreAction({ mode, app, config: buildRecoveryDraft(mode, app, pointId) });
		setSelectedDetailApp(null);
	};
  const confirmRestoreAction = async (submittedConfig: RecoveryWizardConfig) => {
    if (!restoreAction) return;
    await submitRestoreAction({ ...restoreAction, config: submittedConfig });
  };
  const submitRestoreAction = async (restoreAction: { mode: 'drill' | 'takeover'; app: AppItem; config: RecoveryWizardConfig }) => {
    const point = restorePointsForApp(restoreAction.app).find(item => item.id === restoreAction.config.pointId);
    const livePoint = liveRestorePoints.find(item => item.id === restoreAction.config.pointId);
    if (!livePoint) {
      throw new Error('The selected restore point is no longer available. Refresh the restore point list and choose another point.');
    }
    const sourceNamespaces = restoreAction.config.restoreNamespaces?.length ? restoreAction.config.restoreNamespaces : unitNamespaces(restoreAction.app);
    const mappings = recoveryNamespaceMappings(sourceNamespaces, restoreAction.config, restoreAction.mode === 'drill' ? 'drill' : 'restore');
    const targetNamespaces = restoreAction.config.namespaceMode === 'original' ? {} : Object.fromEntries(mappings.map(mapping => [mapping.source, mapping.target]));
    const targetNamespace = mappings[0]?.target || restoreAction.config.targetNamespace;
    const targetCluster = clusters.find(cluster => cluster.name === restoreAction.config.targetCluster);
    if (!targetCluster) {
      throw new Error('Select a target cluster before starting recovery.');
    }
    const sourceCluster = clusters.find(cluster => cluster.id === (livePoint.sourceClusterId || restoreAction.app.clusterId)) || currentCluster;
    if (!clustersAreDRCompatible(sourceCluster?.clusterType, targetCluster.clusterType)) {
      throw new Error(clusterCompatibilityMessage(sourceCluster?.clusterType));
    }
    const action = restoreAction;
    const submissionClusterId = currentClusterId;
    const previousRecoveryTaskId = protectionPlanForApp(action.app)?.latestRecoveryTaskId;
    const submittedMessage = `${action.mode === 'drill' ? 'Drill' : 'Takeover'} job submitted: ${action.config.targetCluster} / ${targetNamespace} / ${point?.time || 'selected recovery point'}`;
    setRecoverySubmitting(true);
    try {
      const createdTask = await createRecoveryTask(action.mode, {
          clusterId: targetCluster.id,
          protectionPlanId: livePoint.protectionPlanId || action.app.protectionPlanId,
          restorePointId: livePoint.id,
          veleroBackupName: livePoint.veleroBackupName,
          sourceNamespace: sourceNamespaces[0] || livePoint.sourceNamespace || action.app.namespace || action.app.name,
          sourceNamespaces,
          targetNamespace,
          targetNamespaces,
          targetMode: action.config.targetMode,
          restoreMode: action.config.restoreMode,
          artifactMode: action.config.artifactMode,
          conflictPolicy: action.config.conflictPolicy,
          originalNamespaceConfirmed: action.config.originalNamespaceConfirmed,
          includeClusterScoped: action.config.includeClusterScoped,
          useTransforms: action.config.useTransforms,
          transformPreset: action.config.transformPreset,
          storageProfileMode: action.config.storageProfileMode,
          alternateProfileId: action.config.alternateProfileId,
		  forceProceed: action.config.forceProceed,
          includedResources: action.config.restorePackageNamespaces && action.config.restorePackageNamespaces.length > 1 ? [] : action.config.includedResources,
          excludedResources: action.config.restorePackageNamespaces && action.config.restorePackageNamespaces.length > 1 ? [] : action.config.excludedResources,
          storageClassMappings: action.config.storageClassMappings,
          imageMappings: action.config.imageMappings,
          serviceNodePortMappings: action.config.serviceNodePortMappings,
          waitForWorkloads: action.config.waitForWorkloads,
          runValidation: action.mode === 'drill' ? true : action.config.runValidation,
          forceStart: action.config.forceStart,
          contentCatalogLoaded: action.config.contentCatalogLoaded,
          persistentDataExpected: action.config.persistentDataExpected,
      });
      if (currentClusterIdRef.current !== submissionClusterId) return;
      // Keep the just-created task visible before the next platform refresh.
      // Store it under every member namespace; selection later still filters by
      // the exact protection plan id and stable creation time.
      const immediateTask = {
        ...createdTask,
        protectionPlanId: createdTask.protectionPlanId || livePoint.protectionPlanId || action.app.protectionPlanId,
      };
      setSubmittedTaskPointers(previous => ({ ...previous, [immediateTask.id]: previousRecoveryTaskId }));
      setLiveRecoveryTasks(prev => {
        const next = { ...prev };
        unitMembers(action.app).forEach(member => { next[member.name] = immediateTask; });
        return next;
      });
      setSubmittedRecoveryTasks(prev => {
        const next = { ...prev };
        unitMembers(action.app).forEach(member => { next[member.name] = immediateTask; });
        return next;
      });
      setDrTaskEvents(prev => ({
        ...prev,
        [immediateTask.id]: prev[immediateTask.id] || [],
      }));
      setRestoreAction(null);
      if (action.mode === 'takeover') setSyncTaskDetail({ app: action.app, task: immediateTask });
      toast(submittedMessage);
      void refreshPlatformData();
    } catch (error) {
      throw error;
    } finally {
      setRecoverySubmitting(false);
    }
  };
  const renderTaskStatusCell = ({
    stage,
    detail,
    progress,
    onDetails,
    waiting = false,
    warning = false,
  }: {
    stage: string;
    detail: string;
    progress?: number;
    waiting?: boolean;
    warning?: boolean;
    onDetails: (event: React.MouseEvent<HTMLButtonElement>) => void;
  }) => (
    <button type="button" className={`hbdr-task-status-summary is-progress hbdr-task-status-clickable${waiting ? ' hbdr-takeover-handover-status' : ''}${warning ? ' is-warning' : ''}`} aria-label={`View task details: ${stage}`} onClick={onDetails}>
      <strong className="hbdr-task-status-stage" title={stage}>{warning ? <AlertTriangle size={12} aria-hidden="true" /> : waiting ? <Clock size={12} aria-hidden="true" /> : <i className="hbdr-task-status-running" aria-hidden="true" />}{stage}</strong>
      <span className="hbdr-task-status-detail" title={detail}>
        {progress !== undefined && <i className="hbdr-task-status-inline-track"><b style={{ width: `${progress}%` }} /></i>}
        <em>{progress !== undefined ? `${formatPercent(progress)}% · ${detail}` : detail}</em>
      </span>
    </button>
  );
  const renderSyncTaskStatus = (app: AppItem) => {
    // Keep the optimistic submission state visible while the applications
    // snapshot is being refreshed.  During that short window the refreshed
    // row can temporarily omit protectionPlanId, so taskForUnit cannot match
    // it even though the sync request has already been accepted by the API.
    const task = taskForUnit(syncTasks, app) || submittedSyncTasks[app.name];
    const sourceClusterId = unitMembers(app).map(member => member.clusterId).find(Boolean) || app.clusterId || currentClusterId;
    const sourceCluster = clusters.find(cluster => cluster.id === sourceClusterId) || currentCluster || clusters[0] || null;
    const sourceClusterOffline = Boolean(sourceCluster && sourceCluster.connectionStatus !== 'online');
    const appRestorePoints = restorePointsForApp(app);
    const taskPointId = task ? taskRestorePointId(task) : '';
    const taskRestorePoint = task
      ? appRestorePoints.find(point => (taskPointId && point.id === taskPointId) || point.backupTaskId === task.id)
      : undefined;
    const latestPoint = appRestorePoints[0];
    const taskBackupName = task ? String(task.payload?.veleroBackupName || task.payload?.backupName || '') : '';
    const taskVeleroRestorePoint = taskBackupName
      ? appRestorePoints.find(point => point.veleroBackupName === taskBackupName || point.title === taskBackupName || point.title.endsWith(`· ${taskBackupName}`))
      : undefined;
    const taskVisibleRestorePoint = taskRestorePoint || taskVeleroRestorePoint;
    const lastSnapshotTime = latestPoint?.time || '';
    const lastSnapshotLabel = lastSnapshotTime;
    const nextSyncHint = renderNextSyncHint(app);
    if (!task) {
      return lastSnapshotTime ? (
        <span className="hbdr-dr-last-snapshot">
          <strong>Last snapshot</strong>
          <em title={latestPoint?.veleroBackupName || latestPoint?.title || lastSnapshotLabel}>{lastSnapshotLabel}</em>
          {nextSyncHint}
        </span>
      ) : (
        <span className="hbdr-dr-sync-empty">
          <span className="hbdr-dr-task-neutral">No snapshot yet</span>
          {nextSyncHint}
        </span>
      );
    }

    if (isActiveTaskStatus(task.status)) {
      const events = drTaskEvents[task.id] || [];
      const waitingForAgent = sourceClusterOffline || (task.errorCode || '').toUpperCase() === 'AGENT_OFFLINE';
      const display = taskStatusDisplay(task, events);
      if (waitingForAgent) {
        return renderTaskStatusCell({
          stage: 'Agent connection interrupted',
          detail: `${display.detail} · Agent connection interrupted. Last update: ${formatDateTime(String(task.payload?.lastStatusAt || task.startedAt || task.createdAt))}`,
          progress: display.progress,
          onDetails: event => { event.stopPropagation(); setSyncTaskDetail({ app, task }); },
        });
      }
      return renderTaskStatusCell({
        stage: display.stage,
        warning: display.warning,
        detail: progressFreshnessDetail(task, clusters.find(cluster => cluster.id === task.clusterId), display.detail),
        progress: display.progress,
        onDetails: event => { event.stopPropagation(); setSyncTaskDetail({ app, task }); },
      });
    }

    if (isCompletedTaskStatus(task.status)) {
      if (taskHasWarning(task)) {
        const warning = taskFailureSummary(task, drTaskEvents[task.id] || []);
        return <TaskErrorStatus code={warning.code} title={warning.title} description={warning.description} detail={warning.fullText}
          onClick={event => { event.stopPropagation(); setSyncTaskDetail({ app, task, failure: warning }); }} />;
      }
      // Restore-point publication and task completion are persisted separately.
      // If the point has not received backupTaskId yet, use the newest point
      // for this plan instead of showing a stale “creating” label. The list is
      // already scoped to the app's protection plan, so the newest point is
      // the authoritative fallback while the task association catches up.
      const completedPoint = taskVisibleRestorePoint || latestPoint;
      const completedPointLabel = restorePointDisplayLabel(completedPoint) || 'Restore point creating...';
      return (
        <button type="button" className="hbdr-dr-last-snapshot is-inline hbdr-task-status-clickable" aria-label="View sync process" onPointerDown={event => { event.stopPropagation(); setSyncTaskDetail({ app, task }); }} onMouseDown={event => event.stopPropagation()} onClick={event => event.stopPropagation()}>
          <strong title={completedPoint?.veleroBackupName || completedPoint?.title || completedPointLabel}>Last snapshot [{completedPointLabel}]</strong>
          {nextSyncHint}
        </button>
      );
    }

    const failure = taskFailureSummary(task, drTaskEvents[task.id] || []);
    return <TaskErrorStatus code={failure.code} title={failure.title} description={failure.description} detail={failure.fullText}
      onClick={event => { event.stopPropagation(); setSyncTaskDetail({ app, task, failure }); }} />;
  };
  const renderRecoveryTaskStatus = (app: AppItem) => {
    const task = recoveryTaskForUnit(app);
    if (!task) return <span className="hbdr-dr-task-neutral">No recovery task</span>;

    const takeover = takeoverPresentation(task);
    if (takeover?.state === 'awaiting_confirmation') {
      return renderTaskStatusCell({
        stage: 'Business handover',
        detail: 'Awaiting manual confirmation',
        waiting: true,
        onDetails: event => { event.stopPropagation(); setSyncTaskDetail({ app, task }); },
      });
    }

    const actionText = recoveryActionText(task.type);
    const targetNamespace = recoveryNamespaces(task, 'target').join(', ') || app.namespace || app.name;
    const targetClusterId = String(task.clusterId || task.payload?.targetClusterId || '');
    const targetClusterName = clusters.find(cluster => cluster.id === targetClusterId)?.name
      || String(task.payload?.targetCluster || app.targetCluster || '');
    if (isActiveTaskStatus(task.status)) {
      const events = drTaskEvents[task.id] || [];
      const display = taskStatusDisplay(task, events);
      return renderTaskStatusCell({
        stage: display.stage,
        warning: display.warning,
        detail: progressFreshnessDetail(task, clusters.find(cluster => cluster.id === task.clusterId), display.detail),
        progress: display.progress,
        onDetails: event => { event.stopPropagation(); setSyncTaskDetail({ app, task }); },
      });
    }

    if (isCompletedTaskStatus(task.status)) {
      const restorePointId = taskRestorePointId(task);
      const restorePoint = liveRestorePoints.find(point => point.id === restorePointId);
      const restorePointLabel = restorePointDisplayLabel(restorePoint)
        || restorePointDisplayLabel({ taskCreatedAt: String(task.payload?.restorePointTaskCreatedAt || '') })
        || String(task.payload?.restorePointName || '') || `RP-${restorePointId.slice(0, 8) || 'unknown'}`;
      const completedTitle = recoveryCompletedTargetTitle(restorePointLabel, task.completedAt, targetClusterName, targetNamespace, actionText.complete);
      const targetLabel = recoveryCompletedTargetLabel(targetClusterName, targetNamespace);
      return (
        <button type="button" className={`hbdr-recovery-task-complete hbdr-task-status-clickable${takeover ? ` hbdr-takeover-status is-${takeover.tone}` : ''}`} aria-label="View recovery process" onPointerDown={event => { event.stopPropagation(); setSyncTaskDetail({ app, task }); }} onMouseDown={event => event.stopPropagation()} onClick={event => event.stopPropagation()}>
          <strong title={takeover ? takeover.detail : completedTitle}>[{restorePointLabel}] {takeover ? takeover.label : task.type === 'drill' ? 'drilled' : actionText.complete.toLowerCase()}</strong>
          <em title={completedTitle}>{targetLabel}</em>
        </button>
      );
    }

    const failure = taskFailureSummary(task, drTaskEvents[task.id] || []);
    return <TaskErrorStatus code={failure.code} title={failure.title} description={failure.description} detail={failure.fullText}
      onClick={event => { event.stopPropagation(); setSyncTaskDetail({ app, task, failure }); }} />;
  };
  const moveAppsToStage = async (names: string[], target: ApplicationStage) => {
    if (names.length === 0 || stageMovingRef.current) return false;
    const protection = target === 'run' ? 'protected' : target === 'config' ? 'pending_protection' : 'unprotected';
    const targetApps = apps.filter(app => names.includes(app.name) && app.apiId);
    if (targetApps.length === 0) {
      toast('No applications to update');
      return false;
    }
    stageMovingRef.current = true;
    setStageMoving(true);
    try {
      await Promise.all(targetApps.map(app => updateApplicationProtection(app.apiId, protection)));
      setAppUiOverrides(prev => {
        const next = { ...prev };
        targetApps.forEach(app => {
          const key = appOverrideKey(app);
          next[key] = {
            ...(next[key] || {}),
            stage: target,
            protectionStatus: protection,
            isProtected: target === 'run',
            status: target === 'run' ? 'Protected' : mapApplicationStatus(app.status, false),
          };
        });
        return next;
      });
      toast(target === 'config' ? `Moved ${targetApps.length} application${targetApps.length === 1 ? '' : 's'} to Setup DR`
        : target === 'select' ? `Moved ${targetApps.length} application${targetApps.length === 1 ? '' : 's'} back to Select`
        : `Marked ${targetApps.length} application${targetApps.length === 1 ? '' : 's'} as protected`);
      return true;
    } catch (error) {
      toast('Failed to update application stage: ' + (error instanceof Error ? error.message : 'unknown error'));
      return false;
    } finally {
      stageMovingRef.current = false;
      setStageMoving(false);
    }
  };
  const resetProtectionDraft = () => {
    setProtectConfig(prev => ({
      ...prev,
      scope: 'all',
      targetCluster: '',
      dataProtection: initialDataProtection(),
      storageId: '',
      policy: '',
      includeAllResources: true,
      includedResources: [],
      excludedResources: [],
      labelSelector: { matchLabels: {}, matchExpressions: [] },
      resourceSelection: { mode: 'all', namespaceScoped: [], clusterScoped: [] },
    }));
  };
  const completeBackupPreparation = async () => {
    const names = [...selectedSelectApps];
    if (!await moveAppsToStage(names, 'config')) return;
    setProtectWizardOpen(false);
    setSelectedSelectApps([]);
    setSelectedConfigApps(names);
    setStage('config');
  };
  const handlePrimaryAction = async () => {
    if (stage === 'select') {
      if (selectedSelectApps.length === 0) {
        toast('Select applications to protect first');
        return;
      }
      const selectedAppItems = selectedSelectApps
        .map(name => apps.find(app => app.name === name))
        .filter((app): app is AppItem => Boolean(app));
      const blocked = selectedAppItems.filter(isDRUnsupported);
      if (blocked.length > 0) {
        setDrSupportErrorDetail(blocked[0]);
        return;
      }
      setProtectWizardMode('prepare');
      setProtectWizardStep(1);
      setProtectWizardOpen(true);
      return;
    }

    if (stage === 'config') {
      if (selectedConfigApps.length === 0) {
        toast('Select one application to configure protection');
        return;
      }
      // Keep the last successful catalog usable while a fresh scan runs. A
      // cluster API hiccup must not block Custom or silently force the user
      // back to Default.
      setResourceCatalogLoaded(discoveredResourceOptions.namespaceScoped.length > 0);
      // A create flow must never inherit a custom resource selection from the
      // application configured immediately before it. Custom will initialize
      // from the newly discovered namespace catalog (all namespace, no cluster).
      resetProtectionDraft();
      setProtectWizardMode('create');
      setProtectWizardStep(1);
      setProtectWizardOpen(true);
      warmWizardResourceCatalog(apps.find(item => item.name === selectedConfigApps[0]));
      return;
    }

    if (!canStartSync) {
      const notReady = selectedRunNotReadyRows[0];
      if (selectedRunApps.length === 0) {
        toast('Select applications to start sync');
      } else if (notReady) {
        const meta = drStatusMetaForApp(notReady);
        toast(`DR configuration is not ready: ${meta.label}. ${meta.title}`);
      } else {
        toast('Selected applications are syncing. Please cancel or wait for completion first');
      }
      return;
    }

    if (selectedRunApps.length === 0) {
      toast('Select applications to start backup');
      return;
    }
    if (!currentClusterId) {
      toast('Select a source cluster first');
      return;
    }
    const appsWithoutPlan = selectedRunRows.filter(app => !app.protectionPlanId);
    if (appsWithoutPlan.length > 0) {
      toast('Configure DR before starting sync');
      return;
    }
    let syncWarning = '';
    if (syncSubmittingRef.current) return;
    syncSubmittingRef.current = true;
    setSyncSubmitting(true);
    try {
      const submissionClusterId = currentClusterId;
      const previousSyncTaskIds = selectedRunRows.map(app => protectionPlanForApp(app)?.latestSyncTaskId);
      const responses = await Promise.all(selectedRunRows.map(async (app, index) => {
        const plan = protectionPlanForApp(app);
        const response = await createBackupTask({
          clusterId: plan?.sourceClusterId || app.clusterId || currentClusterId,
          appId: app.isMergedPlan ? '' : app.apiId || '',
          protectionPlanId: app.protectionPlanId || '',
          sourceNamespace: app.isMergedPlan ? '' : app.namespace,
          sourceNamespaces: app.isMergedPlan ? unitNamespaces(app) : undefined,
          trigger: 'manual',
        });
        if (currentClusterIdRef.current !== submissionClusterId) return response;
        const task = 'task' in response ? response.task : response;
        if (task?.id) {
          const acceptedTask = { ...task, protectionPlanId: task.protectionPlanId || app.protectionPlanId };
          const keys = [app.name, ...unitMembers(app).map(member => member.name)];
          setSubmittedTaskPointers(previous => ({ ...previous, [task.id]: previousSyncTaskIds[index] }));
          setLiveAppTasks(previous => ({ ...previous, ...Object.fromEntries(keys.map(key => [key, acceptedTask])) }));
          setSubmittedSyncTasks(previous => ({ ...previous, ...Object.fromEntries(keys.map(key => [key, acceptedTask])) }));
        }
        return response;
      }));
      syncWarning = responses.map(response => 'warning' in response ? response.warning : '').find(Boolean) || '';
    } catch (error) {
      toast('Failed to submit sync job: ' + (error instanceof Error ? error.message : 'unknown error'));
      return;
    } finally {
      syncSubmittingRef.current = false;
      setSyncSubmitting(false);
    }
    void refreshPlatformData();
    window.setTimeout(() => {
      void refreshPlatformData();
    }, 1300);
    setSelectedRunApps(selectedRunApps);
    toast(syncWarning || 'Sync task submitted');
  };
  const forceAbort = async (retry = false) => {
    const targets = retry ? displayedAbortTasks.filter(task => abortResults[task.id] && operationOutcome('abort', abortResults[task.id]).retryable) : selectedAbortTasks;
    if (abortSubmittingRef.current || abortLoading || abortLoadError || targets.length === 0 || (abortStarted && !retry)) return;
    abortSubmittingRef.current = true;
    setAbortSubmitting(true);
    const generation = abortLoadGeneration.current;
    setAbortResults(previous => ({ ...previous, ...Object.fromEntries(targets.map(task => [task.id, { failed: false, message: '', submitting: true }])) }));
    try {
      const responses = await Promise.allSettled(targets.map(task => abortTask(task.id)));
      const latestTargets = await Promise.all(responses.map((response, index) => response.status === 'rejected' ? getTask(targets[index].id).catch(() => undefined) : Promise.resolve(response.value.task)));
      const reconciledAborts = await Promise.all(latestTargets.map((target, index) => responses[index].status === 'rejected' && typeof target?.payload?.abortTaskId === 'string' && target.payload.abortRequested === true ? getTask(target.payload.abortTaskId).catch(() => undefined) : Promise.resolve(undefined)));
      if (generation !== abortLoadGeneration.current) return;
      setAbortResults(previous => {
        const next = { ...previous };
        responses.forEach((response, index) => {
          next[targets[index].id] = response.status === 'fulfilled'
            ? { failed: false, message: response.value.warning || '', operationTask: response.value.cancelTask, targetTask: response.value.task, acceptedAt: Date.now() }
            : { failed: !reconciledAborts[index], operationTask: reconciledAborts[index], message: response.reason instanceof Error ? response.reason.message : String(response.reason), targetTask: latestTargets[index], acceptedAt: Date.now() };
        });
        return next;
      });
      setAbortSelectedIds([]);
      setRefreshedDrTasks(previous => {
        const next = { ...previous };
        for (const response of responses) {
          if (response.status === 'fulfilled' && response.value.task) next[response.value.task.id] = response.value.task;
        }
        return next;
      });
      await refreshPlatformData();
    } catch (error) {
      toast('Failed to refresh task status: ' + (error instanceof Error ? error.message : 'unknown error'));
    } finally {
      abortSubmittingRef.current = false;
      setAbortSubmitting(false);
    }
  };
  const openForceAbort = async () => {
    const generation = ++abortLoadGeneration.current;
    const planIds = [...new Set(selectedRunRows.map(app => app.protectionPlanId || '').filter(Boolean))];
    setAppBulkMenuOpen(false);
    setAbortDialogTasks(selectedAbortCandidates);
    setAbortSelectedIds([]);
    setAbortResults({});
    setAbortLoadError('');
    setAbortLoading(true);
    setOperationConfirm('force-abort');
    try {
      const responses = await Promise.all(planIds.map(protectionPlanId => listTasks({ protectionPlanId, statuses: ['queued', 'dispatched', 'accepted', 'running', 'syncing', 'finalizing', 'canceling'] })));
      if (generation !== abortLoadGeneration.current) return;
      setAbortDialogTasks(forceAbortCandidates(planIds, responses.flatMap(response => response.items)));
    } catch (error) {
      if (generation === abortLoadGeneration.current) setAbortLoadError(error instanceof Error ? error.message : 'Unable to load active tasks');
    } finally {
      if (generation === abortLoadGeneration.current) setAbortLoading(false);
    }
  };
  const modifyProtection = async () => {
    if (selectedRunApps.length !== 1) {
      toast('Select one protected application to modify protection');
      return;
    }
    const selectedApp = selectedRunRows[0];
    const plan = selectedApp ? protectionPlanForApp(selectedApp) : undefined;
    if (!plan || !selectedApp) {
      toast('The existing DR configuration could not be found. Refresh and try again.');
      return;
    }
    if (plan) {
      setProtectConfig(prev => ({
        ...prev,
        storageId: plan.storageRepoId || '',
        dataProtection: initialDataProtection(plan),
        policy: plan.policyId || 'manual',
        targetCluster: clusters.find(cluster => cluster.id === plan.targetClusterId)?.name || '',
        mergeNamespaces: unitMembers(selectedApp).length > 1,
        resourceSelection: {
          mode: plan.resourceSelection?.mode || 'all',
          namespaceScoped: [...(plan.resourceSelection?.namespaceScoped || [])],
          clusterScoped: [...(plan.resourceSelection?.clusterScoped || [])],
          includeRules: (plan.resourceSelection?.includeRules || []).map(rule => {
            const option = discoveredResourceOptions.namespaceScoped.find(item => (item.kind || item.label) === rule.resource);
            const dependencies = rule.dependencies?.length ? rule.dependencies : (rule.mode === 'object' ? (rule.names || []).flatMap(name => option?.dependencies?.[name] || []).filter((item, itemIndex, list) => list.findIndex(candidate => candidate.kind === item.kind && candidate.name === item.name) === itemIndex).map(item => ({ ...item, selected: true })) : []);
            return { ...rule, names: [...(rule.names || [])], dependencies };
          }),
          excludeRules: (plan.resourceSelection?.excludeRules || []).map(rule => ({ ...rule, names: [...(rule.names || [])] })),
        },
        scope: plan.scopeType === 'filtered' ? 'filter' : 'all',
        includeAllResources: plan.scopeType === 'filtered' ? !plan.includedResources?.length : !plan.resourceSelection || plan.resourceSelection.mode === 'all',
        includeClusterScoped: plan.includeClusterScoped,
        includedResources: [...(plan.includedResources || [])],
        excludedResources: [...(plan.excludedResources || [])],
        labelSelector: { matchLabels: { ...plan.labelSelector?.matchLabels }, matchExpressions: (plan.labelSelector?.matchExpressions || []).map(expression => ({ ...expression, values: [...(expression.values || [])] })) },
      }));
    }
    setResourceCatalogLoaded(discoveredResourceOptions.namespaceScoped.length > 0);
    setProtectWizardMode('modify');
    setProtectWizardStep(1);
    setProtectWizardOpen(true);
    warmWizardResourceCatalog(selectedApp, true);
  };
  const deleteDrConfiguration = async () => {
	if (selectedRunHasActiveTasks) {
		toast(cleanupBlockedReason);
		return;
	}
	if (cleanupSubmittingRef.current) return;
    if (selectedRunApps.length === 0) {
      toast('Select applications to cleanup resources');
      return;
    }
    const targetRows = selectedRunRows;
    const targetApps = targetRows.flatMap(app => app.memberApps?.length ? app.memberApps : [app]);
    const planIds = Array.from(new Set(targetRows.map(app => app.protectionPlanId).filter(Boolean) as string[]));
    const cleaningRows = targetRows.filter(app => isProtectionPlanCleaning(protectionPlanForApp(app)?.status));
    if (cleaningRows.length > 0) {
      toast('Selected resources are already being cleaned');
      return;
    }
	cleanupSubmittingRef.current = true;
	const cleanupGeneration = ++cleanupPollGeneration.current;
	setConfiguringPlanIds(previous => previous.filter(id => !planIds.includes(id)));
	setConfiguringAppNames(previous => previous.filter(name => !targetApps.some(app => app.name === name)));
	setCleaningPlanIds(prev => Array.from(new Set([...prev, ...planIds])));
	// Persist the cleanup state in the local plan model before dispatch. An
	// inventory refresh must never briefly render an active plan as Ready while
	// the DELETE request and the persisted cleanup state are converging.
	setProtectionPlans(prev => prev.map(plan => planIds.includes(plan.id) ? { ...plan, status: 'cleaning' } : plan));
    try {
      const responses = await Promise.all(planIds.map(planId => deleteProtectionPlan(planId, forceCleanup)));
	  if (cleanupGeneration !== cleanupPollGeneration.current) return;
      setProtectionPlans(previous => previous.map(plan => {
        const response = responses.find(item => item.id === plan.id);
        return response ? { ...plan, ...response } : plan;
      }));
      setCleaningPlanIds(previous => previous.filter(id => !planIds.includes(id)));
      const appsWithoutPlan = targetApps.filter(app => !app.protectionPlanId && app.apiId);
      if (appsWithoutPlan.length > 0) {
        await Promise.all(appsWithoutPlan.map(app =>
          updateApplicationProtection(app.apiId, 'pending_protection')
        ));
      }
    } catch (error) {
		if (cleanupGeneration !== cleanupPollGeneration.current) return;
		await refreshPlatformData();
      toast('Failed to cleanup resources: ' + (error instanceof Error ? error.message : 'unknown error'));
		setCleaningPlanIds(prev => prev.filter(id => !planIds.includes(id)));
		cleanupSubmittingRef.current = false;
      return;
    }
    setAppUiOverrides(prev => {
      const next = { ...prev };
      targetApps.forEach(app => {
        const key = appOverrideKey(app);
        delete next[key];
      });
      return next;
    });
    setSelectedRunApps([]);
    toast('Cleanup submitted');
    let pendingPlanIds = new Set(planIds);
    let hadFailure = false;
    const pollCleanup = () => {
      window.setTimeout(async () => {
        if (cleanupGeneration !== cleanupPollGeneration.current) return;
        try {
          const response = await listProtectionPlans();
          if (cleanupGeneration !== cleanupPollGeneration.current) return;
          const remainingPlans = listItems(response).filter(plan => pendingPlanIds.has(plan.id));
          const completedIds = new Set([...pendingPlanIds].filter(id => !remainingPlans.some(plan => plan.id === id)));
          const failedPlans = remainingPlans.filter(plan => plan.status === 'cleanup_failed');
          hadFailure ||= failedPlans.length > 0;
          pendingPlanIds = new Set(remainingPlans.filter(plan => plan.status !== 'cleanup_failed').map(plan => plan.id));
          setProtectionPlans(previous => previous.filter(plan => !completedIds.has(plan.id)).map(plan => remainingPlans.find(item => item.id === plan.id) || plan));
          if (completedIds.size || failedPlans.length) {
            setAppUiOverrides(previous => {
              const next = { ...previous };
              targetApps.filter(app => completedIds.has(app.protectionPlanId || '')).forEach(app => {
                const key = appOverrideKey(app);
                next[key] = {
                  ...next[key],
                  stage: 'config',
                  protectionStatus: 'pending_protection',
                  isProtected: false,
                  status: mapApplicationStatus(app.status, false),
                  protectionPlanId: '',
                  protectionPlanCreatedAt: '',
                };
              });
              return next;
            });
            await refreshPlatformData();
          }
          if (pendingPlanIds.size) {
            pollCleanup();
            return;
          }
          cleanupSubmittingRef.current = false;
          if (hadFailure) {
            toast('Cleanup failed. Open the task details to review the cause, then retry or select Force cleanup.');
          } else {
            setSelectedConfigApps([]);
            setStage('config');
            toast('Cleanup completed. Application returned to Setup DR.');
          }
        } catch {
          if (cleanupGeneration === cleanupPollGeneration.current) pollCleanup();
        }
      }, 3000);
    };
    void refreshPlatformData();
    pollCleanup();
  };

  const openDrillCleanup = async () => {
    const generation = ++drillCleanupGeneration.current;
    setAppBulkMenuOpen(false);
    setOperationConfirm('cleanup-drill');
    setDrillCleanupSelected([]);
    setDrillCleanupResults({});
    frozenCleanupCandidates.current = [];
    setDrillCleanupError('');
    setDrillCleanupLoading(true);
    try {
      const planIds = [...new Set(selectedRunRows.map(app => app.protectionPlanId || '').filter(Boolean))];
      const responses = await Promise.all(planIds.map(protectionPlanId => listTasks({ protectionPlanId, types: ['drill', 'restore', 'takeover', 'protection-cleanup'] })));
      if (generation === drillCleanupGeneration.current) setDrillCleanupTasks(responses.flatMap(response => response.items));
    } catch (error) {
      if (generation === drillCleanupGeneration.current) setDrillCleanupError(error instanceof Error ? error.message : 'Unable to load drill resources');
    } finally {
      if (generation === drillCleanupGeneration.current) setDrillCleanupLoading(false);
    }
  };
  const cleanupDrillResources = async (retry = false) => {
    const targets = retry ? cleanupCandidates.filter(item => drillCleanupResults[item.task.id] && operationOutcome('cleanup', drillCleanupResults[item.task.id]).retryable) : selectedCleanupCandidates;
    if (drillCleanupSubmittingRef.current || drillCleanupLoading || drillCleanupError || !targets.length || (cleanupStarted && !retry)) return;
    drillCleanupSubmittingRef.current = true;
    setDrillCleanupSubmitting(true);
    const generation = drillCleanupGeneration.current;
    if (!cleanupStarted) frozenCleanupCandidates.current = cleanupCandidates;
    setDrillCleanupResults(previous => ({ ...previous, ...Object.fromEntries(targets.map(item => [item.task.id, { failed: false, message: '', submitting: true }])) }));
    try {
      const responses = await Promise.allSettled(targets.map(item => cleanupDrillTask(item.task.id, item.namespaces)));
      const reconciledCleanups = await Promise.all(responses.map(async (response, index) => {
        if (response.status !== 'rejected') return undefined;
        try {
          const tasks = await listTasks({ protectionPlanId: targets[index].task.protectionPlanId, types: ['protection-cleanup'] });
          return tasks.items.filter(task => task.payload?.cleanupMode === 'drill' && task.payload?.drillTaskId === targets[index].task.id && !isFailedStatus(task.status) && JSON.stringify([...(task.payload?.drillNamespaces || [])].sort()) === JSON.stringify([...targets[index].namespaces].sort())).sort((first, second) => second.createdAt.localeCompare(first.createdAt))[0];
        } catch { return undefined; }
      }));
      if (generation !== drillCleanupGeneration.current) return;
      setDrillCleanupResults(previous => {
        const next = { ...previous };
        responses.forEach((response, index) => {
          next[targets[index].task.id] = response.status === 'fulfilled'
            ? { failed: false, message: ('warning' in response.value && response.value.warning) || '', operationTask: 'task' in response.value ? response.value.task : response.value, acceptedAt: Date.now() }
            : { failed: !reconciledCleanups[index], operationTask: reconciledCleanups[index], message: response.reason instanceof Error ? response.reason.message : String(response.reason), acceptedAt: Date.now() };
        });
        return next;
      });
      setDrillCleanupSelected([]);
      setDrillCleanupTasks(previous => [...previous, ...responses.flatMap(response => response.status === 'fulfilled' ? ['task' in response.value ? response.value.task : response.value] : [])]);
      await refreshPlatformData();
    } catch (error) {
      toast('Unable to refresh cleanup status: ' + (error instanceof Error ? error.message : String(error)));
    } finally {
      drillCleanupSubmittingRef.current = false;
      setDrillCleanupSubmitting(false);
    }
  };
  const pollProtectionPlanActivation = (planIds: string[], appNames: string[], remaining: number) => {
    if (planIds.length === 0 || remaining <= 0) return;
    window.setTimeout(async () => {
      try {
        await refreshPlatformData();
        const response = await listProtectionPlans();
        const plans = listItems(response);
        const watched = plans.filter(plan => planIds.includes(plan.id));
        setProtectionPlans(prev => {
          const byId = new Map(prev.map(plan => [plan.id, plan]));
          watched.forEach(plan => {
            byId.set(plan.id, { ...(byId.get(plan.id) || {}), ...plan });
          });
          return Array.from(byId.values()).sort((a, b) => (b.createdAt || '').localeCompare(a.createdAt || ''));
        });
        const done = watched.length === planIds.length && watched.every(plan =>
		  ['ready', 'ready_with_warning', 'configuration_failed', 'cleanup_failed'].includes((plan.status || '').toLowerCase())
        );
        if (!done) {
          pollProtectionPlanActivation(planIds, appNames, remaining - 1);
        } else {
		  setConfiguringPlanIds(prev => prev.filter(id => !planIds.includes(id)));
		  setConfiguringAppNames(prev => prev.filter(name => !appNames.includes(name)));
          void refreshPlatformData();
        }
      } catch {
        pollProtectionPlanActivation(planIds, appNames, remaining - 1);
      }
    }, 1500);
  };
  const finishProtectWizard = async () => {
    if (protectSubmittingRef.current) return;
    protectSubmittingRef.current = true;
    setProtectSubmitting(true);
    const targetRows = protectWizardMode === 'modify'
      ? selectedRunRows
      : selectedConfigApps
        .map(name => apps.find(item => item.name === name))
        .filter((app): app is AppItem => Boolean(app));
    const targetApps = Array.from(new Set(targetRows.flatMap(row => unitMembers(row).map(app => app.name))));
    const targetNamespaces = new Set(targetRows.flatMap(row => unitMembers(row).map(app => app.namespace).filter(Boolean)));
    const effectiveResourceSelection = targetNamespaces.size > 1
      ? { mode: 'all' as const, namespaceScoped: [] as string[], clusterScoped: [] as string[] }
      : protectConfig.resourceSelection;
    if (!resourceSelectionValid(effectiveResourceSelection)) {
      toast('Select at least one resource type to include');
      protectSubmittingRef.current = false;
      setProtectSubmitting(false);
      return;
    }
    if (!currentClusterId) {
      toast('Select a source cluster first');
      protectSubmittingRef.current = false;
      setProtectSubmitting(false);
      return;
    }
    if (!protectConfig.storageId) {
      toast('Select a storage repository before saving DR configuration');
      protectSubmittingRef.current = false;
      setProtectSubmitting(false);
      return;
    }
    const targetCluster = clusters.find(cluster => cluster.name === protectConfig.targetCluster);
    if (targetCluster && !clustersAreDRCompatible(currentCluster?.clusterType, targetCluster.clusterType)) {
      toast(clusterCompatibilityMessage(currentCluster?.clusterType));
      protectSubmittingRef.current = false;
      setProtectSubmitting(false);
      return;
    }
    const policyId = policies.some(policy => policy.id === protectConfig.policy) ? protectConfig.policy : '';
    const scopeType = protectConfig.scope === 'filter' ? 'filtered' : 'all';
    const targetAppMeta = targetApps
      .map(name => apps.find(item => item.name === name))
      .filter((app): app is AppItem => Boolean(app?.apiId))
      .map(app => ({ apiId: app.apiId as string, name: app.name }));
    if (targetAppMeta.length === 0) {
      toast('No applications selected to protect');
      protectSubmittingRef.current = false;
      setProtectSubmitting(false);
      return;
    }
    const planGroups = protectConfig.mergeNamespaces || protectWizardMode === 'modify'
      ? [targetAppMeta]
      : targetAppMeta.map(meta => [meta]);
    const createdPlans: ApiProtectionPlan[] = [];
    const planIdByAppName: Record<string, string> = {};
	// Own the visible transaction before the first POST. Platform refreshes can
	// otherwise promote an application with a very fast activation to Ready
	// before the create response gives this component a plan ID.
	setConfiguringAppNames(prev => Array.from(new Set([...prev, ...targetApps])));
    try {
      for (const group of planGroups) {
        const existingPlanId = protectWizardMode === 'modify' ? selectedRunRows[0]?.protectionPlanId : undefined;
        if (protectWizardMode === 'modify' && !existingPlanId) throw new Error('The existing DR configuration could not be found. Refresh and try again.');
        const savePlan = existingPlanId ? (input: Record<string, unknown>) => updateProtectionPlan(existingPlanId, input) : createProtectionPlan;
        const createdPlan = await savePlan({
          sourceClusterId: currentClusterId,
          dataProtection: protectConfig.dataProtection,
          appIds: group.map(meta => meta.apiId),
          scopeType,
          includedResources: protectConfig.scope === 'filter' && !protectConfig.includeAllResources ? protectConfig.includedResources : [],
          resourceSelection: effectiveResourceSelection,
          labelSelector: protectConfig.scope === 'filter' ? protectConfig.labelSelector : { matchLabels: {}, matchExpressions: [] },
          excludedResources: protectConfig.scope === 'filter' ? protectConfig.excludedResources : [],
          includeClusterScoped: protectWizardMode === 'modify' && targetNamespaces.size === 1 && Boolean(protectConfig.includeClusterScoped),
          storageRepoId: protectConfig.storageId,
          policyId,
          targetClusterId: targetCluster?.id || '',
          preHooks: existingPlanId ? protectionPlans.find(plan => plan.id === existingPlanId)?.preHooks || [] : protectConfig.preScripts.map(scriptPayload),
          postHooks: existingPlanId ? protectionPlans.find(plan => plan.id === existingPlanId)?.postHooks || [] : protectConfig.postScripts.map(scriptPayload),
        });
        createdPlans.push(createdPlan);
        group.forEach(meta => {
          planIdByAppName[meta.name] = createdPlan.id;
        });
      }
	  // A persisted plan is enough to enter stage 3. Do this before auxiliary
	  // application-state and capability requests so the user sees one clear,
	  // continuous Configuring state immediately after Save succeeds.
	  setConfiguringPlanIds(prev => Array.from(new Set([...prev, ...createdPlans.map(plan => plan.id)])));
	  setProtectionPlans(prev => {
		const byId = new Map(prev.map(plan => [plan.id, plan]));
		createdPlans.forEach(plan => byId.set(plan.id, { ...(byId.get(plan.id) || {}), ...plan }));
		return Array.from(byId.values()).sort((a, b) => (b.createdAt || '').localeCompare(a.createdAt || ''));
	  });
	  setAppUiOverrides(prev => {
		const next = { ...prev };
		targetAppMeta.forEach(meta => {
		  const app = apps.find(item => item.name === meta.name);
		  const key = app ? appOverrideKey(app) : `${currentClusterId}::${meta.name}`;
		  next[key] = { ...(next[key] || {}), stage: 'run', protectionStatus: 'protected', protectionPlanId: planIdByAppName[meta.name], isProtected: true, status: 'Protected' };
		});
		return next;
	  });
	  setProtectWizardOpen(false);
	  setStage('run');
      // Promote the applications to "protected" so the protection_status in
      // the database matches the stage-3 UI state, and a fresh page load
      // still shows these apps in stage 3.
	  void Promise.allSettled(targetAppMeta.map(meta =>
		updateApplicationProtection(meta.apiId, 'protected')
	  )).then(() => refreshPlatformData());
	  // Capability evidence is collected on demand after DR configuration.
	  // Periodic inventory intentionally does not upload cluster-wide API data.
	  void Promise.allSettled(targetAppMeta.flatMap(meta => {
		const requests: Promise<unknown>[] = [requestClusterInventory(currentClusterId, { scope: 'capabilities', namespace: meta.name, includeDetails: true, reason: 'dr_configuration' })];
		if (targetCluster?.id && targetCluster.id !== currentClusterId) {
		  requests.push(requestClusterInventory(targetCluster.id, { scope: 'capabilities', namespace: meta.name, includeDetails: true, reason: 'dr_configuration' }));
		}
		return requests;
	  }));
      const selectedPolicy = policies.find(policy => policy.id === policyId);
      const selectedStorage = storage.find(repo => repo.id === protectConfig.storageId);
      const selectedTarget = targetCluster;
      setProtectionPlans(prev => {
        const byId = new Map(prev.map(plan => [plan.id, plan]));
        createdPlans.forEach(plan => {
          byId.set(plan.id, { ...(byId.get(plan.id) || {}), ...plan });
        });
        return Array.from(byId.values()).sort((a, b) => (b.createdAt || '').localeCompare(a.createdAt || ''));
      });
      setAppUiOverrides(prev => {
        const next = { ...prev };
        targetAppMeta.forEach(meta => {
          const createdPlan = createdPlans.find(plan => plan.id === planIdByAppName[meta.name]);
          const app = apps.find(item => item.name === meta.name);
          const key = app ? appOverrideKey(app) : `${currentClusterId}::${meta.name}`;
          next[key] = {
            ...(next[key] || {}),
            stage: 'run',
            protectionStatus: 'protected',
            protectionPlanId: planIdByAppName[meta.name],
            protectionPlanCreatedAt: createdPlan?.createdAt,
            policy: selectedPolicy?.name || '',
            storage: selectedStorage?.name,
            targetCluster: selectedTarget?.name || '',
            isProtected: true,
            status: 'Protected',
            lastBackup: 'synced recently',
          };
        });
        return next;
      });
    } catch (error) {
	  setConfiguringAppNames(prev => prev.filter(name => !targetApps.includes(name)));
	  setConfiguringPlanIds(prev => prev.filter(id => !createdPlans.some(plan => plan.id === id)));
      toast('Failed to save DR configuration: ' + (error instanceof Error ? error.message : 'unknown error'));
      protectSubmittingRef.current = false;
      setProtectSubmitting(false);
      return;
    }
    setProtectedAppNames(prev => Array.from(new Set([...prev, ...targetApps])));
    if (protectWizardMode === 'create') {
      setConfigAppNames(prev => prev.filter(name => !targetApps.includes(name)));
    }
    setSelectedRunApps(protectConfig.mergeNamespaces && createdPlans.length === 1 ? [`plan:${createdPlans[0].id}`] : targetApps);
    setSelectedConfigApps([]);
	setProtectWizardOpen(false);
    setProtectWizardMode('create');
    setProtectWizardStep(1);
    setStage('run');
    void refreshPlatformData();
    pollProtectionPlanActivation(createdPlans.map(plan => plan.id), targetApps, 40);
    const warning = createdPlans.map(plan => plan.warning).find(Boolean);
    const activating = createdPlans.some(plan => plan.status && plan.status !== 'active');
    if (warning) {
      toast(`DR configuration saved. Configuration is in progress: ${warning}`);
    } else if (activating) {
      toast('DR configuration saved. Protection plan activation is in progress.');
    } else {
      toast(protectWizardMode === 'modify' ? 'DR configuration updated' : 'DR configuration saved');
    }
    protectSubmittingRef.current = false;
    setProtectSubmitting(false);
  };
  const resetExcludeRuleForm = () => {
    setNewExcludeRule({ group: '', resource: '', name: '', version: '', labels: '' });
    setEditingRuleIndex(null);
    setShowAddRuleForm(false);
  };
  const saveExcludeRule = () => {
    const normalizedRule = {
      group: '',
      resource: newExcludeRule.resource,
      name: '',
      version: '',
      labels: '',
    };
    if (!Object.values(normalizedRule).some(Boolean)) {
      resetExcludeRuleForm();
      return;
    }
    setProtectConfig(prev => {
      const rules = [...prev.excludeRules];
      if (editingRuleIndex === null) {
        rules.push(normalizedRule);
      } else {
        rules[editingRuleIndex] = normalizedRule;
      }
      return { ...prev, excludeRules: rules };
    });
    resetExcludeRuleForm();
  };
  const editExcludeRule = (rule: typeof newExcludeRule, index: number) => {
    setNewExcludeRule({
      group: rule.group || '',
      resource: rule.resource || '',
      name: rule.name || '',
      version: rule.version || '',
      labels: rule.labels || '',
    });
    setEditingRuleIndex(index);
    setShowAddRuleForm(true);
  };
  const saveScript = (
    type: 'preScripts' | 'postScripts',
    script: { name: string; size: number; lastModified?: number; content: string; source: 'upload' | 'manual'; isEntry?: boolean },
    index: number | null = null
  ) => {
    setProtectConfig(prev => {
      const currentScripts = [...prev[type]];
      if (index === null) {
        const existingIndex = currentScripts.findIndex(item => item.name === script.name);
        const hasEntry = currentScripts.some((item, itemIndex) => (item.isEntry ?? itemIndex === 0));
        const nextScript = { ...script, isEntry: script.isEntry ?? !hasEntry };
        if (existingIndex >= 0) {
          currentScripts[existingIndex] = { ...nextScript, isEntry: currentScripts[existingIndex].isEntry ?? existingIndex === 0 };
        } else {
          currentScripts.push(nextScript);
        }
      } else {
        currentScripts[index] = { ...script, isEntry: script.isEntry ?? currentScripts[index]?.isEntry ?? index === 0 };
      }
      return { ...prev, [type]: currentScripts };
    });
  };
  const handleFileUpload = async (type: 'preScripts' | 'postScripts', event: React.ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    if (!file) return;
    const content = await file.text().catch(() => '');
    saveScript(type, {
      name: file.name,
      size: file.size,
      lastModified: file.lastModified,
      content,
      source: 'upload',
    });
    event.target.value = '';
  };
  const removeScript = (type: 'preScripts' | 'postScripts', index: number) => {
    setProtectConfig(prev => {
      const removedWasEntry = prev[type][index]?.isEntry ?? index === 0;
      const list = prev[type].filter((_, itemIndex) => itemIndex !== index);
      if (removedWasEntry && list.length > 0 && !list.some(item => item.isEntry)) {
        list[0] = { ...list[0], isEntry: true };
      }
      return { ...prev, [type]: list };
    });
  };
  const setEntryScript = (type: 'preScripts' | 'postScripts', index: number) => {
    setProtectConfig(prev => {
      if (index < 0 || index >= prev[type].length) return prev;
      const list = prev[type].map((script, itemIndex) => ({ ...script, isEntry: itemIndex === index }));
      return { ...prev, [type]: list };
    });
  };

  useEffect(() => {
    const owner = props.draftOwner;
    if (!owner || !currentClusterId || !protectWizardOpen || protectWizardMode === 'prepare') return;
    const applications = protectWizardMode === 'modify' ? selectedRunApps : selectedConfigApps;
    const preserve = () => {
      if (protectSubmittingRef.current || applications.length === 0) return;
      rememberDRSessionDraft({ owner, clusterId: currentClusterId, mode: protectWizardMode,
        step: protectWizardStep, applications, config: protectConfig });
    };
    window.addEventListener(PRESERVE_SESSION_DRAFT_EVENT, preserve);
    return () => window.removeEventListener(PRESERVE_SESSION_DRAFT_EVENT, preserve);
  }, [currentClusterId, props.draftOwner, protectConfig, protectWizardMode, protectWizardOpen, protectWizardStep, selectedConfigApps, selectedRunApps]);

  useEffect(() => {
    if (!props.draftOwner || !currentClusterId || !configurationCatalogReady || protectWizardOpen) return;
    const names = [...apps.map(app => app.name), ...protectionPlans.map(plan => `plan:${plan.id}`)];
    const draft = restoreDRSessionDraft(props.draftOwner, currentClusterId, names);
    if (!draft) return;
    if (draft.mode === 'modify') setSelectedRunApps(draft.applications);
    else setSelectedConfigApps(draft.applications);
    setStage(draft.mode === 'modify' ? 'run' : 'config');
    setProtectConfig(draft.config);
    setProtectWizardMode(draft.mode);
    setProtectWizardStep(draft.step);
    setProtectWizardOpen(true);
  }, [apps, configurationCatalogReady, currentClusterId, props.draftOwner, protectWizardOpen, protectionPlans, setStage]);

  const editedNamespaces = protectWizardMode === 'modify' ? [...new Set(selectedRunRows.flatMap(unitNamespaces))] : [];
  const protectWizardProps: DrWizardProps = {
    applicationConsistencyProfiles: currentCluster?.applicationConsistencyProfiles,
    snapshotCapabilities: currentCluster?.capabilities,
    snapshotSourceClusterId: currentClusterId,
    snapshotCapabilitiesCollectedAt: currentCluster?.capabilitiesCollectedAt,
    snapshotNamespaces: protectWizardMode === 'modify' ? editedNamespaces : wizardTargetNames.flatMap(name => {
      const app = apps.find(item => item.name === name);
      return app ? unitMembers(app).map(member => member.namespace || member.name) : [name];
    }),
    sourceStorageClasses: currentCluster?.storageClasses,
    open: protectWizardOpen,
    step: protectWizardStep,
    setStep: setProtectWizardStep,
    onClose: () => setProtectWizardOpen(false),
    onFinish: protectWizardMode === 'prepare' ? completeBackupPreparation : finishProtectWizard,
    submitting: protectSubmitting || stageMoving,
    targetSummary: protectWizardMode === 'modify' ? editedNamespaces.join(', ') : wizardTargetSummary,
    targetCount: protectWizardMode === 'modify' ? editedNamespaces.length : wizardTargetNames.length,
    targetNames: protectWizardMode === 'modify' ? editedNamespaces : wizardTargetNames,
    protectConfig,
    setProtectConfig,
    showAddRuleForm,
    setShowAddRuleForm,
    newExcludeRule,
    setNewExcludeRule,
    editingRuleIndex,
    resetExcludeRuleForm,
    saveExcludeRule,
    editExcludeRule,
    storage,
    policyOptions,
    filteredPolicyOptions,
    paginatedPolicyOptions,
    wizardPolicySearchQuery,
    setWizardPolicySearchQuery,
    setWizardPolicyPage,
    wizardPolicyPage,
    wizardPolicyTotalPages,
    wizardPolicyPageSize,
    targetClusterOptions,
    labelOptions: wizardLabelOptions,
    namespaceResourceOptions: discoveredResourceOptions.namespaceScoped,
    customResourcesLoaded: resourceCatalogLoaded,
    onRequestCustomResources: loadWizardCustomResources,
    preScriptRef,
    postScriptRef,
    handleFileUpload,
    saveScript,
    removeScript,
    setEntryScript,
    onCreateStorage: openStorage,
    onRegisterCluster: openClusters,
    onCreatePolicy: openPolicies,
  };

  return (
    <>
      <div className="hbdr-application-stages" role="group" aria-label="Application protection stages">
        {stageCards.map((card, index) => (
          <React.Fragment key={card.key}>
            <button type="button" onClick={() => setStage(card.key)}
              aria-pressed={stage === card.key}
              className={`hbdr-application-stage is-${card.key}`}>
              <div className="hbdr-application-stage-heading">
                <span className="hbdr-application-stage-icon"><card.icon size={18} aria-hidden="true" /></span>
                <span className="hbdr-application-stage-title">{card.title}</span>
                {stage === card.key && <span className="hbdr-application-stage-selected" aria-hidden="true"><Check size={12} />Current</span>}
              </div>
              <p>{card.desc}</p>
              <div className="hbdr-application-stage-metric"><strong>{card.count}</strong><span>{card.metric}</span></div>
            </button>
            {index < stageCards.length - 1 && <span className="hbdr-application-stage-arrow" aria-hidden="true"><ChevronRight size={17} strokeWidth={2.25} /></span>}
          </React.Fragment>
        ))}
      </div>

      <div className="hbdr-dr-table-card">
        <div className="hbdr-dr-table-head">
          <div className="hbdr-dr-toolbar">
            <div className={`hbdr-dr-action-group hbdr-dr-action-group-managed hbdr-dr-action-group-${stage}`}>
            {stage === 'select' && (
              <button
                type="button"
                onClick={handlePrimaryAction}
                disabled={primaryDisabled || stageMoving}
                title={waitingForApplicationSelection && !stageMoving ? 'Select applications to prepare' : selectedHasUnsupportedDR ? `${unsupportedDRSelectionMessage} Open View Details or check DR Support for details.` : undefined}
                data-awaiting-selection={waitingForApplicationSelection && !stageMoving}
                className="hbdr-dr-action-primary"
              >
                <ChevronRight size={15} />{stageMoving ? 'Moving…' : 'Prepare'}
              </button>
            )}
            {stage === 'config' && (
              <>
                <button onMouseEnter={() => preloadDialog(ProtectApplicationsWizard)} onFocus={() => preloadDialog(ProtectApplicationsWizard)} onClick={() => void handlePrimaryAction()} disabled={!configurationCatalogReady || primaryDisabled || resourceCatalogLoading || selectedConfigApps.length === 0 || selectedConfigApps.some(name => { const app = apps.find(item => item.name === name); return !app || isDRSupportUnknown(app) || isDRUnsupported(app); })} data-awaiting-selection={waitingForApplicationSelection && configurationCatalogReady && !resourceCatalogLoading}
                  title={waitingForApplicationSelection && configurationCatalogReady && !resourceCatalogLoading ? 'Select applications to protect' : undefined}
                  className="hbdr-dr-action-primary"><ShieldCheck size={15} />Set Up</button>
                <button
                  type="button"
                  onClick={async () => {
                    if (selectedConfigApps.length === 0) {
                      toast('Select applications to move back');
                      return;
                    }
                    const names = [...selectedConfigApps];
                    if (!await moveAppsToStage(names, 'select')) return;
                    setSelectedConfigApps([]);
                    setStage('select');
                  }}
                  disabled={!canManageSync || selectedConfigApps.length === 0 || stageMoving}
                  className="hbdr-dr-action-primary hbdr-dr-action-ghost"
                >
                  <ArrowLeft size={15} />{stageMoving ? 'Moving…' : 'Move Back'}
                </button>
              </>
            )}
            {isRunStage && (
              <>
                <button onClick={handlePrimaryAction} disabled={!canStartSync}
                  data-awaiting-selection={waitingForApplicationSelection && !syncSubmitting}
                  title={waitingForApplicationSelection && !syncSubmitting ? 'Select protected applications to sync' : undefined}
                  className="hbdr-dr-action-primary"><Play size={14} />{syncSubmitting ? 'Submitting…' : 'Start Sync'}</button>
                <button onMouseEnter={() => preloadDialog(RecoveryWizardModal)} onFocus={() => preloadDialog(RecoveryWizardModal)} disabled={!canExecuteDrill || !canRestoreAction} title={hasSelectedRunActiveRecoveryTask ? 'A recovery task is already running' : undefined} onClick={() => openRestoreAction('drill')} className="hbdr-dr-action-primary hbdr-dr-action-ghost"><History size={14} />Drill</button>
                <button onMouseEnter={() => preloadDialog(RecoveryWizardModal)} onFocus={() => preloadDialog(RecoveryWizardModal)} disabled={!canExecuteRecovery || !canRestoreAction} title={hasSelectedRunActiveRecoveryTask ? 'A recovery task is already running' : undefined} onClick={() => openRestoreAction('takeover')} className="hbdr-dr-action-danger"><AlertTriangle size={14} />Takeover</button>
              </>
            )}
            <div className="relative">
              <button onClick={() => setAppBulkMenuOpen(prev => !prev)} className="hbdr-dr-more">
                More <ChevronDown size={15} className={appBulkMenuOpen ? 'rotate-180 transition-transform' : 'transition-transform'} />
              </button>
              <AnimatePresence>
                {appBulkMenuOpen && (
                  <>
                    <div className="fixed inset-0 z-30" onClick={() => setAppBulkMenuOpen(false)} />
                    <motion.div
                      initial={{ opacity: 0, y: 8, scale: 0.96 }}
                      animate={{ opacity: 1, y: 0, scale: 1 }}
                      exit={{ opacity: 0, y: 8, scale: 0.96 }}
                      className="absolute right-0 top-11 z-40 w-52 overflow-hidden rounded-2xl border border-slate-100 bg-white py-1 shadow-2xl shadow-slate-200/80 ring-1 ring-slate-950/5"
                    >
                      <button
                        disabled={!singleSelectedApp}
                        onClick={() => {
                          if (!singleSelectedApp) return;
                          openNamespaceDetail(singleSelectedApp);
                          setAppBulkMenuOpen(false);
                        }}
                        className="flex w-full items-center justify-between gap-2 px-4 py-2.5 text-left text-xs font-bold text-slate-600 transition-colors hover:bg-slate-50 disabled:cursor-not-allowed disabled:bg-slate-50/70 disabled:text-slate-300"
                      >
                        <span className="flex items-center gap-2"><Eye size={14} className="text-indigo-500" />View Details</span>
                        {!singleSelectedApp && <em className="rounded bg-slate-100 px-1 py-0.5 text-[9px] not-italic text-slate-400">Single</em>}
                      </button>
                      {isRunStage && (
                        <>
                          <button
                            disabled={!configurationCatalogReady || !canManageSync || selectedRunApps.length !== 1 || selectedRunHasCleanupRunning || resourceCatalogLoading}
                            title="Edit DR configuration"
                            onClick={() => {
                              setAppBulkMenuOpen(false);
                              void modifyProtection();
                            }}
                            className="flex w-full items-center justify-between gap-2 px-4 py-2.5 text-left text-xs font-bold text-slate-600 transition-colors hover:bg-slate-50 disabled:cursor-not-allowed disabled:bg-slate-50/70 disabled:text-slate-300"
                          >
                            <span className="flex items-center gap-2"><Edit2 size={14} className="text-blue-500" />Edit DR configuration</span>
                            {selectedRunApps.length !== 1 && <em className="rounded bg-slate-100 px-1 py-0.5 text-[9px] not-italic text-slate-400">Single</em>}
                          </button>
                          <button
                            disabled={!canAbortTasks || !canForceAbort}
                            onClick={() => {
                              void openForceAbort();
                            }}
                            className="flex w-full items-center gap-2 px-4 py-2.5 text-left text-xs font-bold text-rose-600 transition-colors hover:bg-rose-50 disabled:cursor-not-allowed disabled:bg-slate-50/70 disabled:text-slate-300"
                          >
                            <AlertCircle size={14} />Force Abort
                          </button>
                          <button
                            disabled={!canExecuteDrill || !canCleanupDrill}
                            onClick={() => {
                              void openDrillCleanup();
                            }}
                            className="flex w-full items-center gap-2 px-4 py-2.5 text-left text-xs font-bold text-slate-600 transition-colors hover:bg-slate-50 disabled:cursor-not-allowed disabled:bg-slate-50/70 disabled:text-slate-300"
                          >
                            <Trash2 size={14} className="text-amber-500" />Cleanup Drill
                          </button>
                          <button
                            disabled={!canManageSync || !canDeleteBackups || selectedRunApps.length === 0 || selectedRunHasCleanupRunning || selectedRunHasActiveTasks}
                            onClick={() => {
                              setAppBulkMenuOpen(false);
                              setOperationConfirm('remove-config');
                            }}
                            className="flex w-full items-center gap-2 px-4 py-2.5 text-left text-xs font-bold text-rose-600 transition-colors hover:bg-rose-50 disabled:cursor-not-allowed disabled:bg-slate-50/70 disabled:text-slate-300"
                          >
                            <ShieldOff size={14} />Remove DR Configuration
                          </button>
                        </>
                      )}
                      <button
                        disabled={selectedNames.length === 0 || tags.length === 0}
                        onClick={() => {
                          setTagAction('attach');
                          setAppBulkMenuOpen(false);
                        }}
                        className="flex w-full items-center gap-2 px-4 py-2.5 text-left text-xs font-bold text-slate-600 transition-colors hover:bg-slate-50 disabled:cursor-not-allowed disabled:bg-slate-50/70 disabled:text-slate-300"
                      >
                        <Archive size={14} className="text-blue-500" />Attach Tag
                      </button>
                      <button
                        disabled={selectedAttachedTagIds.length === 0}
                        onClick={() => {
                          setTagAction('detach');
                          setAppBulkMenuOpen(false);
                        }}
                        className="flex w-full items-center gap-2 px-4 py-2.5 text-left text-xs font-bold text-slate-600 transition-colors hover:bg-slate-50 disabled:cursor-not-allowed disabled:bg-slate-50/70 disabled:text-slate-300"
                      >
                        <Archive size={14} className="text-amber-500" />Detach Tag
                      </button>
                    </motion.div>
                  </>
                )}
              </AnimatePresence>
            </div>
            </div>
            <ListToolbarControls
              query={query}
              setQuery={setQuery}
              queryField={queryField}
              setQueryField={setQueryField}
              queryFields={appQueryFields}
              tagPlacement="toolbar"
              tags={[
                ...tags.map(tag => ({ value: tag.id, label: tag.name, count: currentRows.filter(app => appHasTag(app, tag.id)).length })),
              ]}
              activeTags={activeTags}
              setActiveTags={setActiveTags}
              filters={appFilterChoices}
              activeFilters={activeFilters}
              setActiveFilters={setActiveFilters}
              columns={appColumns}
              visibleColumns={visibleAppColumns}
              setVisibleColumns={isRunStage ? setVisibleRunColumns : setVisibleConfigColumns}
              onRefresh={async () => {
                setSelectedSelectApps([]);
                setSelectedConfigApps([]);
                setSelectedRunApps([]);
                if (isRunStage) {
                  try {
                    await refreshPlatformData();
                    toast('Application list refreshed');
                  } catch {
                    toast('Failed to refresh application list');
                  }
                  return;
                }
                await refreshCurrentClusterInventory();
              }}
            />
          </div>
        </div>
        <HyperTable
          variant="page"
          density="comfortable"
          columns={isRunStage ? appRunTableColumns : appConfigTableColumns}
          data={currentRows}
          getRowId={row => row.name}
          getRowClassName={row => [
            selectedNames.includes(row.name) ? 'hbdr-dr-row-selected' : '',
            stage === 'select' && isDRUnsupported(row) ? 'hbdr-dr-row-unsupported' : '',
          ].filter(Boolean).join(' ')}
          selectedCount={selectedNames.length}
          emptyMessage={query ? 'No applications match the current search.'
            : stage === 'select' && apps.length === 0 && currentCluster?.connectionStatus !== 'online'
              ? 'Waiting for the cluster agent to connect and report namespaces.'
              : stage === 'select' && apps.length === 0 && currentCluster?.namespaces === 0
                ? 'Waiting for the first namespace inventory from the agent. This list updates automatically.'
                : 'No applications in the current stage. Switch to another stage to view data.'}
          className="hbdr-dr-main-table"
        />
      </div>

      <AnimatePresence>
        {operationConfirm && (
          <div className="fixed inset-0 z-[230] flex justify-end">
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              className="hbdr-filter-drawer-backdrop"
              onClick={() => setOperationConfirm(null)}
            />
            <motion.aside
              initial={{ opacity: 0, x: 32 }}
              animate={{ opacity: 1, x: 0 }}
              exit={{ opacity: 0, x: 32 }}
              transition={{ duration: 0.18, ease: 'easeOut' }}
              className="hbdr-filter-drawer"
              role="dialog"
              aria-modal="true"
              aria-labelledby="dr-operation-confirm-title"
            >
              <div className="hbdr-filter-drawer-head">
                <div>
                  <p className="text-[10px] font-semibold uppercase tracking-[0.12em] text-slate-500">{(operationConfirm === 'force-abort' && abortStarted) || (operationConfirm === 'cleanup-drill' && cleanupStarted) ? 'Operation progress' : 'Confirm operation'}</p>
                  <h3 id="dr-operation-confirm-title" className="mt-1 text-lg font-black text-slate-950">
                    {operationConfirm === 'force-abort' ? 'Force Abort Tasks' : operationConfirm === 'cleanup-drill' ? 'Cleanup Drill' : 'Remove DR Configuration'}
                  </h3>
                </div>
                <button type="button" onClick={() => setOperationConfirm(null)} aria-label="Close confirmation"><X size={18} /></button>
              </div>
              <div className="hbdr-filter-drawer-body">
                <div className={operationConfirm === 'remove-config' ? 'rounded-lg border border-rose-100 bg-rose-50 px-4 py-3 text-sm leading-6 text-rose-900' : 'hbdr-operation-description'}>
                  {operationConfirm === 'force-abort' && (
                    <p>Stop selected tasks. Completed changes will not be rolled back.</p>
                  )}
                  {operationConfirm === 'cleanup-drill' && (
                    <p>Delete selected drill namespaces. Source applications and restore points are retained.</p>
                  )}
                  {operationConfirm === 'remove-config' && (
                    <p>Scheduled sync, restore points (including retained points), this plan, and its object-storage data will be deleted. Cleanup is blocked while tasks are in progress. Existing drill or takeover workloads are not deleted.</p>
                  )}
                </div>
                {operationConfirm === 'force-abort' && (abortLoading ? <p role="status" className="mt-4 text-sm">Loading tasks…</p> : abortLoadError ? <div role="alert" className="mt-4 text-sm"><p>{abortLoadError}</p><button type="button" onClick={() => void openForceAbort()}>Retry</button></div> : <ForceAbortTaskList tasks={displayedAbortTasks} selected={abortSelectedIds} results={abortResults} submitting={abortSubmitting} describe={describeAbortTask} clusterName={id => clusters.find(cluster => cluster.id === id)?.name || id} onRefresh={refreshAbortProgress} onSelect={(id, checked) => setAbortSelectedIds(previous => checked ? [...previous, id] : previous.filter(value => value !== id))} />)}
                {operationConfirm === 'remove-config' && <p className="mt-4 text-xs font-semibold leading-5 text-slate-500">Clean up drill resources first if they are no longer required.</p>}
                {operationConfirm === 'cleanup-drill' && (drillCleanupLoading ? <p role="status" className="mt-4 text-sm">Loading drill resources…</p> : drillCleanupError ? <div role="alert" className="mt-4 text-sm"><p>{drillCleanupError}</p><button type="button" onClick={() => void openDrillCleanup()}>Retry</button></div> : <DrillCleanupTaskList candidates={cleanupCandidates} selected={drillCleanupSelected} results={drillCleanupResults} submitting={drillCleanupSubmitting} clusterName={id => clusters.find(cluster => cluster.id === id)?.name || id} onRefresh={refreshCleanupProgress} onSelect={(id, checked) => setDrillCleanupSelected(previous => checked ? [...previous, id] : previous.filter(value => value !== id))} />)}
                {operationConfirm === 'remove-config' && <label className="mt-4 flex items-start gap-2 text-sm"><input type="checkbox" checked={forceCleanup} onChange={event => setForceCleanup(event.target.checked)} /><span>Force cleanup<span className="mt-1 block text-xs text-slate-500">Remove configuration even if backup storage cannot be cleaned. Remote data may remain.</span></span></label>}
              </div>
              {operationConfirm !== 'remove-config' ? <TaskOperationActions mode={operationConfirm === 'force-abort' ? 'abort' : 'cleanup'} results={operationConfirm === 'force-abort' ? abortResults : drillCleanupResults} selectedCount={operationConfirm === 'force-abort' ? selectedAbortTasks.length : selectedCleanupCandidates.length} rowCount={operationConfirm === 'force-abort' ? displayedAbortTasks.length : cleanupCandidates.length} loading={operationConfirm === 'force-abort' ? abortLoading || Boolean(abortLoadError) : drillCleanupLoading || Boolean(drillCleanupError)} submitting={operationConfirm === 'force-abort' ? abortSubmitting : drillCleanupSubmitting} onSubmit={() => operationConfirm === 'force-abort' ? void forceAbort() : void cleanupDrillResources()} onRetry={() => operationConfirm === 'force-abort' ? void forceAbort(true) : void cleanupDrillResources(true)} onClose={() => setOperationConfirm(null)} onViewTasks={() => {
                const results = operationConfirm === 'force-abort' ? abortResults : drillCleanupResults;
                props.openTasks(Object.entries(results).map(([id, result]) => result.operationTask?.id || id));
                setOperationConfirm(null);
              }} /> : <div className="hbdr-filter-drawer-actions">
                <button type="button" onClick={() => setOperationConfirm(null)}>Cancel</button>
                <button
                  type="button"
                  disabled={selectedRunHasActiveTasks || selectedRunHasCleanupRunning}
                  className="!bg-rose-600 !text-white hover:!bg-rose-700 disabled:!bg-slate-100 disabled:!text-slate-400 disabled:cursor-not-allowed"
                  onClick={() => {
                    setOperationConfirm(null);
                    void deleteDrConfiguration();
                  }}
                >
                  {forceCleanup ? 'Force Cleanup' : 'Remove Configuration'}
                </button>
              </div>}
            </motion.aside>
          </div>
        )}
      </AnimatePresence>

      <NamespaceResourcesDrawer
        resourceDetail={resourceDetail} resourceDetailGroups={resourceDetailGroups}
        currentClusterId={currentClusterId} resourceRefreshKey={resourceRefreshKey}
        resourceRefreshStatus={resourceRefreshStatus}
        onClose={() => { setResourceRefreshStatus(null); setResourceDetail(null); }}
        onRefresh={refreshNamespaceResources}
      />

	  <AnimatePresence>
        {tagAction && (
          <div className="fixed inset-0 z-[230] flex items-center justify-center p-4">
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="absolute inset-0 bg-slate-900/45 backdrop-blur-sm" onClick={() => setTagAction(null)} />
            <motion.div initial={{ opacity: 0, y: 14, scale: 0.98 }} animate={{ opacity: 1, y: 0, scale: 1 }} exit={{ opacity: 0, y: 14, scale: 0.98 }} className="hbdr-tag-action-modal">
              <div className="hbdr-tag-action-head">
                <div>
                  <strong>{tagAction === 'attach' ? 'Attach Tag' : 'Detach Tag'}</strong>
                  <span>{selectedNames.length} selected application{selectedNames.length === 1 ? '' : 's'}</span>
                </div>
                <button type="button" onClick={() => setTagAction(null)} aria-label="Close"><X size={16} /></button>
              </div>
              <div className="hbdr-tag-action-list">
                {(tagAction === 'attach' ? tags : tags.filter(tag => selectedAttachedTagIds.includes(tag.id))).map(tag => (
                  <button key={tag.id} type="button" onClick={() => tagAction === 'attach' ? attachTagToSelected(tag.id) : detachTagFromSelected(tag.id)}>
                    <Archive size={15} />
                    <span>
                      <strong>{tag.name}</strong>
                      <em>{tagAction === 'attach' ? 'Available tag' : 'Attached tag'}</em>
                    </span>
                    <ChevronRight size={15} />
                  </button>
                ))}
                {(tagAction === 'attach' ? tags : tags.filter(tag => selectedAttachedTagIds.includes(tag.id))).length === 0 && (
                  <div className="hbdr-tag-action-empty">
                    <Archive size={24} />
                    <strong>No tags available</strong>
                    <span>{tagAction === 'attach' ? 'Create tags in Tag Management first.' : 'Selected applications do not have attached tags.'}</span>
                  </div>
                )}
              </div>
            </motion.div>
          </div>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {drSupportErrorDetail && (
          <ErrorDetailModalFrame title="DR Support Details" onClose={() => setDrSupportErrorDetail(null)}>
            <TaskErrorDetailBlock
              failure={drSupportFailureForApp(drSupportErrorDetail)}
              details={drSupportFailureDetailsForApp(drSupportErrorDetail)}
            />
          </ErrorDetailModalFrame>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {syncTaskDetail && (
          <div className="fixed inset-0 z-[230]">
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} onClick={() => setSyncTaskDetail(null)} className="absolute inset-0 bg-slate-900/15" />
            <motion.aside initial={{ opacity: 0, x: 34 }} animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0, x: 34 }} transition={{ duration: 0.18, ease: 'easeOut' }} className="hbdr-filter-drawer hbdr-dr-task-log-drawer" role="dialog" aria-modal="true" aria-labelledby="dr-config-error-title">
              <div className="hbdr-filter-drawer-head">
                <div><strong id="dr-config-error-title">{['storage-sync', 'schedule-sync'].includes(syncTaskDetail.task.type) ? 'DR Configuration Details' : syncTaskDetail.task.type === 'drill' ? 'Drill Details' : syncTaskDetail.task.type === 'takeover' ? 'Takeover Details' : syncTaskDetail.task.type === 'backup' ? 'Sync Details' : syncTaskDetail.task.type === 'protection-cleanup' ? 'DR Cleanup Details' : 'Task Details'}</strong><span>Plan: {unitNamespaces(syncTaskDetail.app).join(', ') || 'Unavailable'}</span></div>
                <button type="button" onClick={() => setSyncTaskDetail(null)} aria-label="Close task details"><X size={18} /></button>
              </div>
              <div className="hbdr-filter-drawer-body">
            {(() => {
              const events = drTaskEvents[syncTaskDetail.task.id] || [];
              const isConfiguration = ['storage-sync', 'schedule-sync'].includes(syncTaskDetail.task.type);
              const plan = isConfiguration ? protectionPlanForApp(syncTaskDetail.app) : undefined;
              const configurationStatus = drStatusForPlan(plan?.status);
              const configurationReady = isProtectionPlanReady(plan?.status);
              const configurationFailed = configurationStatus.tone === 'warn' && !configurationReady;
              const failure = syncTaskDetail.failure || taskFailureSummary(syncTaskDetail.task, events);
              const details = taskFailureDetails(syncTaskDetail.task, events);
              const showError = isFailedStatus(syncTaskDetail.task.status) || taskHasWarning(syncTaskDetail.task);
              const taskCluster = clusters.find(cluster => cluster.id === syncTaskDetail.task.clusterId);
              const progressStale = isActiveTaskStatus(syncTaskDetail.task.status) && progressIsStale(syncTaskDetail.task, taskCluster);
              return (
                <div className="hbdr-sync-detail">
                  <RecoveryTaskContext task={syncTaskDetail.task} point={liveRestorePoints.find(point => point.id === taskRestorePointId(syncTaskDetail.task) || point.backupTaskId === syncTaskDetail.task.id || Boolean(syncTaskDetail.task.payload?.veleroBackupName && point.veleroBackupName === syncTaskDetail.task.payload.veleroBackupName))} clusters={clusters} events={events} />
                  {taskDetailLoadError && <p className="hbdr-task-detail-empty" role="alert">Unable to refresh details. Showing the last available information.</p>}
                  {taskDetailLoading && events.length === 0 && <p className="hbdr-task-detail-empty" role="status">Loading task events…</p>}
                  {progressStale && <p className="hbdr-task-detail-empty" role="status">{progressFreshnessDetail(syncTaskDetail.task, taskCluster, '')}</p>}
                  <TaskProcessTimeline task={syncTaskDetail.task} events={events} progressStale={progressStale} onTaskChange={latest => {
                    setRefreshedDrTasks(previous => ({ ...previous, [latest.id]: preferTaskSnapshot(previous[latest.id], latest) }));
                    updateSyncTaskDetail(previous => previous?.task.id === latest.id ? { ...previous, task: preferTaskSnapshot(previous.task, latest) } : previous);
                  }} />
                  {showError && <TaskErrorDetailBlock failure={failure} details={details} />}
                  {isConfiguration ? (
                    <div
                      className={`hbdr-task-final-result${configurationFailed ? ' is-failed' : configurationStatus.tone === 'warn' ? ' is-warning' : configurationReady ? ' is-succeeded' : ' is-running'}`}
                      role="status"
                    >
                      <small>{configurationReady || configurationFailed ? 'Final result' : 'DR configuration status'}</small>
                      <strong>{configurationStatus.label}</strong>
                      <span>{configurationStatus.title}</span>
                    </div>
                  ) : <TaskFinalResult task={syncTaskDetail.task} events={events} />}
                </div>
              );
            })()}
              </div>
              <div className="hbdr-filter-drawer-actions">
                {(() => {
                  const plan = protectionPlanForApp(syncTaskDetail.app);
                  const retryable = ['storage-sync', 'schedule-sync'].includes(syncTaskDetail.task.type) && canRetryDrActivation(plan?.status);
                  return retryable ? (
                    <button type="button" onClick={() => {
                      const app = syncTaskDetail.app;
                      setSyncTaskDetail(null);
                      void retryDrActivation(app);
                    }}><RefreshCw size={14} />Retry DR configuration</button>
                  ) : null;
                })()}
                <button type="button" onClick={() => setSyncTaskDetail(null)}>Close</button>
              </div>
            </motion.aside>
          </div>
        )}
      </AnimatePresence>

      {restoreAction && <DialogModuleFrame module={RecoveryWizardModal} title="Recovery" onClose={() => setRestoreAction(null)}><AnimatePresence>
        {restoreAction && (
          <RecoveryWizardModal
            open
            mode={restoreAction.mode}
            app={restoreAction.app}
            profile={profileOf(restoreAction.app)}
            currentClusterName={currentCluster?.name || 'Current Cluster'}
            points={restorePointsForApp(restoreAction.app)}
            clusterOptions={clusters.map(cluster => ({
              id: cluster.id,
              name: cluster.name,
              region: cluster.region,
              version: cluster.version,
              isCurrent: currentCluster?.id === cluster.id,
              clusterType: cluster.clusterType,
              compatible: clustersAreDRCompatible(currentCluster?.clusterType, cluster.clusterType),
              storageClasses: cluster.storageClasses,
              apiResources: cluster.apiResources,
            }))}
            repositoryOptions={storage.map(repo => ({
              id: repo.id,
              name: repo.name,
              type: repo.type,
              endpoint: repo.endpoint,
              bucket: repo.bucket,
            }))}
            config={restoreAction.config}
            setConfig={updater => {
              setRestoreAction(prev => {
                if (!prev) return prev;
                const nextConfig = typeof updater === 'function' ? updater(prev.config) : updater;
                return { ...prev, config: nextConfig };
              });
            }}
            onClose={() => setRestoreAction(null)}
            onSubmit={confirmRestoreAction}
            submitting={recoverySubmitting}
			readinessBlockers={0}
            loadContents={restorePointId => getRestorePointContents<{ resources: BackupContentResource[]; truncated?: boolean }>(restorePointId)}
          />
        )}
      </AnimatePresence></DialogModuleFrame>}

      {protectWizardOpen && <DialogModuleFrame
        maxWidthClass={protectWizardMode === 'prepare' ? 'hbdr-prepare-loading-drawer' : undefined}
        module={protectWizardMode === 'modify' ? DrConfigurationModal : ProtectApplicationsWizard}
        title={protectWizardMode === 'prepare' ? 'Prepare backup' : protectWizardMode === 'modify' ? 'Edit DR configuration' : 'Protect applications'}
        onClose={() => setProtectWizardOpen(false)}
      >
        {protectWizardMode === 'modify'
          ? <DrConfigurationModal {...protectWizardProps} />
          : <ProtectApplicationsWizard {...protectWizardProps} preparing={protectWizardMode === 'prepare'} onResourcesChanged={refreshPlatformData} />}
      </DialogModuleFrame>}

      <AnimatePresence>
        {selectedDetailApp && <NamespaceDetailDrawer
          detail={namespaceDetail}
          catalog={{policies, liveRestorePoints, storage, currentCluster, drTaskEvents}}
          presentation={{drSupportMetaForApp, drSupportFailureForApp, drSupportFailureDetailsForApp,
            stageOf, protectionPlanForApp, drStatusMetaForApp, unitNamespaces, resourceSummaryTotal,
            planStorageSizeForApp, nextSyncLabelForApp}}
          onRestorePointAction={openRestorePointAction}
        />}
      </AnimatePresence>
    </>
  );
}

function progressIsStale(task: ApiTask, cluster?: Cluster): boolean {
 const last = Date.parse(String(task.payload?.lastStatusAt || task.startedAt || task.createdAt));
 return cluster?.connectionStatus === 'offline' || (Number.isFinite(last) && Date.now() - last > 90000);
}
function progressFreshnessDetail(task: ApiTask, cluster: Cluster | undefined, fallback: string): string {
 if (!progressIsStale(task, cluster)) return fallback;
 const last = String(task.payload?.lastStatusAt || task.startedAt || task.createdAt);
 const description = cluster?.connectionStatus === 'offline' ? 'Agent disconnected; showing last reported progress.' : 'Progress update delayed; task completion is not yet confirmed.';
 return `${fallback ? `${fallback} · ` : ''}${description} Last update: ${formatDateTime(last)}`;
}
