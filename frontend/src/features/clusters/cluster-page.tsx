import { isDRInternalNamespace } from '../applications/dr-namespace-visibility';
import ClusterRegistrationDrawer from './cluster-registration-drawer';
import { clusterNodeCounts, readClusterView, saveClusterView, type ClusterView } from './cluster-view';
import './cluster-view.css';
import ListToolbarControls, { matchesColumnFilterToken } from '../../components/list-toolbar-controls';
import { ChevronDown, LayoutGrid, List } from 'lucide-react';
import { createPortal } from 'react-dom';
import { useBusinessPermission } from '../../auth/business-access';
import { NodeResourceCell, NodeResourceRefresh } from './node-resource-cell';
import { nodeResource, type NodeResourceKind } from './node-resources';
import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { NodeCacheCell, NodeCacheRefresh, type NodeCacheReport } from './node-cache-usage';
import { listApplications } from '../../api/applications';
import { lazyWithUpgradeRecovery } from '../../app/lazy-page';
import { DialogModuleFrame, preloadDialog, useDialogPreload } from '../../app/dialog-module';
import { AlertTriangle, Check, CheckCircle2, ChevronRight, Cloud, CreditCard, Edit2, Eye, GitBranch, MoreVertical, Plus, PlusCircle, RefreshCw, Server, Settings2, Star, Trash2, Upload, X } from 'lucide-react';
import { AnimatePresence, motion } from 'motion/react';
import { ApiRequestError, apiGet, apiDelete, apiPatch, apiPost } from '../../api/client';
import { SearchBar } from '../../components/search-bar';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import ClusterActivityPanel from './cluster-activity-panel';
import { NodeCounts, Metric, getProtectedAppCount } from './cluster-presentation';
import type { Cluster, ClusterNamespaceRow, ClusterNodeRow, ClusterStorageClassRow } from './types';
import { ClusterRegistrationEmptyState } from './cluster-registration-empty-state';
import type { ApiProtectionPlan } from '../recovery/types';
import { buildDRTopology, type DRRelationship } from './dr-topology';
const ClusterCacheSettingsDrawer = lazyWithUpgradeRecovery(() => import('./cluster-cache-settings-drawer').then(module => ({ default: module.ClusterCacheSettingsDrawer })));
const ClusterSyncSettingsDrawer = lazyWithUpgradeRecovery(() => import('./cluster-sync-settings-drawer').then(module => ({ default: module.ClusterSyncSettingsDrawer })));
const BackupStorageClassesDrawer = lazyWithUpgradeRecovery(() => import('./backup-storage-classes-drawer').then(module => ({ default: module.BackupStorageClassesDrawer })));
const ClusterStorageValidationDrawer = lazyWithUpgradeRecovery(() => import('./cluster-storage-validation-drawer').then(module => ({ default: module.ClusterStorageValidationDrawer })));
const DRTopologyView = lazyWithUpgradeRecovery(() => import('./dr-topology-view'));
const clusterDialogModules = [ClusterCacheSettingsDrawer, ClusterSyncSettingsDrawer, ClusterStorageValidationDrawer, DRTopologyView];

type ApiList<T>={items:T[]};
type ClusterRegistrationType='native-kubernetes'|'huaweicloud-cce'|'openshift';
type ApiAgentToken={installCommand:string;prepareNodeCommand?:string;clusterType?:ClusterRegistrationType};
type ApiCluster={id:string;name:string};
type ApiTask={id:string;clusterId:string;type:string;status:string;progress:number;errorCode?:string;errorMessage?:string;payload?:Record<string,any>;createdAt?:string;completedAt?:string};
type ApiTaskEvent={id:string;taskId:string;level:string;reason:string;message:string;payload?:Record<string,any>;createdAt?:string};
type ApiUnregisterPrecheck={agentOnline:boolean;unregisterActive:boolean;activeTaskCount:number;restorePointCount:number;sourcePlanCount:number;targetPlanCount:number;objectStorageNeeded:boolean;allowed:boolean;blockers:string[]};
type ClusterTaskLog={task:ApiTask;events:ApiTaskEvent[];loading:boolean};
const listItems=<T,>(response:ApiList<T>)=>Array.isArray(response.items)?response.items:[];
const shortDigest=(digest?:string)=>{const cleaned=(digest||'').replace(/^sha256:/,'');return cleaned.length>12?cleaned.slice(0,12):cleaned};
const formatAge=(seconds?:number)=>!seconds&&seconds!==0?'-':seconds<60?`${seconds}s`:seconds<3600?`${Math.floor(seconds/60)}m`:seconds<86400?`${Math.floor(seconds/3600)}h`:`${Math.floor(seconds/86400)}d`;
const formatLastSeen=(value?:string)=>{if(!value)return'unknown';const timestamp=new Date(value).getTime();if(!Number.isFinite(timestamp))return'unknown';const seconds=Math.max(0,Math.floor((Date.now()-timestamp)/1000));return seconds<60?`${seconds}s ago`:seconds<3600?`${Math.floor(seconds/60)}m ago`:seconds<86400?`${Math.floor(seconds/3600)}h ago`:`${Math.floor(seconds/86400)}d ago`};
const normalizeNodeStatus=(status?:string)=>{const value=(status||'').trim();return value||'Unknown'};
const formatPercent=(value:number)=>Number.isFinite(value)?Math.max(0,Math.min(100,value)).toFixed(2):'0.00';
const taskStatusLabel=(status?:string)=>status==='succeeded'?'Succeeded':status==='failed'?'Failed':['running','accepted','dispatched','queued'].includes(status||'')?'Running':status||'Unknown';
const clusterTypePresentation=(clusterType?:string)=>{
  switch(clusterType){
    case'openshift':return{label:'OpenShift',textClassName:'text-red-700'};
    case'huaweicloud-cce':return{label:'Huawei Cloud CCE',textClassName:'text-cyan-700'};
    default:return{label:'Native Kubernetes',textClassName:'text-blue-700'};
  }
};
const unregisterFailure=(task:ApiTask|null,events:ApiTaskEvent[])=>{
  const event=[...events].reverse().find(item=>item.level==='error'||item.reason?.includes('FAILED'));
  const raw=String(event?.payload?.error||event?.message||task?.errorMessage||'Cluster-side cleanup failed without a detailed agent response.');
  const code=String(event?.reason||task?.errorCode||'UNREGISTER_FAILED');
  const namespace=String(event?.payload?.namespace||task?.payload?.namespace||'');
  const advice=/forbidden|cannot list|cannot delete/i.test(raw)
    ? 'The agent RBAC is incomplete or belongs to another HyperCDR edition. Repair this edition’s scoped RBAC, then retry normal unregister.'
    : /offline|not connected|connection/i.test(raw)
      ? 'Confirm the comm-agent is online and can reach the platform WebSocket endpoint, then retry.'
      : /timeout|timed out|deadline/i.test(raw)
        ? 'The Kubernetes API or etcd did not answer in time. Check control-plane health and retry after it is stable.'
        : /bucket|object storage|repository/i.test(raw)
          ? 'Check object-storage credentials, bucket access, and the cluster prefix before retrying.'
          : 'Review the agent and platform logs with the task ID, correct the reported cause, then retry normal unregister.';
  return {code,raw,namespace,advice};
};
const agentReadiness=(cluster:Cluster)=>cluster.connectionStatus!=='online'?{label:'Offline',className:'text-slate-500'}:cluster.status==='healthy'?{label:'Ready',className:'text-emerald-600'}:cluster.status==='syncing'?{label:'Syncing',className:'text-blue-600'}:{label:'Degraded',className:'text-amber-600'};
const copyTextToClipboard=async(text:string,textarea?:HTMLTextAreaElement|null)=>{try{await navigator.clipboard.writeText(text);return true}catch{if(!textarea)return false;textarea.focus();textarea.select();return document.execCommand('copy')}};
const selectCommandText=(element:HTMLElement)=>{const selection=window.getSelection();if(!selection)return;const range=document.createRange();range.selectNodeContents(element);selection.removeAllRanges();selection.addRange(range)};

function RegistrationStep({number,title,description,children}:{number:number;title:string;description:string;children?:React.ReactNode}) {
  return <section className="flex gap-3.5">
    <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-blue-600 text-xs font-bold text-white shadow-sm shadow-blue-200">{number}</div>
    <div className="min-w-0 flex-1 pb-1">
      <h3 className="text-sm font-bold leading-7 text-slate-900">{title}</h3>
      <p className="mt-0.5 text-xs leading-5 text-slate-500">{description}</p>
      {children && <div className="mt-3">{children}</div>}
    </div>
  </section>;
}

export default function ClusterPage(props: {
  clusters: Cluster[];
  loading: boolean;
  protectionPlans: ApiProtectionPlan[];
  onLoadTopology: () => Promise<void>;
  canUpgrade: boolean;
  defaultClusterId: string | null;
  clusterMenuId: string | null;
  setClusterMenuId: (id: string | null) => void;
  setSelectedCluster: (cluster: Cluster) => void;
  setDefaultCluster: (cluster: Cluster, event?: React.MouseEvent) => void;
  unregisterCluster: (cluster: Cluster, event?: React.MouseEvent, deleteBackupData?: boolean) => Promise<ApiTask>;
  onRenameCluster: (clusterId: string, name: string) => void;
  onUpgradeCluster: (clusterId: string) => Promise<ApiTask>;
  onUpgradeVelero: (clusterId: string) => Promise<ApiTask>;
  onRegisterCluster: (cluster: Cluster) => void;
  onRefreshRegistration: () => Promise<Cluster[]>;
  clusterTaskLogs: Record<string, ClusterTaskLog[]>;
  getAgentTokenForRegistration: (clusterType?: ClusterRegistrationType) => Promise<ApiAgentToken>;
  prefetchAgentToken: () => Promise<ApiAgentToken | null> | null;
  openDashboard: () => void;
  registrationAllowed?: boolean;
  openLicenseManagement?: () => void;
  toast: (msg: string) => void;
}) {
  const { clusters, loading, protectionPlans, onLoadTopology, canUpgrade, defaultClusterId, clusterMenuId, setClusterMenuId, setSelectedCluster, setDefaultCluster, unregisterCluster, onRenameCluster, onUpgradeCluster, onUpgradeVelero, onRegisterCluster, onRefreshRegistration, clusterTaskLogs, getAgentTokenForRegistration, prefetchAgentToken, openDashboard, registrationAllowed = true, openLicenseManagement, toast } = props;
  const clusterOrderRef = useRef(new Map<string, number>());
  const clusterOrderInitializedRef = useRef(false);
  if (!clusterOrderInitializedRef.current && clusters.length > 0) {
    const initialOrder = [...clusters].sort((a, b) => {
      const defaultRank = Number(Boolean(b.isDefault || b.id === defaultClusterId)) - Number(Boolean(a.isDefault || a.id === defaultClusterId));
      if (defaultRank) return defaultRank;
      const protectedRank = Number(Boolean(b.protected)) - Number(Boolean(a.protected));
      if (protectedRank) return protectedRank;
      const aTime = Date.parse(a.registeredAt || '');
      const bTime = Date.parse(b.registeredAt || '');
      if (Number.isFinite(aTime) && Number.isFinite(bTime) && aTime !== bTime) return aTime - bTime;
      return a.name.localeCompare(b.name);
    });
    initialOrder.forEach((cluster, index) => clusterOrderRef.current.set(cluster.id, index));
    clusterOrderInitializedRef.current = true;
  }
  const [registerOpen, setRegisterOpen] = useState(false);
  const [clusterView, setClusterView] = useState<ClusterView>(() => readClusterView(window.localStorage));
  const [clusterQuery, setClusterQuery] = useState('');
  const [menuPosition, setMenuPosition] = useState({ top: 0, right: 0 });
  const [selectedClusterIds, setSelectedClusterIds] = useState<string[]>([]);
  const [queryField, setQueryField] = useState('name');
  const [activeTags, setActiveTags] = useState<string[]>([]);
  const [activeFilters, setActiveFilters] = useState<string[]>([]);
  const [visibleColumns, setVisibleColumns] = useState(['name', 'default', 'type', 'kubernetes', 'connectionState', 'connection', 'roles', 'nodes', 'namespaces', 'protected', 'agent', 'velero', 'lastSeen', 'unregister']);
  const changeClusterView = (view: ClusterView) => {
    setClusterView(view);
    saveClusterView(window.localStorage, view);
    setClusterMenuId(null);
  };
  const canManageCluster = useBusinessPermission('cluster.manage');
  const canUnregisterCluster = useBusinessPermission('cluster.unregister');
  const canDeleteBackupData = useBusinessPermission('backup.delete');
  useDialogPreload(clusterDialogModules);
  const [cacheCluster, setCacheCluster] = useState<Cluster | null>(null);
  const [syncCluster, setSyncCluster] = useState<Cluster | null>(null);
  const [validationCluster, setValidationCluster] = useState<Cluster | null>(null);
  const [licenseGuideOpen, setLicenseGuideOpen] = useState(false);
  const [upgradeTarget, setUpgradeTarget] = useState<Cluster | null>(null);
  const [veleroUpgradeTarget, setVeleroUpgradeTarget] = useState<Cluster | null>(null);
  const [unregisterTarget, setUnregisterTarget] = useState<Cluster | null>(null);
  const [forceRemoveEnabled, setForceRemoveEnabled] = useState(false);
  const [forceRemoveConfirmation, setForceRemoveConfirmation] = useState('');
  const [unregisterPrecheck, setUnregisterPrecheck] = useState<ApiUnregisterPrecheck | null>(null);
  const [unregisterPrecheckLoading, setUnregisterPrecheckLoading] = useState(false);
  const [unregisterPrecheckError, setUnregisterPrecheckError] = useState('');
  const unregisterPrecheckRequest = useRef(0);
  useEffect(() => () => { unregisterPrecheckRequest.current++; }, []);
  const [deleteBackupData, setDeleteBackupData] = useState(false);
  const [renameTarget, setRenameTarget] = useState<Cluster | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [renaming, setRenaming] = useState(false);
  const [unregistering, setUnregistering] = useState(false);
  const [unregisterSubmitError, setUnregisterSubmitError] = useState('');
  const [upgradeSubmitting, setUpgradeSubmitting] = useState(false);
  const [veleroUpgradeSubmitting, setVeleroUpgradeSubmitting] = useState(false);
  const [highlightedTaskId, setHighlightedTaskId] = useState<string | null>(null);
  const [unregisterTaskId, setUnregisterTaskId] = useState<string | null>(null);
  const [unregisterTask, setUnregisterTask] = useState<ApiTask | null>(null);
  const [unregisterEvents, setUnregisterEvents] = useState<ApiTaskEvent[]>([]);
  const [backupStorageCluster, setBackupStorageCluster] = useState<{ cluster: Cluster; namespaces: string[] } | null>(null);
  const [clusterResourceDetail, setClusterResourceDetail] = useState<{ cluster: Cluster; type: 'overview' | 'namespaces' | 'nodes' | 'protection' } | null>(null);
  const [nodeCacheReport, setNodeCacheReport] = useState<NodeCacheReport>();
  const [nodeCacheOffline, setNodeCacheOffline] = useState(false);
  const [namespaceDetails, setNamespaceDetails] = useState<{ clusterId: string; rows: ClusterNamespaceRow[]; loading: boolean; error: string }>();
  const detailBodyRef = useRef<HTMLDivElement>(null);
  const detailSection = clusterResourceDetail?.type;
  const detailCluster = clusterResourceDetail?.cluster;
  const detailClusterId = detailCluster?.id;
  const detailClusterType = detailCluster?.clusterType;
  useEffect(() => {
    if (!detailClusterId) return;
    let cancelled = false;
    setNamespaceDetails({ clusterId: detailClusterId, rows: [], loading: true, error: '' });
    void listApplications(false, detailClusterId).then(response => {
      if (cancelled) return;
      const rows = listItems(response).filter(app => app.clusterId === detailClusterId && !isDRInternalNamespace(app, [], { id: detailClusterId, clusterType: detailClusterType }))
        .sort((first, second) => first.namespace.localeCompare(second.namespace))
        .map(app => ({ name: app.namespace, status: app.status || 'Unknown', age: formatAge(app.resourceSummary?.ageSeconds) }));
      setNamespaceDetails({ clusterId: detailClusterId, rows, loading: false, error: '' });
    }).catch(() => {
      if (!cancelled) setNamespaceDetails({ clusterId: detailClusterId, rows: [], loading: false, error: 'Unable to load namespace details. Reopen this panel to retry.' });
    });
    return () => { cancelled = true; };
  }, [detailClusterId, detailClusterType]);
  const protectionDetailsLoading = detailSection === 'protection' && (namespaceDetails?.clusterId !== detailClusterId || namespaceDetails?.loading);
  useLayoutEffect(() => {
    const body = detailBodyRef.current;
    if (!body || !detailSection) return;
    const section = body.querySelector<HTMLElement>(`[data-detail-section="${detailSection}"]`);
    if (!section) return;
    body.scrollTop = detailSection === 'overview'
      ? 0
      : body.scrollTop + section.getBoundingClientRect().top - body.getBoundingClientRect().top;
  }, [detailClusterId, detailSection, protectionDetailsLoading]);
  const [actionCopied, setActionCopied] = useState(false);
  const [topologyOpen, setTopologyOpen] = useState(false);
  const [topologyLoading, setTopologyLoading] = useState(false);
  const [topologyLoadError, setTopologyLoadError] = useState('');
  const [selectedRelationshipId, setSelectedRelationshipId] = useState<string | null>(null);
  const [selectedTopologyClusterId, setSelectedTopologyClusterId] = useState<string | null>(null);
  const topology = useMemo(() => buildDRTopology(clusters, protectionPlans), [clusters, protectionPlans]);
  const selectRelationship = (relationship: DRRelationship) => { setSelectedRelationshipId(relationship.id); setSelectedTopologyClusterId(null); };
  const openTopology = async () => {
    setSelectedRelationshipId(null);
    setSelectedTopologyClusterId(null);
    setTopologyLoadError('');
    setTopologyOpen(true);
    setTopologyLoading(true);
    try {
      await onLoadTopology();
    } catch (error) {
      setTopologyLoadError(error instanceof Error ? error.message : 'Unable to load DR topology.');
    } finally {
      setTopologyLoading(false);
    }
  };
  const actionCommandRef = useRef<HTMLTextAreaElement | null>(null);
  const namespaceRowsForCluster = (cluster: Cluster): ClusterNamespaceRow[] => cluster.apps.filter(app => !isDRInternalNamespace(app, [], cluster))
    .sort((a, b) => a.namespace.localeCompare(b.namespace))
    .map(app => ({
      name: app.namespace,
      status: app.namespaceStatus || app.status || 'Unknown',
      age: formatAge(app.resourceSummary?.ageSeconds),
    }));
  const nodeRowsForCluster = (cluster: Cluster) => {
    const details = cluster.nodeDetails || [];
    return [...details]
      .sort((a, b) => a.name.localeCompare(b.name))
      .map(node => ({
        capacity: node.capacity,
        resourceUsage: node.resourceUsage,
        name: node.name,
        status: normalizeNodeStatus(node.status),
        roles: node.roles || '<none>',
        age: formatAge(node.ageSeconds),
      version: node.kubeletVersion || '-',
    }));
  };
  const storageClassRowsForCluster = (cluster: Cluster): ClusterStorageClassRow[] => [...(cluster.storageClasses || [])]
    .sort((a, b) => {
      if (Boolean(a.default) !== Boolean(b.default)) return a.default ? -1 : 1;
      return a.name.localeCompare(b.name);
    })
    .map(storageClass => ({
      name: `${storageClass.name}${storageClass.default ? ' (default)' : ''}`,
      provisioner: storageClass.provisioner || '-',
      reclaimPolicy: storageClass.reclaimPolicy || '-',
      volumeBindingMode: storageClass.volumeBindingMode || '-',
      allowVolumeExpansion: storageClass.allowVolumeExpansion || 'false',
      age: formatAge(storageClass.ageSeconds),
    }));
  const namespaceColumns = useMemo<HyperTableColumn<ClusterNamespaceRow>[]>(() => [
    {
      accessorKey: 'name',
      header: 'NAME',
      size: 260,
      minSize: 150,
      maxSize: 560,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'primary', title: row => row.name },
    },
    {
      accessorKey: 'status',
      header: 'STATUS',
      size: 112,
      minSize: 92,
      maxSize: 220,
      cell: info => <span className="hbdr-cluster-status-pill">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'status', title: row => row.status },
    },
    {
      accessorKey: 'age',
      header: 'AGE',
      size: 76,
      minSize: 64,
      maxSize: 160,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.age },
    },
  ], []);
  const nodeColumns = useMemo<HyperTableColumn<ClusterNodeRow>[]>(() => [
    {
      accessorKey: 'name',
      header: 'NAME',
      size: 160,
      minSize: 120,
      maxSize: 320,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'primary', title: row => row.name },
    },
    {
      accessorKey: 'status',
      header: 'STATUS',
      size: 110,
      minSize: 92,
      maxSize: 180,
      cell: info => <span className="hbdr-cluster-status-pill">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'status', title: row => row.status },
    },
    ...(['cpu', 'memory', 'storage'] as NodeResourceKind[]).map(kind => ({
      id: `${kind}Resources`,
      header: kind === 'cpu' ? 'CPU' : kind === 'memory' ? 'MEMORY' : 'LOCAL STORAGE',
      size: kind === 'cpu' ? 160 : 185,
      minSize: 155,
      accessorFn: (row: ClusterNodeRow) => nodeResource(kind, row.capacity, row.resourceUsage).percent,
      sortUndefined: 'last' as const,
      cell: (info: { row: { original: ClusterNodeRow } }) => <NodeResourceCell kind={kind} node={info.row.original} offline={nodeCacheOffline} />,
    })),
    {
      accessorKey: 'roles',
      header: 'ROLES',
      size: 160,
      minSize: 110,
      maxSize: 320,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.roles },
    },
    ...(['index', 'drill'] as const).map(kind => ({
      id: `${kind}Cache`,
      header: kind === 'index' ? 'INDEX CACHE' : 'DRILL DATA CACHE',
      size: 260,
      minSize: 210,
      cell: (info: { row: { original: ClusterNodeRow } }) => <NodeCacheCell label={kind === 'index' ? 'Index cache' : 'Drill data cache'} cache={nodeCacheReport?.nodes?.find(node => node.name === info.row.original.name)?.[kind]} stale={nodeCacheOffline || nodeCacheReport?.phase === 'failed'} />,
    })),
    {
      accessorKey: 'age',
      header: 'AGE',
      size: 76,
      minSize: 64,
      maxSize: 160,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.age },
    },
    {
      accessorKey: 'version',
      header: 'VERSION',
      size: 132,
      minSize: 108,
      maxSize: 220,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.version },
    },
  ], [nodeCacheReport, nodeCacheOffline]);
  const storageClassColumns = useMemo<HyperTableColumn<ClusterStorageClassRow>[]>(() => [
    {
      accessorKey: 'name',
      header: 'NAME',
      size: 210,
      minSize: 150,
      maxSize: 420,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'primary', title: row => row.name },
    },
    {
      accessorKey: 'provisioner',
      header: 'PROVISIONER',
      size: 230,
      minSize: 160,
      maxSize: 460,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'code', title: row => row.provisioner },
    },
    {
      accessorKey: 'reclaimPolicy',
      header: 'RECLAIMPOLICY',
      size: 128,
      minSize: 112,
      maxSize: 220,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.reclaimPolicy },
    },
    {
      accessorKey: 'volumeBindingMode',
      header: 'VOLUMEBINDINGMODE',
      size: 190,
      minSize: 150,
      maxSize: 320,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.volumeBindingMode },
    },
    {
      accessorKey: 'allowVolumeExpansion',
      header: 'ALLOWVOLUMEEXPANSION',
      size: 190,
      minSize: 150,
      maxSize: 320,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.allowVolumeExpansion },
    },
    {
      accessorKey: 'age',
      header: 'AGE',
      size: 76,
      minSize: 64,
      maxSize: 160,
      cell: info => <span className="hbdr-hyper-table-text">{String(info.getValue() || '-')}</span>,
      meta: { kind: 'secondary', title: row => row.age },
    },
  ], []);
  useEffect(() => {
    if (!clusterMenuId) return;
    const closeMenu = (event: MouseEvent) => {
      const target = event.target as HTMLElement | null;
      if (target?.closest('[data-cluster-menu-root]')) return;
      setClusterMenuId(null);
    };
    window.addEventListener('click', closeMenu, true);
    return () => window.removeEventListener('click', closeMenu, true);
  }, [clusterMenuId, setClusterMenuId]);

  const openRegister = () => {
    if (!registrationAllowed) { setLicenseGuideOpen(true); return; }
    setRegisterOpen(true);
  };

  const openUpgrade = (cluster: Cluster, event: React.MouseEvent) => {
    event.stopPropagation();
    setActionCopied(false);
    setUpgradeTarget(cluster);
  };

  const closeUpgrade = () => {
    setUpgradeTarget(null);
    setActionCopied(false);
  };

  const openVeleroUpgrade = (cluster: Cluster, event: React.MouseEvent) => {
    event.stopPropagation();
    setVeleroUpgradeTarget(cluster);
  };

  const closeVeleroUpgrade = () => {
    if (veleroUpgradeSubmitting) return;
    setVeleroUpgradeTarget(null);
  };

  const loadUnregisterPrecheck = (clusterId: string) => {
    const request = ++unregisterPrecheckRequest.current;
    setUnregisterPrecheck(null);
    setUnregisterPrecheckError('');
    setDeleteBackupData(false);
    setUnregisterPrecheckLoading(true);
    void apiGet<ApiUnregisterPrecheck>(`/api/v1/clusters/${clusterId}/unregister/precheck`)
      .then(result => {
        if (request === unregisterPrecheckRequest.current) setUnregisterPrecheck(result);
      })
      .catch(() => {
        if (request === unregisterPrecheckRequest.current) setUnregisterPrecheckError('Could not check unregister readiness. Please retry.');
      })
      .finally(() => {
        if (request === unregisterPrecheckRequest.current) setUnregisterPrecheckLoading(false);
      });
  };

  const openUnregister = (cluster: Cluster, event: React.MouseEvent) => {
    event.stopPropagation();
    setClusterMenuId(null);
    setActionCopied(false);
    setForceRemoveEnabled(false);
    setForceRemoveConfirmation('');
    setDeleteBackupData(false);
    setUnregisterSubmitError('');
    setUnregisterTarget(cluster);
    loadUnregisterPrecheck(cluster.id);
  };

  const openRename = (cluster: Cluster, event: React.MouseEvent) => {
    event.stopPropagation();
    setClusterMenuId(null);
    setRenameValue(cluster.name === 'unknown-cluster' ? '' : cluster.name);
    setRenameTarget(cluster);
  };

  const closeRename = () => {
    setRenameTarget(null);
    setRenameValue('');
    setRenaming(false);
  };

  const closeUnregister = () => {
    if (unregistering) return;
    unregisterPrecheckRequest.current++;
    setUnregisterPrecheckLoading(false);
    setUnregisterPrecheckError('');
    setUnregisterTarget(null);
    setForceRemoveEnabled(false);
    setForceRemoveConfirmation('');
    setDeleteBackupData(false);
    setUnregisterPrecheck(null);
    setUnregisterSubmitError('');
    setUnregisterTaskId(null);
    setUnregisterTask(null);
    setUnregisterEvents([]);
    setActionCopied(false);
  };

  const copyActionCommand = async (command: string) => {
    if (await copyTextToClipboard(command, actionCommandRef.current)) {
      setActionCopied(true);
      toast('Command copied');
      window.setTimeout(() => setActionCopied(false), 1800);
    } else {
      actionCommandRef.current?.focus();
      actionCommandRef.current?.select();
      toast('Clipboard is unavailable. The command is selected; press Ctrl+C to copy it.');
    }
  };

  useEffect(() => {
    if (!unregisterTaskId) return;
    let cancelled = false;
    const loadTask = async () => {
      try {
        const [taskRes, eventRes] = await Promise.all([
          apiGet<ApiList<ApiTask>>('/api/v1/tasks?types=unregister'),
          apiGet<ApiList<ApiTaskEvent>>(`/api/v1/tasks/${unregisterTaskId}/events`),
        ]);
        if (cancelled) return;
        const task = listItems(taskRes).find(item => item.id === unregisterTaskId) || null;
        setUnregisterTask(task);
        setUnregisterEvents(listItems(eventRes));
        if (task?.status === 'succeeded') {
          toast('Cluster unregister completed');
          void onRefreshRegistration();
          setUnregisterTaskId(null);
        }
        if (task?.status === 'failed') {
          const failure=unregisterFailure(task,listItems(eventRes));
          toast(`Cluster unregister failed: ${failure.raw}`);
          setUnregisterTaskId(null);
        }
      } catch {
        if (!cancelled) toast('Failed to refresh unregister task status');
      }
    };
    loadTask();
    const timer = window.setInterval(loadTask, 2000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [unregisterTaskId, onRefreshRegistration, toast]);

  const finishUpgradeCluster = async () => {
    if (!upgradeTarget) return;
    setUpgradeSubmitting(true);
    try {
      const task = await onUpgradeCluster(upgradeTarget.id);
      setHighlightedTaskId(task.id);
      toast(`${upgradeTarget.name} agent upgrade submitted`);
      closeUpgrade();
    } catch (error) {
      toast(error instanceof Error ? error.message : 'Agent upgrade failed to submit');
    } finally {
      setUpgradeSubmitting(false);
    }
  };

  const finishVeleroUpgrade = async () => {
    if (!veleroUpgradeTarget) return;
    setVeleroUpgradeSubmitting(true);
    try {
      const task = await onUpgradeVelero(veleroUpgradeTarget.id);
      setHighlightedTaskId(task.id);
      toast(`${veleroUpgradeTarget.name} Velero upgrade task created`);
      setVeleroUpgradeTarget(null);
    } catch (error) {
      toast(error instanceof Error ? error.message : 'Velero upgrade failed to submit');
    } finally {
      setVeleroUpgradeSubmitting(false);
    }
  };

  const finishUnregisterCluster = async () => {
    if (!unregisterTarget || (forceRemoveEnabled && forceRemoveConfirmation.trim() !== 'Yes')) return;
    setUnregistering(true);
    setUnregisterSubmitError('');
    if (forceRemoveEnabled) {
      const target = unregisterTarget;
      try {
        const result = await apiPost<{ warning?: string }>(`/api/v1/clusters/${target.id}/force-cleanup`, {
          reason: 'force remove requested from unregister dialog',
        });
        setUnregisterTarget(null);
        setForceRemoveEnabled(false);
        setForceRemoveConfirmation('');
        toast(result.warning || `${target.name} force remove completed`);
        await onRefreshRegistration();
      } catch (error) {
        toast(`Force remove failed: ${error instanceof Error ? error.message : 'unknown error'}`);
      } finally {
        setUnregistering(false);
      }
      return;
    }
    try {
      const task = await unregisterCluster(unregisterTarget, undefined, deleteBackupData);
      setUnregisterTaskId(task.id);
      setUnregisterTask(task);
      setUnregisterEvents([]);
      setUnregisterTarget(null);
      toast('Unregister task created. Track progress in Recent Tasks.');
    } catch (error) {
      const detail = error instanceof ApiRequestError
        ? `${error.message} (${error.code}, HTTP ${error.status}${error.requestId ? `, request ${error.requestId}` : ''})`
        : error instanceof Error ? error.message : 'Unknown request failure';
      setUnregisterSubmitError(detail);
      toast(`Unregister failed: ${detail}`);
    } finally {
      setUnregistering(false);
    }
  };

  const finishRenameCluster = async () => {
    if (!renameTarget) return;
    const target = renameTarget;
    const previousName = target.name;
    const nextName = renameValue.trim();
    if (!nextName) {
      toast('Cluster name is required');
      return;
    }
    if (nextName === previousName) {
      closeRename();
      return;
    }
    setRenaming(true);
    onRenameCluster(target.id, nextName);
    closeRename();
    try {
      const updated = await apiPatch<ApiCluster>(`/api/v1/clusters/${target.id}`, { name: nextName });
      onRenameCluster(target.id, updated.name || nextName);
      void onRefreshRegistration().catch(() => {
        toast('Cluster name updated, but refresh failed');
      });
      toast('Cluster name updated');
    } catch (err) {
      onRenameCluster(target.id, previousName);
      toast(`Failed to update cluster name: ${err instanceof Error ? err.message : 'unknown error'}`);
    }
  };

  const renderRenameEditor = (inList = false) => (
    <div className={inList ? "flex min-w-0 items-center gap-1" : "mb-1 flex min-w-0 items-center gap-1.5 pr-10"}>
      <input
        value={renameValue}
        onChange={event => setRenameValue(event.target.value)}
        onClick={event => event.stopPropagation()}
        onKeyDown={event => {
          if (event.key === 'Enter') {
            event.preventDefault();
            finishRenameCluster();
          }
          if (event.key === 'Escape') {
            event.preventDefault();
            closeRename();
          }
        }}
        autoFocus
        placeholder="source-cluster-01"
        className={`h-8 min-w-0 flex-1 rounded border border-blue-200 bg-white px-2 text-slate-900 outline-none focus:border-blue-500 ${inList ? "text-xs" : "text-[1rem] font-extrabold tracking-tight"}`}
        aria-label="Cluster display name"
      />
      <button type="button" disabled={renaming} onClick={(event) => { event.stopPropagation(); finishRenameCluster(); }} className="flex h-8 w-8 shrink-0 items-center justify-center rounded bg-blue-600 text-white transition-colors hover:bg-blue-700 disabled:cursor-wait disabled:bg-blue-300" aria-label="Save cluster name">
        <Check size={14} />
      </button>
      <button type="button" disabled={renaming} onClick={(event) => { event.stopPropagation(); closeRename(); }} className="flex h-8 w-8 shrink-0 items-center justify-center rounded border border-slate-200 text-slate-400 transition-colors hover:bg-slate-50 hover:text-slate-600 disabled:cursor-wait disabled:opacity-60" aria-label="Cancel cluster name edit">
        <X size={14} />
      </button>
    </div>
  );

  const renderClusterMenu = (cluster: Cluster, inList = false) => (
              <div className={inList ? 'hc-cluster-list-menu' : 'absolute right-5 top-5 z-20'} data-cluster-menu-root>
                <button onClick={(event) => { event.stopPropagation(); const bounds = event.currentTarget.getBoundingClientRect(); setMenuPosition({ top: Math.min(bounds.bottom + 4, window.innerHeight - 230), right: Math.max(8, window.innerWidth - bounds.right) }); setClusterMenuId(clusterMenuId === cluster.id ? null : cluster.id); }} className={inList ? 'hbdr-dr-more' : 'cluster-card-action-button flex h-8 w-8 items-center justify-center rounded-lg text-slate-400 transition-colors hover:bg-slate-100 hover:text-slate-700'} aria-label={inList ? 'More cluster actions' : `Actions for ${cluster.name}`} aria-expanded={clusterMenuId === cluster.id}>
                  {inList ? <>More <ChevronDown size={15} /></> : <MoreVertical size={17} />}
                </button>
                  {clusterMenuId === cluster.id && (
                    createPortal(<>
                      <div className="fixed inset-0 z-30" onClick={(event) => { event.stopPropagation(); setClusterMenuId(null); }} />
                      <motion.div data-cluster-menu-root initial={{ opacity: 0, scale: 0.96, y: 8 }} animate={{ opacity: 1, scale: 1, y: 0 }} exit={{ opacity: 0, scale: 0.96, y: 8 }} style={{ position: 'fixed', top: menuPosition.top, right: menuPosition.right, zIndex: 100 }} className="cluster-card-action-menu w-44 rounded-xl border border-slate-100 bg-white py-2 shadow-2xl shadow-slate-200/70 ring-1 ring-slate-950/5" onClick={(event) => event.stopPropagation()}>
                        <button onClick={(event) => { event.stopPropagation(); setClusterMenuId(null); setClusterResourceDetail({ cluster, type: 'overview' }); }} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-slate-600 hover:bg-slate-50"><Eye size={15} />View Detail</button>
                        {inList && <button onClick={() => { setClusterMenuId(null); setSelectedCluster(cluster); openDashboard(); }} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-slate-600 hover:bg-slate-50"><ChevronRight size={15} />DR Workspace</button>}
                        {inList && <button disabled={!canManageCluster} onClick={event => { openRename(cluster, event); }} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-slate-600 hover:bg-slate-50"><Edit2 size={15} />Rename</button>}
                        {inList && !(cluster.isDefault || cluster.id === defaultClusterId) && <button disabled={!canManageCluster} onClick={event => { setClusterMenuId(null); setDefaultCluster(cluster, event); toast('Default cluster set'); }} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-slate-600 hover:bg-slate-50"><Star size={15} />Set as default</button>}
                        {canUpgrade && <button onMouseEnter={() => preloadDialog(ClusterCacheSettingsDrawer)} onFocus={() => preloadDialog(ClusterCacheSettingsDrawer)} onClick={() => { setClusterMenuId(null); setCacheCluster(cluster); }} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-slate-600 hover:bg-slate-50"><Settings2 size={15} />Cache settings</button>}
                        {canUpgrade && <button onMouseEnter={() => preloadDialog(ClusterSyncSettingsDrawer)} onClick={() => { setClusterMenuId(null); setSyncCluster(cluster); }} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-slate-600 hover:bg-slate-50"><Settings2 size={15} />Sync settings</button>}
                        {canUpgrade && <button onMouseEnter={() => preloadDialog(ClusterStorageValidationDrawer)} onClick={() => { setClusterMenuId(null); setValidationCluster(cluster); }} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-slate-600 hover:bg-slate-50"><Settings2 size={15} />Storage validation</button>}
                        <button disabled={!canUnregisterCluster} title={!canUnregisterCluster ? "Your role cannot unregister clusters." : undefined} onClick={(event) => openUnregister(cluster, event)} className="flex w-full items-center gap-2 px-4 py-2 text-left text-sm text-rose-600 hover:bg-rose-50"><Trash2 size={15} />Unregister Cluster</button>
                      </motion.div>
                    </>, document.querySelector('.premium-app') || document.body)
                  )}
              </div>
  );

  const failedUnregister = unregisterTask?.status === 'failed' ? unregisterFailure(unregisterTask, unregisterEvents) : null;
  const renderComponentVersion = (cluster: Cluster, component: 'agent' | 'velero') => {
    const isAgent = component === 'agent';
    const version = isAgent ? cluster.agentVersion : cluster.veleroVersion;
    const latest = isAgent ? cluster.latestAgentVersion : cluster.latestVeleroVersion;
    const available = isAgent ? cluster.agentUpgradeAvailable : cluster.veleroUpgradeAvailable;
    const status = isAgent ? cluster.agentUpgradeStatus : cluster.veleroUpgradeStatus;
    return <div className="hc-cluster-component"><span title={version || 'Not detected'}>{version || 'unknown'}{available && latest ? ` → ${latest}` : ''}</span>{status === 'upgrading' ? <span>Upgrading{!isAgent ? ` ${formatPercent(cluster.veleroUpgradeProgress || 0)}%` : ''}</span> : available ? canUpgrade && cluster.connectionStatus === 'online' ? <button className="cluster-component-update" onClick={event => isAgent ? openUpgrade(cluster, event) : openVeleroUpgrade(cluster, event)}>Update</button> : <span>Update available</span> : <span>{version && !['unknown', 'pending'].includes(version) ? 'Up to date' : 'Not detected'}</span>}</div>;
  };
  const protectedNamespacesByCluster = useMemo(() => {
    const namespaces = new Map<string, Set<string>>();
    for (const plan of protectionPlans) {
      if (!plan.sourceClusterId) continue;
      const ids = namespaces.get(plan.sourceClusterId) ?? new Set<string>();
      for (const id of [plan.appId, ...(plan.appIds ?? [])]) {
        if (id) ids.add(id);
      }
      namespaces.set(plan.sourceClusterId, ids);
    }
    return namespaces;
  }, [protectionPlans]);

  const clusterColumns: HyperTableColumn<Cluster>[] = [
    { id: 'select', header: () => <input type="checkbox" aria-label="Select all clusters" checked={visibleClusters.length > 0 && visibleClusters.every(cluster => selectedClusterIds.includes(cluster.id))} onChange={event => setSelectedClusterIds(event.target.checked ? visibleClusters.map(cluster => cluster.id) : [])} />, size: 42, enableSorting: false, cell: info => <input type="checkbox" aria-label={`Select ${info.row.original.name}`} checked={selectedClusterIds.includes(info.row.original.id)} onChange={() => toggleClusterSelection(info.row.original.id)} /> },
    {
      id: 'name',
      header: 'Cluster',
      accessorKey: 'name',
      size: 210,
      meta: { kind: 'primary', title: cluster => cluster.name },
      cell: ({ row: { original: cluster } }) => renameTarget?.id === cluster.id ? renderRenameEditor(true) : (
        <div className="hc-cluster-list-name">
          <button onClick={() => setClusterResourceDetail({ cluster, type: 'overview' })}>{cluster.name === 'unknown-cluster' ? 'Unnamed cluster' : cluster.name}</button>
          <button aria-label={`Rename ${cluster.name}`} disabled={!canManageCluster} onClick={event => openRename(cluster, event)}><Edit2 size={12} /></button>
        </div>
      ),
    },
    {
      id: 'default',
      header: 'Default',
      accessorFn: cluster => cluster.isDefault || cluster.id === defaultClusterId ? 'Default' : '—',
      size: 90,
      cell: info => info.getValue<string>() === 'Default' ? <span className="hc-cluster-list-default"><Check size={12} aria-hidden="true" />Default</span> : '—',
    },
    { id: 'connection', header: 'Status', accessorFn: cluster => agentReadiness(cluster).label, size: 105, meta: { kind: 'status' }, cell: info => <span className={agentReadiness(info.row.original).className}>{agentReadiness(info.row.original).label}</span> },
    { id: 'connectionState', header: 'Connection', accessorFn: cluster => cluster.connectionStatus === 'online' ? 'Online' : 'Offline · Reconnecting', size: 155 },
    {
      id: 'roles',
      header: 'DR roles',
      accessorFn: cluster => [cluster.protected ? 'Protected · Metered' : '', cluster.recoveryTarget ? 'Target' : ''].filter(Boolean).join(' / ') || '—',
      size: 205,
      cell: ({ row: { original: cluster } }) => cluster.protected || cluster.recoveryTarget ? (
        <div className="hbdr-cluster-role-badges">
          {cluster.protected && <span className="is-source is-metered" title="Worker nodes count toward the subscription quota"><CreditCard size={11} aria-hidden="true" />Protected · Metered</span>}
          {cluster.recoveryTarget && <div className="cluster-target-inline">Target</div>}
        </div>
      ) : '—',
    },
    { id: 'protected', header: 'Protected namespaces', accessorFn: cluster => protectedNamespacesByCluster.get(cluster.id)?.size ?? 0, size: 165, meta: { kind: 'number' }, cell: info => <button aria-label={`Protected namespaces: ${info.getValue()}`} onClick={() => setClusterResourceDetail({ cluster: info.row.original, type: 'protection' })}>{info.getValue<number>()}</button> },
    { id: 'nodes', header: () => <span className="cluster-nodes-heading">Nodes</span>, accessorKey: 'nodes', size: 175, meta: { kind: 'number' }, cell: info => <button aria-label={`Nodes: ${info.row.original.nodes ?? 'Unknown'}`} onClick={() => setClusterResourceDetail({ cluster: info.row.original, type: 'nodes' })}><NodeCounts nodes={info.row.original.nodes} workerNodes={info.row.original.workerNodes} /></button> },
    { id: 'namespaces', header: 'Namespaces', accessorKey: 'applications', size: 120, meta: { kind: 'number' }, cell: info => <button aria-label={`Namespaces: ${info.row.original.applications}`} onClick={() => setClusterResourceDetail({ cluster: info.row.original, type: 'namespaces' })}>{info.row.original.applications}</button> },
    { id: 'agent', header: 'Comm-agent', accessorKey: 'agentVersion', size: 420, minSize: 320, meta: { kind: 'code' }, cell: info => renderComponentVersion(info.row.original, 'agent') },
    { id: 'velero', header: 'Velero-agent', accessorKey: 'veleroVersion', size: 420, minSize: 320, meta: { kind: 'code' }, cell: info => renderComponentVersion(info.row.original, 'velero') },
    { id: 'lastSeen', header: 'Last seen', accessorFn: cluster => { const timestamp = Date.parse(cluster.lastSeenAt || ''); return Number.isFinite(timestamp) ? timestamp : 0; }, size: 115, meta: { kind: 'code', title: cluster => cluster.lastSeenAt || 'Unknown' }, cell: info => <span>{formatLastSeen(info.row.original.lastSeenAt)}</span> },
    { id: 'kubernetes', header: 'Kubernetes', accessorKey: 'version', size: 130, meta: { kind: 'code' } },
    { id: 'type', header: 'Type', accessorFn: cluster => clusterTypePresentation(cluster.clusterType).label, size: 150 },
    { id: 'unregister', header: 'Unregister status', accessorFn: cluster => unregisterTask?.clusterId === cluster.id ? `${taskStatusLabel(unregisterTask.status)} ${formatPercent(unregisterTask.progress || 0)}%` : '—', size: 160 },
  ];
  const columnChoices = clusterColumns.filter(column => !['select', 'actions'].includes(column.id || '')).map(column => ({ value: column.id!, label: String(column.header), locked: column.id === 'name' }));
  const clusterFieldValue = (cluster: Cluster, field: string) => {
    if (field === 'connection') return `${cluster.connectionStatus} ${agentReadiness(cluster).label}`;
    const column = clusterColumns.find(column => column.id === field);
    if (column && 'accessorFn' in column && column.accessorFn) return String(column.accessorFn(cluster, 0));
    if (column && 'accessorKey' in column) return String(cluster[column.accessorKey as keyof Cluster] ?? '');
    return '';
  };
  const visibleClusters = clusters
    .filter(cluster => (!clusterQuery.trim() || clusterFieldValue(cluster, queryField).toLowerCase().includes(clusterQuery.trim().toLowerCase())) && (activeTags.length === 0 || activeTags.includes(cluster.clusterType || 'native-kubernetes')) && activeFilters.every(filter => filter.startsWith('columnFilter:') ? matchesColumnFilterToken(filter, field => clusterFieldValue(cluster, field)) : filter === (cluster.connectionStatus === 'online' ? 'online' : 'offline')))
    .sort((a, b) => (clusterOrderRef.current.get(a.id) ?? Number.MAX_SAFE_INTEGER) - (clusterOrderRef.current.get(b.id) ?? Number.MAX_SAFE_INTEGER));
  const toggleClusterSelection = (id: string) => setSelectedClusterIds(previous => previous.includes(id) ? previous.filter(selected => selected !== id) : [...previous, id]);
  const selectedCluster = visibleClusters.filter(cluster => selectedClusterIds.includes(cluster.id));

  return (
    <motion.div key="clusters" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="hbdr-clusters-page">
      {syncCluster && <DialogModuleFrame module={ClusterSyncSettingsDrawer} title="Sync settings" onClose={() => setSyncCluster(null)}><ClusterSyncSettingsDrawer clusterId={syncCluster.id} name={syncCluster.name} onClose={() => setSyncCluster(null)} /></DialogModuleFrame>}
      {backupStorageCluster && <DialogModuleFrame module={BackupStorageClassesDrawer} title="Backup StorageClasses" onClose={() => setBackupStorageCluster(null)}>
        <BackupStorageClassesDrawer clusterId={backupStorageCluster.cluster.id} name={backupStorageCluster.cluster.name} namespaces={backupStorageCluster.namespaces} onClose={() => setBackupStorageCluster(null)} />
      </DialogModuleFrame>}
      {validationCluster && <DialogModuleFrame module={ClusterStorageValidationDrawer} title="Storage validation" onClose={() => setValidationCluster(null)}><ClusterStorageValidationDrawer clusterId={validationCluster.id} name={validationCluster.name} onClose={() => setValidationCluster(null)} /></DialogModuleFrame>}
      {cacheCluster && <DialogModuleFrame module={ClusterCacheSettingsDrawer} title="Cache settings" onClose={() => setCacheCluster(null)}><ClusterCacheSettingsDrawer clusterId={cacheCluster.id} name={cacheCluster.name} onClose={() => setCacheCluster(null)} onSaved={() => { void onRefreshRegistration(); }} /></DialogModuleFrame>}
      <div className="hbdr-clusters-workspace">
      <SearchBar title="Clusters" desc="Register clusters and maintain the default cluster." />

      {failedUnregister && (
        <section role="alert" className="rounded-xl border border-rose-200 bg-rose-50 p-4 text-xs leading-5 text-rose-800">
          <div className="flex items-start gap-3">
            <AlertTriangle size={18} className="mt-0.5 shrink-0 text-rose-600" />
            <div className="min-w-0">
              <strong className="block text-sm text-rose-900">Cluster unregister failed</strong>
              <span className="mt-1 block break-words">{failedUnregister.raw}</span>
              <span className="mt-2 block text-rose-700">{failedUnregister.advice}</span>
              <span className="mt-2 block break-all font-mono text-[10px] text-rose-600">Code: {failedUnregister.code}{failedUnregister.namespace ? ` · Namespace: ${failedUnregister.namespace}` : ''} · Task: {unregisterTask?.id}</span>
            </div>
          </div>
        </section>
      )}

      {loading ? (
        <div className="hbdr-section-card flex min-h-48 items-center justify-center text-xs font-semibold text-slate-400" role="status">Loading clusters...</div>
      ) : clusters.length > 0 ? (
        <div className="hbdr-dr-table-card hc-clusters-table-region">
          <div className="hbdr-dr-table-head">
            <div className="hbdr-dr-toolbar">
              <div className="hbdr-dr-action-group">
                <button type="button" onClick={openRegister} className="hbdr-dr-action-primary"><Plus size={14} />Register Cluster</button>
                <button type="button" onClick={() => void openTopology()} className="hbdr-dr-action-secondary"><GitBranch size={14} />DR Topology</button>
                {selectedCluster.length === 1 ? renderClusterMenu(selectedCluster[0], true) : <button className="hbdr-dr-more" disabled>More <ChevronDown size={15} /></button>}
              </div>
              <div className="hc-cluster-list-tools">
              <ListToolbarControls query={clusterQuery} setQuery={setClusterQuery} queryField={queryField} setQueryField={setQueryField} queryFields={columnChoices} tagPlacement={{ filterLabel: 'Cluster type' }} tags={['native-kubernetes', 'huaweicloud-cce', 'openshift'].map(value => ({ value, label: clusterTypePresentation(value).label }))} activeTags={activeTags} setActiveTags={setActiveTags} filters={[{ value: 'online', label: 'Online' }, { value: 'offline', label: 'Offline' }]} activeFilters={activeFilters} setActiveFilters={setActiveFilters} columns={columnChoices} visibleColumns={visibleColumns} setVisibleColumns={setVisibleColumns} onRefresh={() => { setClusterMenuId(null); void onRefreshRegistration(); }} />
              <div className="hc-cluster-view-toggle" role="group" aria-label="Cluster view"><button type="button" aria-label="Card view" aria-pressed={clusterView === 'cards'} onClick={() => changeClusterView('cards')}><LayoutGrid size={14} /></button><button type="button" aria-label="List view" aria-pressed={clusterView === 'list'} onClick={() => changeClusterView('list')}><List size={14} /></button></div>
              </div>
            </div>
          </div>
          {clusterView === 'list' ? <HyperTable variant="page" className="hc-cluster-list" density="comfortable" columns={clusterColumns.filter(column => column.id === 'select' || visibleColumns.includes(column.id || ''))} data={visibleClusters} getRowId={cluster => cluster.id} getRowClassName={cluster => selectedClusterIds.includes(cluster.id) ? 'hbdr-dr-row-selected' : ''} selectedCount={selectedCluster.length} emptyMessage="No clusters match your filters." /> : <div className={`hbdr-cluster-card-grid ${visibleClusters.length <= 3 ? 'is-single-row' : 'is-multi-row'}`}>
            {visibleClusters.length === 0 && <p className="hc-cluster-empty" role="status">No clusters match your filters.</p>}
            {visibleClusters.map(cluster => (
              <motion.div key={cluster.id} whileHover={{ y: -2 }} className={`cluster-card-premium ${cluster.protected ? 'cluster-card-protected' : ''} ${cluster.connectionStatus !== 'online' ? 'cluster-card-offline' : ''} relative w-full cursor-default overflow-visible rounded-xl border border-slate-200 bg-white p-3.5 shadow-sm transition-all hover:border-blue-200 hover:shadow-lg md:w-[340px] group ${clusterMenuId === cluster.id ? 'z-40' : 'z-0'}`}>
              {(() => {
                const readiness = agentReadiness(cluster);
                const unregisterTaskForCluster = unregisterTask?.clusterId === cluster.id ? unregisterTask : null;
                const unregisterActive = unregisterTaskForCluster && !['succeeded', 'failed'].includes(unregisterTaskForCluster.status);
                return (
                  <>
              {unregisterTaskForCluster && (
                <div className={`absolute left-5 top-5 z-20 rounded-full border px-2 py-0.5 text-[10px] font-bold ${unregisterTaskForCluster.status === 'failed' ? 'border-rose-100 bg-rose-50 text-rose-700' : unregisterTaskForCluster.status === 'succeeded' ? 'border-emerald-100 bg-emerald-50 text-emerald-700' : 'border-blue-100 bg-blue-50 text-blue-700'}`}>
                  {unregisterActive ? `Unregistering ${formatPercent(unregisterTaskForCluster.progress || 0)}%` : `Unregister ${taskStatusLabel(unregisterTaskForCluster.status)}`}
                </div>
              )}
              {renderClusterMenu(cluster)}

              <div className="cluster-card-head mb-2 flex items-start justify-between">
                <div className="cluster-card-icon rounded-lg bg-slate-50 p-2 transition-colors group-hover:bg-blue-50"><Server className="text-blue-600" size={20} /></div>
                <div className="cluster-card-state-stack flex flex-col items-end gap-1.5 pr-10">
                  {cluster.isDefault || cluster.id === defaultClusterId ? (
                    <span title="This is the default cluster" className="cluster-default-button cluster-default-button-active inline-flex cursor-default items-center gap-1 rounded-full border border-blue-100 bg-blue-50 px-2 py-0.5 text-[10px] font-semibold text-blue-700">
                      <Check size={11} strokeWidth={3} />Default
                    </span>
                  ) : (
                    <button disabled={!canManageCluster} type="button" title="Set this cluster as default" onClick={(event) => { setDefaultCluster(cluster, event); toast('Default cluster set'); }} className="cluster-default-button inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2 py-0.5 text-[10px] font-semibold text-slate-500 transition-colors hover:border-blue-200 hover:bg-blue-50 hover:text-blue-700">
                      <Star size={10} />Set default
                    </button>
                  )}
                </div>
              </div>
              {renameTarget?.id === cluster.id ? (
                renderRenameEditor()
              ) : (
                <div className="mb-1 flex min-w-0 items-center gap-2 pr-10">
                  <h4 className={`cluster-card-title min-w-0 truncate text-[1.08rem] font-extrabold tracking-tight transition-colors group-hover:text-blue-700 ${cluster.name === 'unknown-cluster' ? 'text-slate-500' : 'text-slate-950'}`}>{cluster.name === 'unknown-cluster' ? 'Unnamed cluster' : cluster.name}</h4>
                  <button disabled={!canManageCluster} type="button" onClick={(event) => openRename(cluster, event)} className="flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded text-slate-400 transition-colors hover:bg-blue-50 hover:text-blue-600" aria-label="Edit cluster name">
                    <Edit2 size={14} />
                  </button>
                </div>
              )}
              <p className="cluster-card-meta mb-2 flex flex-wrap items-center gap-1.5 text-[11px] font-medium text-slate-500"><span className={`font-semibold ${clusterTypePresentation(cluster.clusterType).textClassName}`}>{clusterTypePresentation(cluster.clusterType).label}</span><span>· Kubernetes {cluster.version} · {cluster.connectionStatus === 'online' ? 'Online' : 'Offline'}</span>{cluster.recoveryTarget && <span className="cluster-target-inline">· Target</span>}{cluster.protected && <span className="hbdr-cluster-role-badges justify-start" aria-label="Protected role"><span className="is-source is-metered" title="Protected cluster. Worker nodes count toward the subscription quota"><CreditCard size={11} strokeWidth={2.5} />Protected · Metered</span></span>}</p>
              {cluster.connectionStatus !== 'online' && (
                <div className="cluster-offline-alert mb-2">
                  <AlertTriangle size={13} />
                  <span>Agent offline. Reconnecting...</span>
                </div>
              )}
              <div className="cluster-agent-panel mb-2 grid grid-cols-3 gap-1.5 rounded-md border border-transparent bg-slate-50 px-2 py-1.5">
                <div className="cluster-components-cell">
                  <div className="cluster-component-row">
                    <span>Comm-agent</span>
                    <p className="cluster-component-version" title={cluster.agentUpgradeAvailable && cluster.latestAgentVersion ? `${cluster.agentVersion} → ${cluster.latestAgentVersion}` : `Current version: ${cluster.agentVersion}`}>
                      {cluster.agentVersion}{cluster.agentUpgradeAvailable && cluster.latestAgentVersion ? ` → ${cluster.latestAgentVersion}` : ''}
                    </p>
                  {canUpgrade && cluster.agentUpgradeAvailable && cluster.agentUpgradeStatus !== 'upgrading' && cluster.connectionStatus === 'online' && (
                    <button
                      type="button"
                      onClick={(event) => openUpgrade(cluster, event)}
                      className="cluster-component-update"
                      title={`Update available: ${cluster.latestAgentVersion || ''}@${shortDigest(cluster.latestAgentImageDigest)}`}
                      aria-label={`Update Comm-agent to ${cluster.latestAgentVersion || 'the latest version'}`}
                    >
                      Update
                    </button>
                  )}
                  {cluster.agentUpgradeStatus === 'upgrading' && (
                    <span className="cluster-component-progress">Upgrading</span>
                  )}
                  {cluster.agentUpgradeStatus !== 'upgrading' && !cluster.agentUpgradeAvailable && cluster.agentVersion !== 'pending' && cluster.agentVersion !== 'unknown' && (
                    <span className="cluster-component-state is-current">Up to date</span>
                  )}
                  {cluster.agentUpgradeStatus !== 'upgrading' && !cluster.agentUpgradeAvailable && (cluster.agentVersion === 'pending' || cluster.agentVersion === 'unknown') && (
                    <span className="cluster-component-state is-unknown">Not detected</span>
                  )}
                  {(!canUpgrade || cluster.connectionStatus !== 'online') && cluster.agentUpgradeStatus !== 'upgrading' && cluster.agentUpgradeAvailable && (
                    <span className="cluster-component-state is-available">Update available</span>
                  )}
                  </div>
                  <div className="cluster-component-row">
                    <span>Velero-agent</span>
                    <p className="cluster-component-version" title={cluster.veleroUpgradeAvailable && cluster.latestVeleroVersion ? `${cluster.veleroVersion || 'unknown'} → ${cluster.latestVeleroVersion}` : `Current version: ${cluster.veleroVersion || 'unknown'}`}>
                      {cluster.veleroVersion || 'unknown'}{cluster.veleroUpgradeAvailable && cluster.latestVeleroVersion ? ` → ${cluster.latestVeleroVersion}` : ''}
                    </p>
                  {canUpgrade && cluster.veleroUpgradeAvailable && cluster.veleroUpgradeStatus !== 'upgrading' && cluster.connectionStatus === 'online' && (
                    <button type="button" onClick={(event) => openVeleroUpgrade(cluster, event)} className="cluster-component-update" title={`Update available: ${cluster.latestVeleroVersion || ''}@${shortDigest(cluster.latestVeleroImageDigest)}`} aria-label={`Update Velero-agent to ${cluster.latestVeleroVersion || 'the latest version'}`}>
                      Update
                    </button>
                  )}
                  {cluster.veleroUpgradeStatus === 'upgrading' && <span className="cluster-component-progress">{formatPercent(cluster.veleroUpgradeProgress || 0)}%</span>}
                  {cluster.veleroUpgradeStatus !== 'upgrading' && !cluster.veleroUpgradeAvailable && cluster.veleroVersion && cluster.veleroVersion !== 'unknown' && (
                    <span className="cluster-component-state is-current">Up to date</span>
                  )}
                  {cluster.veleroUpgradeStatus !== 'upgrading' && !cluster.veleroUpgradeAvailable && (!cluster.veleroVersion || cluster.veleroVersion === 'unknown') && (
                    <span className="cluster-component-state is-unknown">Not detected</span>
                  )}
                  {(!canUpgrade || cluster.connectionStatus !== 'online') && cluster.veleroUpgradeStatus !== 'upgrading' && cluster.veleroUpgradeAvailable && (
                    <span className="cluster-component-state is-available">Update available</span>
                  )}
                  </div>
                </div>
                <div className="cluster-runtime-cell">
                  <div><span>Status</span><p className={readiness.className}>{readiness.label}</p></div>
                  <div><span>Last Seen</span><p>{formatLastSeen(cluster.lastSeenAt)}</p></div>
                </div>
              </div>
              <div className="cluster-metrics-grid grid grid-cols-3 gap-2 border-t border-slate-50 pt-2 text-xs">
                <Metric label="Nodes" value={<NodeCounts nodes={cluster.nodes} workerNodes={cluster.workerNodes} />} onClick={() => setClusterResourceDetail({ cluster, type: 'nodes' })} />
                <Metric label="Namespaces" value={cluster.applications} onClick={() => setClusterResourceDetail({ cluster, type: 'namespaces' })} />
                <Metric label="Protected" value={topology.summaries[cluster.id]?.protectedApps || 0} success={(topology.summaries[cluster.id]?.protectedApps || 0) > 0} onClick={() => setClusterResourceDetail({ cluster, type: 'protection' })} />
              </div>
              <button type="button" onClick={() => { setSelectedCluster(cluster); openDashboard(); }} className="cluster-entry-bar mt-2 flex w-full items-center justify-between rounded-md border border-transparent bg-slate-50/70 px-2.5 py-1.5 text-left text-[11px] font-semibold text-slate-500 transition-all hover:border-blue-100 hover:bg-blue-50/80 hover:text-blue-700">
                <span>DR Workspace</span><span className="flex items-center gap-1">Enter <ChevronRight size={13} /></span>
              </button>
                  </>
                );
              })()}
              </motion.div>
            ))}
          </div>}
        </div>
      ) : (

        <ClusterRegistrationEmptyState onRegister={openRegister} />
      )}

      <ClusterActivityPanel logs={clusterTaskLogs} clusters={clusters} highlightedTaskId={highlightedTaskId} onHighlightComplete={() => setHighlightedTaskId(null)} />
      </div>

      <AnimatePresence>
        {topologyOpen && (
          <>
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="hbdr-filter-drawer-backdrop" onClick={() => setTopologyOpen(false)} />
            <motion.aside initial={{ opacity: 0, x: 34 }} animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0, x: 34 }} transition={{ duration: 0.18, ease: 'easeOut' }} className="hbdr-filter-drawer hbdr-topology-drawer" role="dialog" aria-modal="true" aria-label="DR Topology">
              <div className="hbdr-filter-drawer-head">
                <div><strong>DR Topology</strong><span>Namespace protection relationships between registered clusters</span></div>
                <button type="button" onClick={() => setTopologyOpen(false)} aria-label="Close DR topology"><X size={18} /></button>
              </div>
              <div className="hbdr-filter-drawer-body hbdr-topology-drawer-body">
                {topologyLoading ? (
                  <div className="hbdr-section-card flex min-h-48 items-center justify-center text-xs font-semibold text-slate-400" role="status">Loading DR topology...</div>
                ) : topologyLoadError ? (
                  <div className="hbdr-section-card flex min-h-48 flex-col items-center justify-center gap-3 text-xs text-rose-700" role="alert"><span>{topologyLoadError}</span><button type="button" className="hbdr-cluster-topology-trigger" onClick={() => void openTopology()}><RefreshCw size={14} />Retry</button></div>
                ) : (
                  <DialogModuleFrame module={DRTopologyView} title="DR Topology" onClose={() => setTopologyOpen(false)} embedded><DRTopologyView clusters={clusters} model={topology} selectedRelationshipId={selectedRelationshipId} selectedClusterId={selectedTopologyClusterId} onSelectRelationship={selectRelationship} onSelectCluster={(clusterId) => { setSelectedTopologyClusterId(clusterId); setSelectedRelationshipId(null); }} /></DialogModuleFrame>
                )}
              </div>
            </motion.aside>
          </>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {clusterResourceDetail && (() => {
          const cluster = clusterResourceDetail.cluster;
          const loadedNamespaceDetails = namespaceDetails?.clusterId === cluster.id ? namespaceDetails : undefined;
          const namespaceDetailsReady = loadedNamespaceDetails && !loadedNamespaceDetails.loading && !loadedNamespaceDetails.error;
          const namespaceRows = namespaceDetailsReady ? loadedNamespaceDetails.rows : namespaceRowsForCluster(cluster);
          const namespaceCount = namespaceDetailsReady ? namespaceRows.length : cluster.namespaces;
          const nodeRows = nodeRowsForCluster(clusterResourceDetail.cluster);
          const storageClassRows = storageClassRowsForCluster(clusterResourceDetail.cluster);
          const hasNodeInventory = cluster.nodes !== null;
          const protectedCount = getProtectedAppCount({ apps: cluster.apps.filter(app => !isDRInternalNamespace(app, [], cluster)) });
          const readiness = agentReadiness(cluster);
          return (
            <>
              <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="hbdr-filter-drawer-backdrop" onClick={() => setClusterResourceDetail(null)} />
              <motion.div initial={{ opacity: 0, x: 34 }} animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0, x: 34 }} transition={{ duration: 0.18, ease: 'easeOut' }} className="hbdr-filter-drawer hbdr-cluster-detail-drawer" role="dialog" aria-modal="true" aria-label="Cluster Details">
                <div className="hbdr-filter-drawer-head hbdr-cluster-detail-drawer-head">
                  <div>
                    <strong>Cluster Details</strong>
                    <p>{cluster.name === 'unknown-cluster' ? 'Unnamed cluster' : cluster.name}</p>
                    <small className="mt-0.5 block break-all font-mono text-[10px] text-slate-500">{cluster.id}</small>
                    <div className="hbdr-cluster-resource-status-line">
                      <span className={`hbdr-cluster-connection-dot ${cluster.connectionStatus === 'online' ? 'is-online' : 'is-offline'}`} />
                      <strong>{cluster.connectionStatus === 'online' ? 'Online' : 'Offline'}</strong>
                      <span>Kubernetes {cluster.version}</span>
                      <span>Last seen {formatLastSeen(cluster.lastSeenAt)}</span>
                    </div>
                  </div>
                  <button type="button" onClick={() => setClusterResourceDetail(null)} aria-label="Close details"><X size={18} /></button>
                </div>
                <div className="hbdr-filter-drawer-body hbdr-cluster-detail-drawer-body" ref={detailBodyRef}>
                  <section className="hbdr-cluster-detail-section hbdr-cluster-detail-overview" data-detail-section="overview">
                    <div className="hbdr-cluster-detail-section-head">
                      <h4>Overview</h4>
                    </div>
                    <div className="hbdr-cluster-overview-grid">
                      <div><span>Cluster Type</span><strong>{cluster.clusterType === 'huaweicloud-cce' ? 'Huawei Cloud CCE' : cluster.clusterType === 'openshift' ? 'OpenShift' : 'Native Kubernetes'}</strong></div>
                      <div><span>Cloud Region</span><strong>{cluster.cloudRegion || 'N/A'}</strong></div>
                      <div><span>Nodes</span><strong>{cluster.nodes ?? '—'}</strong></div>
                      <div><span>Namespaces</span><strong>{namespaceCount}</strong></div>
                      <div><span>Storage Classes</span><strong>{(cluster.storageClasses || []).length}</strong></div>
                      <div><span>Protected</span><strong>{protectedCount}</strong></div>
                      <div><span>Restore Status</span><strong>{cluster.veleroStatus || 'Unknown'}</strong></div>
                    </div>
                  </section>

                  <section className="hbdr-cluster-detail-section" data-detail-section="nodes">
                    <div className="hbdr-cluster-detail-section-head">
                      <div>
                        <h4>Nodes</h4>
                        <p>{cluster.nodes ?? '—'} total</p>
                      </div>
                      <div className="hbdr-node-resource-actions">
                        <NodeResourceRefresh cluster={cluster} onRefresh={nodes => setClusterResourceDetail(current => current?.cluster.id === cluster.id ? { ...current, cluster: { ...current.cluster, nodeDetails: nodes, ...clusterNodeCounts(nodes) } } : current)} />
                        <NodeCacheRefresh clusterId={cluster.id} onReport={(report, offline) => { setNodeCacheReport(report); setNodeCacheOffline(offline); }} />
                      </div>
                    </div>
                    <HyperTable
                      variant="modal"
                      density="compact"
                      columns={nodeColumns}
                      data={nodeRows}
                      getRowId={row => row.name}
                      emptyMessage={hasNodeInventory ? "No nodes in the latest inventory report." : "Node details are waiting for the next agent inventory report."}
                    />
                    {!hasNodeInventory && (
                      <p className="hbdr-cluster-resource-note">Node detail rows will show real Kubernetes node names after the next detailed inventory report from the agent.</p>
                    )}
                  </section>

                  <section className="hbdr-cluster-detail-section" data-detail-section="namespaces">
                    <div className="hbdr-cluster-detail-section-head">
                      <div>
                        <h4>Namespaces</h4>
                        <p>{namespaceCount} total</p>
                      </div>
                      <span>kubectl get namespaces</span>
                    </div>
                    <HyperTable
                      variant="modal"
                      density="compact"
                      columns={namespaceColumns}
                      data={namespaceRows}
                      getRowId={row => row.name}
                      emptyMessage={loadedNamespaceDetails?.error || (loadedNamespaceDetails?.loading || !loadedNamespaceDetails ? 'Loading namespace details…' : 'No namespaces reported.')}
                    />
                    {loadedNamespaceDetails?.error && namespaceRows.length > 0 && <p role="alert" className="hbdr-cluster-resource-note">{loadedNamespaceDetails.error}</p>}
                  </section>

                  <section className="hbdr-cluster-detail-section">
                    <div className="hbdr-cluster-detail-section-head">
                      <div>
                        <h4>Storage Classes</h4>
                        <p>{storageClassRows.length} total</p>
                      </div>
                      {canUpgrade && <button type="button" className="hbdr-sv-refresh" onClick={() => {
                        setBackupStorageCluster({ cluster, namespaces: [...new Set(namespaceRows.map(row => row.name))] });
                        setClusterResourceDetail(null);
                      }}>Manage backup StorageClasses</button>}
                      <span>kubectl get storageclass</span>
                    </div>
                    <HyperTable
                      variant="modal"
                      density="compact"
                      columns={storageClassColumns}
                      data={storageClassRows}
                      getRowId={row => row.name}
                      emptyMessage="StorageClass details are waiting for the next agent inventory report."
                    />
                  </section>

                  <section className="hbdr-cluster-detail-section">
                    <div className="hbdr-cluster-detail-section-head">
                      <h4>Agent</h4>
                    </div>
                    <div className="hbdr-cluster-key-values">
                      <div><span>Status</span><strong className={readiness.className}>{readiness.label}</strong></div>
                      <div><span>Version</span><strong>{cluster.agentVersion}</strong></div>
                      <div><span>Latest</span><strong>{cluster.latestAgentVersion}{cluster.latestAgentImageDigest ? `@${shortDigest(cluster.latestAgentImageDigest)}` : ''}</strong></div>
                      <div><span>Namespace</span><strong>hypercdr-agent</strong></div>
                      <div><span>Last Heartbeat</span><strong>{formatLastSeen(cluster.lastSeenAt)}</strong></div>
                      <div><span>Upgrade</span><strong>{cluster.agentUpgradeAvailable ? 'Available' : cluster.agentUpgradeStatus === 'upgrading' ? 'Upgrading' : 'Current'}</strong></div>
                    </div>
                  </section>

                  <section className="hbdr-cluster-detail-section" data-detail-section="protection">
                    <div className="hbdr-cluster-detail-section-head">
                      <h4>Protection</h4>
                    </div>
                    <div className="hbdr-cluster-key-values">
                      <div><span>Protected Namespaces</span><strong>{protectedCount}</strong></div>
                      <div><span>Unprotected Namespaces</span><strong>{Math.max(0, namespaceCount - protectedCount)}</strong></div>
                      <div><span>Protection State</span><strong>{protectedCount > 0 ? 'Protected' : 'Unprotected'}</strong></div>
                    </div>
                  </section>
                </div>
              </motion.div>
            </>
          );
        })()}
      </AnimatePresence>


      <AnimatePresence>
        {licenseGuideOpen && (
          <div className="fixed inset-0 z-[240]">
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} onClick={() => setLicenseGuideOpen(false)} className="absolute inset-0 bg-slate-900/15" />
            <motion.aside initial={{ opacity: 0, x: 34 }} animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0, x: 34 }} className="hbdr-filter-drawer" role="dialog" aria-modal="true" aria-labelledby="cluster-license-guide-title">
              <div className="hbdr-filter-drawer-head"><div><strong id="cluster-license-guide-title">License required</strong><span>Activate HyperCDR Enterprise before registering a cluster.</span></div><button aria-label="Close license guide" onClick={() => setLicenseGuideOpen(false)}><X size={18} /></button></div>
              <div className="hbdr-filter-drawer-body"><div className="rounded-xl border border-amber-100 bg-amber-50 p-4 text-sm leading-6 text-amber-900">Start the included trial or import a signed formal license. Query, recovery, unregister and cleanup operations remain available without an active license.</div></div>
              <div className="hbdr-filter-drawer-actions"><button onClick={() => { setLicenseGuideOpen(false); openLicenseManagement?.(); }}>Start Trial</button><button onClick={() => { setLicenseGuideOpen(false); openLicenseManagement?.(); }}>Import License</button><button onClick={() => setLicenseGuideOpen(false)}>Cancel</button></div>
            </motion.aside>
          </div>
        )}
      </AnimatePresence>


      {registerOpen && <ClusterRegistrationDrawer clusters={clusters} onClose={() => setRegisterOpen(false)} onRefreshRegistration={onRefreshRegistration} setSelectedCluster={setSelectedCluster} getAgentTokenForRegistration={getAgentTokenForRegistration} prefetchAgentToken={prefetchAgentToken} toast={toast} />}

      <AnimatePresence>
        {upgradeTarget && (
          <div className="fixed inset-0 z-[230] flex items-center justify-center p-4">
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} onClick={closeUpgrade} className="absolute inset-0 bg-slate-900/15" />
            <motion.div initial={{ opacity: 0, scale: 0.95, y: 20 }} animate={{ opacity: 1, scale: 1, y: 0 }} exit={{ opacity: 0, scale: 0.95, y: 20 }} className="relative w-full max-w-2xl overflow-hidden rounded-2xl bg-white shadow-2xl">
              <div className="p-8">
                <div className="mb-4 flex items-start justify-between">
                  <div>
                    <h2 className="flex items-center gap-2 text-2xl font-bold tracking-tight text-slate-900"><Upload className="text-blue-600" />Upgrade Agent</h2>
                    <p className="mt-1 text-sm text-slate-500">The agent deployment will roll out and reconnect automatically after the new pod starts.</p>
                  </div>
                  <button onClick={closeUpgrade} className="rounded-full p-2 transition-colors hover:bg-slate-100"><X size={20} className="text-slate-400" /></button>
                </div>

                <div className="mb-5 rounded-xl border border-blue-100 bg-blue-50 p-4 text-sm text-blue-700">
                  <p className="font-bold text-blue-900">{upgradeTarget.name}</p>
                  <p className="mt-1">Current Version {upgradeTarget.agentVersion}{upgradeTarget.agentImageDigest ? `@${shortDigest(upgradeTarget.agentImageDigest)}` : ''}</p>
                  <p className="mt-1">Target Version {upgradeTarget.latestAgentVersion}{upgradeTarget.latestAgentImageDigest ? `@${shortDigest(upgradeTarget.latestAgentImageDigest)}` : ''}</p>
                </div>

                <div className="rounded-xl border border-slate-200 bg-slate-50 p-4 text-sm text-slate-600">
                  Confirm the upgrade only when no backup, restore, or cleanup task is running on this cluster. The agent connection may briefly show offline during rollout.
                </div>

                <div className="mt-8 flex justify-end gap-3">
                  <button onClick={closeUpgrade} disabled={upgradeSubmitting} className="rounded-xl px-5 py-2 font-medium text-slate-600 transition-colors hover:bg-slate-50 disabled:cursor-not-allowed disabled:opacity-60">Cancel</button>
                  <button onClick={finishUpgradeCluster} disabled={upgradeSubmitting} className="rounded-xl bg-blue-600 px-6 py-2 font-bold text-white shadow-lg shadow-blue-200 transition-all hover:bg-blue-700 active:scale-95 disabled:cursor-not-allowed disabled:opacity-60">{upgradeSubmitting ? 'Upgrading...' : 'Upgrade'}</button>
                </div>
              </div>
            </motion.div>
          </div>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {veleroUpgradeTarget && (
          <>
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} onClick={closeVeleroUpgrade} className="hbdr-filter-drawer-backdrop" />
            <motion.aside initial={{ opacity: 0, x: 34 }} animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0, x: 34 }} transition={{ duration: 0.18, ease: 'easeOut' }} className="hbdr-filter-drawer hbdr-velero-upgrade-drawer" role="dialog" aria-modal="true" aria-label="Upgrade Velero">
              <div className="hbdr-filter-drawer-head">
                <div><strong>Upgrade Velero</strong><span>Upgrade the Velero server and node agents on every scheduled node.</span></div>
                <button type="button" onClick={closeVeleroUpgrade} disabled={veleroUpgradeSubmitting} aria-label="Close Velero upgrade drawer"><X size={18} /></button>
              </div>
              <div className="hbdr-filter-drawer-body hbdr-velero-upgrade-body">
                <section className="hbdr-advanced-filter-section">
                  <h4>Version</h4>
                  <div className="hbdr-advanced-filter-box hbdr-velero-version-box">
                    <div><span>Current</span><strong>{veleroUpgradeTarget.veleroVersion || 'Unknown'}</strong><small>{shortDigest(veleroUpgradeTarget.veleroImageDigest)}</small></div>
                    <ChevronRight size={18} />
                    <div><span>Target</span><strong>{veleroUpgradeTarget.latestVeleroVersion || 'Latest'}</strong><small>{shortDigest(veleroUpgradeTarget.latestVeleroImageDigest)}</small></div>
                  </div>
                </section>
                <section className="hbdr-advanced-filter-section">
                  <h4>Upgrade Scope</h4>
                  <div className="hbdr-advanced-filter-box hbdr-velero-scope-box">
                    <div><CheckCircle2 size={16} /><span>Velero Server Deployment</span></div>
                    <div><CheckCircle2 size={16} /><span>Node Agent DaemonSet · {veleroUpgradeTarget.veleroNodeAgentReady || 0}/{veleroUpgradeTarget.veleroNodeAgentDesired || 0} ready</span></div>
                  </div>
                </section>
                <div className="rounded-lg border border-amber-200 bg-amber-50 p-4 text-xs leading-5 text-amber-800">The platform creates an upgrade task only after you confirm. Active backup, drill, restore, cleanup, or upgrade tasks will block this operation.</div>
              </div>
              <div className="hbdr-filter-drawer-actions hbdr-velero-upgrade-actions">
                <button type="button" onClick={closeVeleroUpgrade} disabled={veleroUpgradeSubmitting}>Cancel</button>
                <button type="button" onClick={finishVeleroUpgrade} disabled={veleroUpgradeSubmitting}>{veleroUpgradeSubmitting ? 'Creating Task...' : 'Upgrade Velero'}</button>
              </div>
            </motion.aside>
          </>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {unregisterTarget && (
          <>
            <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} onClick={closeUnregister} className="hbdr-filter-drawer-backdrop" />
            <motion.aside
              initial={{ opacity: 0, x: 34 }}
              animate={{ opacity: 1, x: 0 }}
              exit={{ opacity: 0, x: 34 }}
              transition={{ duration: 0.18, ease: 'easeOut' }}
              className="hbdr-filter-drawer hbdr-unregister-drawer"
              role="dialog"
              aria-modal="true"
              aria-label="Unregister Cluster"
            >
              <div className="hbdr-filter-drawer-head">
                <div className="hbdr-unregister-drawer-title">
                  <div className="hbdr-unregister-drawer-title-icon" aria-hidden="true"><Trash2 size={17} /></div>
                  <div className="hbdr-unregister-drawer-title-copy">
                    <strong>Unregister Cluster</strong>
                    <span>Review the impact before removing this cluster from HyperCDR.</span>
                  </div>
                </div>
                <button type="button" onClick={closeUnregister} disabled={unregistering} aria-label="Close unregister drawer"><X size={18} /></button>
              </div>

              <div className="hbdr-filter-drawer-body hbdr-unregister-drawer-body">
                <section className="hbdr-unregister-warning rounded-xl border border-rose-200 bg-rose-50 p-4 text-sm text-rose-700">
                  <p className="font-bold text-rose-900">Unregister impact</p>
                  <p className="mt-2 leading-5 text-rose-800">HyperCDR and managed Velero resources will be removed from the cluster. Application workloads are not removed.</p>
                </section>

                <section className="hbdr-unregister-cluster rounded-xl border border-slate-100 bg-slate-50 p-4 text-sm">
                  <span>Selected Cluster</span>
                  <p className="font-bold text-slate-900">{unregisterTarget.name === 'unknown-cluster' ? 'Unnamed cluster' : unregisterTarget.name}</p>
                  <p className="mt-1 break-all font-mono text-[11px] text-slate-500">{unregisterTarget.id}</p>
                </section>

                <section className="rounded-xl border border-slate-200 bg-white p-4 text-sm">
                  <div className="flex items-center justify-between"><strong className="text-slate-900">Readiness check</strong><span className={`hbdr-unregister-readiness-status ${unregisterPrecheckLoading ? 'is-checking' : !unregisterPrecheck ? 'is-error' : unregisterPrecheck.allowed ? 'is-ready' : 'is-blocked'} rounded-full px-2 py-0.5 text-[10px] font-bold ${unregisterPrecheck?.allowed ? 'bg-emerald-50 text-emerald-700' : 'bg-amber-50 text-amber-700'}`}>{unregisterPrecheckLoading ? 'Checking' : !unregisterPrecheck ? 'Check failed' : unregisterPrecheck.allowed ? 'Ready' : 'Blocked'}</span></div>
                  {unregisterPrecheckError && <div role="alert" className="mt-3 flex items-center justify-between gap-3 text-xs text-rose-700"><span>{unregisterPrecheckError}</span><button type="button" onClick={() => loadUnregisterPrecheck(unregisterTarget.id)} disabled={unregisterPrecheckLoading || unregistering} className="inline-flex items-center gap-1 rounded border border-slate-200 px-3 py-1.5 font-semibold text-slate-700"><RefreshCw size={13} />Retry</button></div>}
                  {unregisterPrecheck && <>
                  {unregisterPrecheck && <div className="mt-3 grid grid-cols-2 gap-2 text-xs text-slate-500"><span>Source configurations <strong className="text-slate-800">{unregisterPrecheck.sourcePlanCount}</strong></span><span>Target references <strong className="text-slate-800">{unregisterPrecheck.targetPlanCount}</strong></span><span>Restore points <strong className="text-slate-800">{unregisterPrecheck.restorePointCount}</strong></span><span>Active tasks <strong className="text-slate-800">{unregisterPrecheck.activeTaskCount}</strong></span></div>}
                  {unregisterPrecheck?.blockers.map(blocker => <p key={blocker} className="mt-2 rounded bg-amber-50 px-3 py-2 text-xs leading-5 text-amber-800">{blocker}</p>)}
                  {(unregisterPrecheck?.restorePointCount || unregisterPrecheck?.sourcePlanCount || unregisterPrecheck?.targetPlanCount) ? <label className="mt-3 flex items-start gap-2 border-t border-slate-100 pt-3 text-xs text-slate-600"><input type="checkbox" checked={deleteBackupData} onChange={event=>setDeleteBackupData(event.target.checked)} disabled={unregistering||forceRemoveEnabled||!canDeleteBackupData} title={!canDeleteBackupData ? "Your role cannot delete backup data." : undefined} className="mt-0.5"/><span><strong className="block text-slate-800">Clean up related data</strong>{unregisterPrecheck.sourcePlanCount ? 'This cluster is a DR source. Its DR configurations, restore points, and backup data will be removed. ' : ''}{unregisterPrecheck.targetPlanCount ? 'This cluster is a DR target. Other source configurations and backup data will be preserved; only their default target will be cleared. ' : ''}Business namespaces, workloads, and PVCs will not be deleted.</span></label> : unregisterPrecheck?.objectStorageNeeded ? <p className="mt-3 border-t border-slate-100 pt-3 text-xs leading-5 text-blue-700"><strong className="block text-blue-800">Historical storage data detected</strong>The cluster storage prefix will be checked and cleaned automatically before unregister.</p> : <p className="mt-3 border-t border-slate-100 pt-3 text-xs text-emerald-700">This cluster has never used object storage. Object storage will not be accessed.</p>}
                  </>}
                </section>

                <section className={`hbdr-unregister-force rounded-xl border p-4 transition-colors ${forceRemoveEnabled ? 'is-active border-rose-300 bg-rose-50/70' : 'border-slate-200 bg-white'}`}>
                  <label className="flex cursor-pointer items-start gap-3">
                    <input
                      type="checkbox"
                      checked={forceRemoveEnabled}
                      onChange={event => {
                        setForceRemoveEnabled(event.target.checked);
                        setForceRemoveConfirmation('');
                      }}
                      disabled={unregistering}
                      className="mt-0.5 h-4 w-4 rounded border-slate-300 text-rose-600 focus:ring-rose-500"
                    />
                    <span>
                      <span className="block text-sm font-bold text-slate-900">Force remove</span>
                      <span className="mt-1 block text-xs leading-5 text-slate-500">Use only when the agent or Kubernetes cluster is permanently unavailable and normal unregister cannot complete.</span>
                    </span>
                  </label>

                  {forceRemoveEnabled && (
                    <div className="mt-4 border-t border-rose-200 pt-4">
                      <p className="text-xs leading-5 text-rose-800">This bypasses the agent and removes platform records only. Kubernetes resources and backup objects are not deleted and may require manual cleanup.</p>
                      <label className="mt-3 block text-xs font-semibold text-slate-700">
                        Type <span className="font-mono text-rose-700">Yes</span> to confirm
                        <input
                          value={forceRemoveConfirmation}
                          onChange={event => setForceRemoveConfirmation(event.target.value)}
                          disabled={unregistering}
                          autoComplete="off"
                          className="mt-2 h-10 w-full rounded-lg border border-rose-200 bg-white px-3 font-mono text-sm text-slate-900 outline-none transition focus:border-rose-400 focus:ring-2 focus:ring-rose-100"
                        />
                      </label>
                    </div>
                  )}
                </section>
                {unregisterSubmitError && (
                  <section role="alert" className="rounded-xl border border-rose-200 bg-rose-50 p-4 text-xs leading-5 text-rose-800">
                    <strong className="block text-sm text-rose-900">Unregister could not start</strong>
                    <span className="mt-1 block break-words">{unregisterSubmitError}</span>
                    <span className="mt-2 block text-rose-700">Review the readiness blockers above, confirm the agent is online, then retry. Use the request ID when checking platform logs.</span>
                  </section>
                )}
              </div>

              <div className="hbdr-filter-drawer-actions hbdr-unregister-drawer-actions">
                  <button onClick={closeUnregister} disabled={unregistering} className="rounded-xl px-5 py-2 font-medium text-slate-600 transition-colors hover:bg-slate-50 disabled:cursor-wait disabled:opacity-60">Cancel</button>
                  <button
                    disabled={unregistering || unregisterPrecheckLoading || (!forceRemoveEnabled && ((!unregisterPrecheck?.agentOnline || Boolean(unregisterPrecheck?.activeTaskCount) || Boolean(unregisterPrecheck?.unregisterActive)) || ((!unregisterPrecheck?.allowed || Boolean(unregisterPrecheck?.restorePointCount)) && !deleteBackupData))) || (forceRemoveEnabled && forceRemoveConfirmation.trim() !== 'Yes')}
                    onClick={finishUnregisterCluster}
                    className="rounded-xl bg-rose-600 px-6 py-2 font-bold text-white shadow-lg shadow-rose-200 transition-all hover:bg-rose-700 active:scale-95 disabled:cursor-not-allowed disabled:bg-rose-300 disabled:shadow-none"
                  >
                    {unregistering ? (forceRemoveEnabled ? 'Removing...' : 'Creating Task...') : (forceRemoveEnabled ? 'Force Remove' : 'Confirm Unregister')}
                  </button>
              </div>
            </motion.aside>
          </>
        )}
      </AnimatePresence>

    </motion.div>
  );
}
