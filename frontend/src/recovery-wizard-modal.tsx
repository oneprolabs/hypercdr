import React, { useEffect } from 'react';
import { RecoverySelect } from './components/recovery-select';
import { recoveryAdvancedOptions, selectedAdvancedMappings } from './lib/recovery-advanced-options';
import { drillSteps, drillScopeError, recoveryNamespaceMappings, recoveryNamespaceMappingError, recoveryPackageNamespaces, recoveryApplicationResources } from './lib/drill-wizard';
import { AnimatePresence, motion } from 'motion/react';
import {
  AlertCircle,
  Check,
  Cloud,
  GitBranch,
  Play,
  RefreshCw,
  ShieldCheck,
  SlidersHorizontal,
  Target,
  X,
} from 'lucide-react';
import { ScopedResourceSelector, type ScopedResourceSelection } from './components/scoped-resource-selector';
import { ApiRequestError } from './api/client';
import { apiGet } from './api/client';
import { clusterCompatibilityMessage } from './lib/cluster-compatibility';
import { ClusterCacheSettingsDrawer } from './features/clusters/cluster-cache-settings-drawer';
import './features/recovery/takeover-preparation.css';
import { confirmedCacheObservation, type CacheSettings } from './features/clusters/cache-settings-state';

export type RecoveryWizardMode = 'drill' | 'takeover';

export type RecoveryWizardConfig = {
  pointId: string;
  sourceType: 'snapshot' | 'export';
  targetMode: 'sandbox' | 'crossCluster' | 'inPlace';
  targetCluster: string;
  namespaceMode: 'generated' | 'original' | 'custom';
  targetNamespace: string;
  targetNamespaces?: Record<string, string>;
  restoreMode: 'full' | 'dataOnly';
  artifactMode: 'all' | 'manifests' | 'volumes';
  conflictPolicy: 'skip' | 'overwrite' | 'replace';
  originalNamespaceConfirmed: boolean;
  includeClusterScoped: boolean;
  useTransforms: boolean;
  transformPreset: 'drill' | 'migration' | 'none';
  storageProfileMode: 'original' | 'alternate';
  alternateProfileId: string;
  preflightChecks: boolean;
  autoStartValidation: boolean;
  notes: string;
  forceProceed: boolean;
  includedResources: string[];
	excludedResources: string[];
	resourceSelection: ScopedResourceSelection;
  restoreNamespaces?: string[];
  restorePackageNamespaces?: string[];
  storageClassMappings: Record<string, string>;
  imageMappings: Record<string, string>;
  serviceNodePortMappings: Record<string, number>;
  waitForWorkloads: boolean;
  runValidation: boolean;
  forceStart: boolean;
  contentCatalogLoaded: boolean;
  persistentDataExpected: boolean;
};

type RecoveryPoint = {
  id: string;
  title: string;
  time: string;
  type: string;
  status: string;
};

type ClusterOption = {
  id: string;
  name: string;
  region: string;
  version: string;
  isCurrent: boolean;
  clusterType?: string;
  compatible: boolean;
  storageClasses?: Array<{ name: string }>;
  apiResources?: Array<{ group?: string; version: string; resource: string; kind: string; namespaced: boolean }>;
};

type ClusterCacheSettingsPreview = {
  settings: CacheSettings;
  observed?: (CacheSettings & { phase: string; observedAt?: string }) | null;
  task: { status: string; completedAt?: string; payload?: Record<string, unknown> } | null;
};

export type BackupContentResource = {
  apiVersion: string;
  kind: string;
  namespace?: string;
  name: string;
  group?: string;
  resource?: string;
  clusterScoped: boolean;
  images?: string[];
  storageClasses?: string[];
  servicePorts?: Array<{ name?: string; port: number; protocol: string; nodePort?: number }>;
};

type RepositoryOption = {
  id: string;
  name: string;
  type: string;
  endpoint: string;
  bucket: string;
};

type Props = {
  open: boolean;
  mode: RecoveryWizardMode;
  app: {
    name: string;
    namespace: string;
    storage?: string;
    targetCluster?: string;
  };
  profile: {
    uid: string;
  };
  currentClusterName: string;
  points: RecoveryPoint[];
  clusterOptions: ClusterOption[];
  repositoryOptions: RepositoryOption[];
  config: RecoveryWizardConfig;
  setConfig: React.Dispatch<React.SetStateAction<RecoveryWizardConfig | null>>;
  onClose: () => void;
  onSubmit: (config: RecoveryWizardConfig) => void | Promise<void>;
  submitting?: boolean;
  readinessBlockers?: number;
  loadContents?: (restorePointId: string) => Promise<{ resources: BackupContentResource[]; truncated?: boolean }>;
};

const imageMappingHistoryKey = 'hypercdr.recovery.imageMappingHistory.v1';
const imageMappingHistoryLimit = 5;

function readImageMappingHistory(): Record<string, string[]> {
  try {
    const parsed = JSON.parse(window.localStorage.getItem(imageMappingHistoryKey) || '{}');
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    return Object.fromEntries(Object.entries(parsed).map(([source, values]) => [source, Array.isArray(values) ? values.filter(value => typeof value === 'string').slice(0, imageMappingHistoryLimit) : []]));
  } catch {
    return {};
  }
}

function rememberImageMappings(mappings: Record<string, string>) {
  try {
    const history = readImageMappingHistory();
    Object.entries(mappings).forEach(([source, target]) => {
      const normalized = target.trim();
      if (!normalized || normalized === source) return;
      history[source] = [normalized, ...(history[source] || []).filter(item => item !== normalized)].slice(0, imageMappingHistoryLimit);
    });
    window.localStorage.setItem(imageMappingHistoryKey, JSON.stringify(history));
  } catch {
    // Browser privacy settings can disable local storage; manual input remains available.
  }
}

function recoverySubmissionError(error: unknown): string {
  if (error instanceof ApiRequestError) {
    switch (error.code.toLowerCase()) {
      case 'storage_class_mapping_required':
        return 'A StorageClass mapping is required for this target cluster. Open Advanced options and select the target StorageClass.';
      case 'original_namespace_confirmation_required':
        return 'Confirm that you understand the impact of restoring to the original namespace.';
      case 'service_nodeport_conflict':
        return 'A selected NodePort is already in use on the target cluster. Open Advanced options and choose a different port, or leave it automatic.';
      case 'restore_point_not_available':
        return 'The selected restore point is no longer available. Refresh the restore point list and choose another point.';
      case 'source_namespace_not_in_restore_point':
        return 'A selected namespace is not included in this restore point. Refresh the restore point and select namespaces contained in that backup.';
      case 'active_drill_task_exists':
      case 'active_recovery_task_exists':
        return 'A recovery task is already running for this protection plan. Wait for it to finish before starting another task.';
      default:
        return error.message || 'The recovery task could not be started.';
    }
  }
  return error instanceof Error ? error.message : 'The recovery task could not be started.';
}

function sourceMeta(type: RecoveryWizardConfig['sourceType']) {
  if (type === 'snapshot') {
    return {
      title: 'Recovery point',
      desc: 'Restore application resources and data from a recovery point.',
      icon: ShieldCheck,
    };
  }
  return {
    title: 'Recovery point',
    desc: 'Restore application resources and data from the backup repository.',
    icon: Cloud,
  };
}

function targetMeta(type: RecoveryWizardConfig['targetMode'], mode: RecoveryWizardMode) {
  if (type === 'sandbox') {
    return {
      title: 'Sandbox Drill',
      desc: 'Recover into an isolated validation namespace without changing service routing.',
      risk: 'Production-safe',
      namespaceHint: 'Generated drill namespace',
      icon: ShieldCheck,
    };
  }
  if (type === 'crossCluster') {
    return {
      title: mode === 'drill' ? 'Cross-cluster Drill' : 'Cross-cluster Takeover',
      desc: 'Recover into the prepared DR cluster and validate cluster-to-cluster readiness.',
      risk: mode === 'drill' ? 'DR readiness check' : 'Routing cutover required',
      namespaceHint: 'Target cluster namespace',
      icon: Target,
    };
  }
  return {
    title: 'Restore In Place',
    desc: 'Recover into the original namespace. Use only for controlled rollback.',
    risk: 'Overwrite risk',
    namespaceHint: 'Original namespace',
    icon: GitBranch,
  };
}

function pointSourceType(point: RecoveryPoint): RecoveryWizardConfig['sourceType'] {
  return point.type.toLowerCase().includes('local') ? 'snapshot' : 'export';
}

function inferTargetMode(
  targetCluster: string,
  namespaceMode: RecoveryWizardConfig['namespaceMode'],
  currentClusterName: string,
): RecoveryWizardConfig['targetMode'] {
  if (targetCluster !== currentClusterName) return 'crossCluster';
  return namespaceMode === 'original' ? 'inPlace' : 'sandbox';
}

function targetBehaviorPatch(
  targetMode: RecoveryWizardConfig['targetMode'],
  namespaceMode: RecoveryWizardConfig['namespaceMode'],
): Pick<RecoveryWizardConfig, 'conflictPolicy' | 'useTransforms' | 'transformPreset'> {
  return {
    conflictPolicy: namespaceMode === 'generated' ? 'replace' : 'skip',
    useTransforms: targetMode !== 'inPlace',
    transformPreset: targetMode === 'crossCluster' ? 'migration' : targetMode === 'sandbox' ? 'drill' : 'none',
  };
}

export function RecoveryWizardModal(props: Props) {
  const {
    open,
    mode,
    app,
    profile,
    currentClusterName,
    points,
    clusterOptions,
    config,
    setConfig,
    onClose,
    onSubmit,
    submitting = false,
	readinessBlockers = 0,
    loadContents,
  } = props;

  const [wizardStep, setWizardStep] = React.useState(0);
  const [preparation, setPreparation] = React.useState([false, false, false]);
  const preparationReady = preparation.every(Boolean);
  const drillStep = wizardStep - (mode === 'takeover' ? 1 : 0);
  const wizardSteps = mode === 'takeover' ? [['Preparation', 'Operational readiness'], ['Restore', 'Point and scope'], ['Target', 'Cluster and namespace'], ['Review', 'Confirm recovery']] : drillSteps;
  const contentRequest = React.useRef(0);
  const inspectedPoint = React.useRef('');
  useEffect(() => { if (open) { setWizardStep(0); setPreparation([false, false, false]); inspectedPoint.current = ''; } return () => { contentRequest.current++; }; }, [open]);

  const [advancedOpen, setAdvancedOpen] = React.useState(false);
  const [contents, setContents] = React.useState<BackupContentResource[]>([]);
  const [contentsLoading, setContentsLoading] = React.useState(false);
  const [contentsError, setContentsError] = React.useState('');
  const [imageMappingHistory, setImageMappingHistory] = React.useState<Record<string, string[]>>({});
  const [submitError, setSubmitError] = React.useState('');
  const [cachePreview, setCachePreview] = React.useState<ClusterCacheSettingsPreview | null>(null);
  const [cachePreviewLoading, setCachePreviewLoading] = React.useState(false);
  const [cacheSettingsOpen, setCacheSettingsOpen] = React.useState(false);
  const [cacheRefreshKey, setCacheRefreshKey] = React.useState(0);
  const submitErrorRef = React.useRef<HTMLDivElement>(null);
  const submittingRef = React.useRef(false);

  useEffect(() => {
    if (open) {
      setImageMappingHistory(readImageMappingHistory());
      setSubmitError('');
      { setContents([]); setContentsLoading(false); setContentsError(''); setAdvancedOpen(false); }
    }
  }, [open]);

  useEffect(() => {
    setSubmitError('');
  }, [config]);

  const currentClusterOption = clusterOptions.find(item => item.name === currentClusterName) || clusterOptions.find(item => item.isCurrent);
  const currentTargetClusterName = currentClusterOption?.name || currentClusterName;
  const configuredTargetCluster = app.targetCluster || '';
  const source = sourceMeta(config.sourceType);
  const sourceNamespaces = (app.namespace || app.name).split(',').map(value => value.trim()).filter(Boolean);
  const sourceNamespaceLabel = sourceNamespaces.join(', ');
  const sourceNamespace = sourceNamespaces[0] || app.name;
  const generatedNamespace = mode === 'drill' ? `${sourceNamespace}-drill` : `${sourceNamespace}-restore`;
  const targetClusterOption = clusterOptions.find(item => item.name === config.targetCluster);
  const effectiveCache = cachePreview ? confirmedCacheObservation(cachePreview.settings, cachePreview.observed, cachePreview.task) : null;
  const targetCacheSettings = effectiveCache?.phase === 'applied' ? effectiveCache : null;

  useEffect(() => {
    if (!open || mode !== 'drill' || drillStep !== 1 || !targetClusterOption?.id) {
      setCachePreview(null);
      return;
    }
    let cancelled = false;
    setCachePreviewLoading(true);
    void apiGet<ClusterCacheSettingsPreview>(`/api/v1/clusters/${encodeURIComponent(targetClusterOption.id)}/cache-settings`)
      .then(result => { if (!cancelled) setCachePreview(result); })
      .catch(() => { if (!cancelled) setCachePreview(null); })
      .finally(() => { if (!cancelled) setCachePreviewLoading(false); });
    return () => { cancelled = true; };
  }, [open, mode, drillStep, targetClusterOption?.id, cacheRefreshKey]);
  const restorePointUnavailable = Boolean(contentsError && /restore.?point.?not.?found|no longer available/i.test(contentsError));
  const packageNamespaces = recoveryPackageNamespaces(contents);
  const availableRestoreNamespaces = packageNamespaces.length > 0 ? packageNamespaces : (config.restoreNamespaces || []).filter(Boolean);
  const selectedRestoreNamespaces = (config.restoreNamespaces || availableRestoreNamespaces).filter(namespace => availableRestoreNamespaces.includes(namespace));
  const mergedRestorePackage = availableRestoreNamespaces.length > 1;
  const advancedOptions = recoveryAdvancedOptions(contents, selectedRestoreNamespaces, mergedRestorePackage);
  const { storageClasses: backupStorageClasses, images: backupImages, servicePorts: backupServicePorts } = advancedOptions;
  const submittedConfig = { ...config, ...selectedAdvancedMappings(advancedOptions, config), restoreNamespaces: selectedRestoreNamespaces };
  const namespaceMappings = recoveryNamespaceMappings(selectedRestoreNamespaces, { ...config, restorePackageNamespaces: availableRestoreNamespaces }, mode === 'drill' ? 'drill' : 'restore');
  const targetNamespace = namespaceMappings[0]?.target || '';
  const namespaceMappingError = recoveryNamespaceMappingError(namespaceMappings);
  const restoresToOriginalNamespace = config.namespaceMode === 'original' || namespaceMappings.some(mapping => mapping.source === mapping.target);
  const nodePortEntries = Object.entries(submittedConfig.serviceNodePortMappings || {});
  const nodePortError = nodePortEntries.find(([, port]) => !Number.isInteger(port) || port < 30000 || port > 32767)
    || (new Set(nodePortEntries.map(([, port]) => port)).size !== nodePortEntries.length ? ['duplicate', 0] as [string, number] : undefined);
  const submissionBlocker = !config.pointId
    ? 'Select a restore point before starting recovery.'
    : !config.targetCluster
      ? 'Select a target cluster before starting recovery.'
      : targetClusterOption && !targetClusterOption.compatible
        ? clusterCompatibilityMessage(currentClusterOption?.clusterType)
      : !targetNamespace.trim()
        ? 'Enter a target namespace before starting recovery.'
        : nodePortError
          ? (nodePortError[0] === 'duplicate' ? 'Each Service must use a different NodePort.' : 'NodePort must be an integer between 30000 and 32767.')
          : restorePointUnavailable
            ? 'The selected restore point is no longer available. Refresh the restore point list and choose another point.'
            : restoresToOriginalNamespace && !config.originalNamespaceConfirmed
              ? 'Confirm that you understand the impact of restoring to the original namespace.'
              : readinessBlockers > 0 && !config.forceProceed
                ? `Resolve the ${readinessBlockers} blocking readiness finding${readinessBlockers === 1 ? '' : 's'}, or confirm that you want to proceed.`
                : '';
  const pointsBySource = {
    snapshot: points.filter(point => pointSourceType(point) === 'snapshot'),
    export: points.filter(point => pointSourceType(point) === 'export'),
  };
  const sourcePoints = pointsBySource[config.sourceType];

  useEffect(() => {
    if (!advancedOpen || !config.contentCatalogLoaded || backupStorageClasses.length === 0) return;
    const targetStorageClasses = new Set((targetClusterOption?.storageClasses || []).map(item => item.name));
    const next = { ...(config.storageClassMappings || {}) };
    let changed = false;
    backupStorageClasses.forEach(source => {
      if (!next[source] && targetStorageClasses.has(source)) {
        next[source] = source;
        changed = true;
      }
    });
    if (changed) updateConfig({ storageClassMappings: next });
  }, [backupStorageClasses.join('\u0000'), config.contentCatalogLoaded, config.targetCluster, advancedOpen, mode]);

  const updateConfig = (patch: Partial<RecoveryWizardConfig>) => {
    setConfig(prev => (prev ? { ...prev, ...patch } : prev));
  };

  const loadCustomResources = async () => {
    if (!config.pointId || !loadContents) return false;
    const request = ++contentRequest.current;
    setContentsLoading(true); setContentsError('');
    updateConfig({ contentCatalogLoaded: false, persistentDataExpected: false, forceStart: false });
    try {
      const result = await loadContents(config.pointId);
      if (request !== contentRequest.current) return false;
      const resources = result.resources || [];
      setContents(resources);
      const namespaces = recoveryPackageNamespaces(resources);
      updateConfig({ contentCatalogLoaded: true, persistentDataExpected: resources.some(item => ['PersistentVolumeClaim', 'PersistentVolume', 'VolumeSnapshot'].includes(item.kind)), restorePackageNamespaces: namespaces.length > 0 ? namespaces : config.restorePackageNamespaces, restoreNamespaces: namespaces.length > 0 ? namespaces : config.restoreNamespaces });
      return true;
    } catch (error) {
      if (request !== contentRequest.current) return false;
      setContents([]);
      updateConfig({ contentCatalogLoaded: false });
      setContentsError(error instanceof Error ? error.message : 'Restore point contents could not be loaded.');
      return false;
    } finally {
      if (request === contentRequest.current) setContentsLoading(false);
    }
  };

  const uniqueContents = Array.from(recoveryApplicationResources(contents).reduce((items, item) => {
    const identity = [item.apiVersion, item.kind, item.namespace || '', item.name].join('|');
    if (!items.has(identity)) items.set(identity, item);
    return items;
  }, new Map<string, BackupContentResource>()).values());
  const resourceGroups = Array.from(uniqueContents.reduce((groups, item) => {
    const resourceKey = item.resource ? `${item.resource}${item.group ? `.${item.group}` : ''}` : item.kind;
    const key = `${item.apiVersion}|${resourceKey}|${item.clusterScoped ? 'cluster' : 'namespace'}`;
    const current = groups.get(key) || { key, resourceKey, apiVersion: item.apiVersion, kind: item.kind, clusterScoped: item.clusterScoped, count: 0 };
    current.count += 1; groups.set(key, current); return groups;
  }, new Map<string, { key: string; resourceKey: string; apiVersion: string; kind: string; clusterScoped: boolean; count: number }>()).values()).sort((a, b) => a.kind.localeCompare(b.kind));
  const restoreNamespaceOptions = resourceGroups
    .filter(group => !group.clusterScoped)
    .map(group => ({ key: group.resourceKey, label: group.kind, detail: group.apiVersion, count: group.count }));

  const restoreSelection: ScopedResourceSelection = config.resourceSelection || { mode: 'all', namespaceScoped: [], clusterScoped: [] };
  const updateRestoreSelection = (selection: ScopedResourceSelection) => {
    const excluded = selection.mode === 'exclude' ? selection.namespaceScoped : [];
    updateConfig({
      resourceSelection: selection,
      // Drill custom mode is exclusion-based: checked resource types map
      // directly to Velero excludedResources. An empty custom selection is
      // therefore equivalent to Default and preserves Velero's resource
      // closure for filesystem volume restores.
      includedResources: [],
      excludedResources: excluded,
      includeClusterScoped: false,
    });
  };

  const updateMapping = (field: 'storageClassMappings' | 'imageMappings', source: string, target: string) => {
    const next = { ...(config[field] || {}) };
    const normalized = target.trim();
    // A cross-cluster drill requires an explicit StorageClass decision even
    // when both clusters use the same class name. Keep that identity mapping
    // in the request; only image mappings treat source === target as a no-op.
    if (normalized && (field === 'storageClassMappings' || normalized !== source)) next[source] = normalized;
    else delete next[source];
    updateConfig({ [field]: next } as Partial<RecoveryWizardConfig>);
  };
  const updateNodePort = (service: string, value: string) => {
    const next = { ...(config.serviceNodePortMappings || {}) };
    const port = Number(value);
    if (value.trim() && Number.isInteger(port)) next[service] = port; else delete next[service];
    updateConfig({ serviceNodePortMappings: next });
  };

  const choosePoint = (point: RecoveryPoint) => {
    if (point.id !== config.pointId) {
      contentRequest.current++; inspectedPoint.current = ''; setContents([]); setContentsError(''); setContentsLoading(false);
    }
    updateConfig({
      ...(point.id !== config.pointId ? { contentCatalogLoaded:false, resourceSelection:{mode:'all' as const, namespaceScoped:[], clusterScoped:[]}, excludedResources:[], includedResources:[], storageClassMappings:{}, imageMappings:{}, serviceNodePortMappings:{} } : {}),
      pointId: point.id,
      sourceType: pointSourceType(point),
      storageProfileMode: pointSourceType(point) === 'snapshot' ? 'original' : config.storageProfileMode,
      alternateProfileId: pointSourceType(point) === 'snapshot' ? '' : config.alternateProfileId,
    });
  };

  useEffect(() => {
    if (config.sourceType !== 'snapshot') return;
    const nextPoint = points.find(point => pointSourceType(point) === 'export');
    updateConfig({
      sourceType: 'export',
      pointId: nextPoint?.id || '',
    });
  }, [config.sourceType, mode, points]);

  const chooseTargetCluster = (targetCluster: string) => {
    if (targetCluster === config.targetCluster) return;
    const targetMode = inferTargetMode(targetCluster, config.namespaceMode, currentTargetClusterName);
    updateConfig({
      targetCluster,
      storageClassMappings: {},
      imageMappings: {},
      serviceNodePortMappings: {},
      forceProceed: false,
      targetMode,
      originalNamespaceConfirmed: false,
      ...targetBehaviorPatch(targetMode, config.namespaceMode),
    });
  };

  const chooseNamespaceMode = (namespaceMode: RecoveryWizardConfig['namespaceMode']) => {
    const targetMode = inferTargetMode(config.targetCluster, namespaceMode, currentTargetClusterName);
    updateConfig({
      namespaceMode,
      targetMode,
      targetNamespace: namespaceMode === 'original' ? sourceNamespace : namespaceMode === 'generated' ? generatedNamespace : config.targetNamespace,
      originalNamespaceConfirmed: false,
      ...targetBehaviorPatch(targetMode, namespaceMode),
    });
  };

  const updateTargetNamespace = (targetNamespace: string) => {
    const namespaceMode: RecoveryWizardConfig['namespaceMode'] = 'custom';
    const targetMode = inferTargetMode(config.targetCluster, namespaceMode, currentTargetClusterName);
    updateConfig({
      namespaceMode,
      targetNamespace,
      targetMode,
      originalNamespaceConfirmed: false,
      ...targetBehaviorPatch(targetMode, namespaceMode),
    });
  };

  const chooseCloneMode = () => {
    const targetMode = inferTargetMode(config.targetCluster, 'generated', currentTargetClusterName);
    updateConfig({
      namespaceMode: 'generated',
      targetMode,
      targetNamespace: generatedNamespace,
      restoreMode: 'full',
      conflictPolicy: 'replace',
      originalNamespaceConfirmed: false,
      useTransforms: targetMode !== 'inPlace',
      transformPreset: targetMode === 'crossCluster' ? 'migration' : 'drill',
    });
  };

  const chooseFullOriginalMode = () => {
    const targetMode = inferTargetMode(config.targetCluster, 'original', currentTargetClusterName);
    updateConfig({
      namespaceMode: 'original',
      targetMode,
      targetNamespace: sourceNamespace,
      restoreMode: 'full',
      conflictPolicy: 'replace',
      originalNamespaceConfirmed: false,
      useTransforms: targetMode !== 'inPlace',
      transformPreset: targetMode === 'crossCluster' ? 'migration' : 'none',
    });
  };

  useEffect(() => {
    if (!open || drillStep < 0 || !config.pointId || inspectedPoint.current === config.pointId) return;
    inspectedPoint.current = config.pointId;
    void loadCustomResources();
  }, [open, mode, drillStep, config.pointId]);

  const scopeBlocker = mergedRestorePackage ? '' : drillScopeError(restoreSelection.mode, restoreSelection.namespaceScoped, restoreNamespaceOptions.map(item => item.key), config.contentCatalogLoaded, contentsLoading, contentsError);
  const namespaceBlocker = availableRestoreNamespaces.length > 0 && selectedRestoreNamespaces.length === 0 ? 'Select at least one namespace to restore.' : '';
  const stepBlocker = drillStep < 0 ? (preparationReady ? '' : 'Confirm all takeover preparation items before continuing.') : drillStep === 0
    ? (!config.pointId || !sourcePoints.some(point => point.id === config.pointId)
      ? 'Select an available restore point.'
      : namespaceBlocker || scopeBlocker || (nodePortError ? 'Each NodePort must be unique and between 30000 and 32767.' : ''))
    : drillStep === 1
      ? (!targetClusterOption || !targetClusterOption.compatible
        ? 'Select a compatible target cluster.'
        : namespaceMappingError
          || (restoresToOriginalNamespace && !config.originalNamespaceConfirmed
            ? 'Confirm the original namespace restore risk.'
            : ''))
      : '';
  const goNext = () => { if (stepBlocker) { setSubmitError(stepBlocker); return; } setSubmitError(''); setWizardStep(step => Math.min(wizardSteps.length - 1, step + 1)); };
  const selectedPoint = points.find(point => point.id === config.pointId);
  const excludedTypes = restoreNamespaceOptions.filter(item => restoreSelection.namespaceScoped.includes(item.key));

  const submitLabel = mode === 'drill' ? 'Start Drill' : 'Start takeover';
  const title = mode === 'drill' ? 'DR Drill' : 'DR Takeover';
  const HeaderIcon = mode === 'drill' ? ShieldCheck : Target;

  return (
    <AnimatePresence>
      {open && (
        <div className="hbdr-protect-modal hbdr-protect-wizard-backdrop">
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="hbdr-protect-backdrop"
            onClick={() => { if (!submitting) onClose(); }}
          />
          <motion.div
            initial={{ opacity: 0, x: 32 }}
            animate={{ opacity: 1, x: 0 }}
            exit={{ opacity: 0, x: 32 }}
            transition={{ duration: 0.18, ease: 'easeOut' }}
            className="hbdr-protect-wizard hbdr-recovery-dialog hbdr-drill-wizard" role="dialog" aria-modal="true" aria-label={title}
          >
            <div className="hbdr-protect-wizard-header">
              <div className="hbdr-protect-title-wrap">
                <div className="hbdr-protect-title-icon"><HeaderIcon size={22} /></div>
                <div>
                  <h3>{title}</h3>
                  <span><em className="hbdr-protect-target">{sourceNamespaceLabel}</em></span>
                </div>
              </div>
              <div className="hbdr-protect-header-actions">
                <button type="button" onClick={onClose} disabled={submitting} aria-label="Close recovery wizard"><X size={18} /></button>
              </div>
            </div>

            <div className="hbdr-protect-wizard-body">
              {<nav className="hbdr-protect-wizard-steps" aria-label={`${mode === 'drill' ? 'Drill' : 'Takeover'} steps`}>{wizardSteps.map(([label,detail],index) => <button key={label} type="button" className={wizardStep === index ? 'is-current' : ''} disabled={submitting || index > wizardStep} onClick={() => {setWizardStep(index);setSubmitError('');}} aria-current={wizardStep === index ? 'step' : undefined}><span>{index+1}</span><span><strong>{label}</strong><small>{detail}</small></span></button>)}</nav>}
            <div className="hbdr-protect-wizard-content hbdr-recovery-body">
              {drillStep > 0 && <div className="hbdr-drill-step-heading"><h3>{drillSteps[drillStep][0]}</h3><p>{['Choose the backup and restore scope.','Choose where to restore the application.','Confirm the settings before starting recovery.'][drillStep]}</p></div>}
              {mode === 'takeover' && drillStep < 0 && <section className="hbdr-takeover-preparation">
                <div className="hbdr-takeover-preparation-heading"><h3>Prepare for takeover</h3><span>Operations · Required</span></div>
                <p>Complete the safety checks and prepare the handover plan before restoring the application.</p>
                <div className="hbdr-takeover-preparation-checks">{[
                  ['Isolate the source', 'Stop or fence the source application to prevent dual writes. An unreachable cluster does not prove the source business has stopped.'],
                  ['Check the target environment', 'Confirm compute, storage, networking and application dependencies. Recovered workloads must not unintentionally access active production dependencies.'],
                  ['Prepare validation and traffic switching', 'Assign operators, prepare business checks, and confirm DNS / load balancer access and rollback steps. Validate and switch traffic only after recovery.'],
                ].map(([label, detail], index) => <label key={label}><input type="checkbox" checked={preparation[index]} disabled={submitting} onChange={event => setPreparation(previous => previous.map((value, position) => position === index ? event.target.checked : value))} /><span><strong>{label}</strong><small>{detail}</small></span></label>)}</div>
                <div className="hbdr-takeover-preparation-notice"><strong>Manual confirmation, not automatic detection</strong><span>Operations performs source isolation, business validation and traffic switching. HyperCDR restores the environment. Do not switch traffic yet.</span></div>
              </section>}
              <div className={`hbdr-recovery-single-page${drillStep === 0 ? ' hbdr-drill-restore-content' : ''}`}>
                <div className="hbdr-protect-section" hidden={drillStep !== 0}>
                  <div className="hbdr-protect-section-title">
                    <strong>Restore point</strong>
                  </div>

                  <div className="hbdr-recovery-point-picker">
                    <label>
                      <RecoverySelect
                        aria-label="Restore point"
                        value={config.pointId}
                        onChange={event => {
                          const point = sourcePoints.find(item => item.id === event.target.value);
                          if (point) choosePoint(point);
                        }}
                        disabled={sourcePoints.length === 0}
                      >
                        {sourcePoints.length === 0 && <option value="">No {source.title} available</option>}
                        {sourcePoints.map(point => (
                          <option key={point.id} value={point.id}>
                            {point.time}
                          </option>
                        ))}
                      </RecoverySelect>
                    </label>
                  </div>
                </div>

                {drillStep === 0 && availableRestoreNamespaces.length > 0 && <section className="hbdr-protect-section hbdr-drill-namespace-selection"><div className="hbdr-protect-section-title"><strong>Namespaces</strong><span aria-live="polite">{selectedRestoreNamespaces.length} selected</span></div><div className="hbdr-drill-namespace-choices">{availableRestoreNamespaces.map(namespace => <label key={namespace}><input type="checkbox" checked={selectedRestoreNamespaces.includes(namespace)} disabled={availableRestoreNamespaces.length === 1} onChange={event => updateConfig({ restoreNamespaces: event.target.checked ? [...selectedRestoreNamespaces, namespace] : selectedRestoreNamespaces.filter(item => item !== namespace) })} /><span>{namespace}</span></label>)}</div></section>}

                <div className="hbdr-protect-section hbdr-recovery-target-panel" hidden={drillStep !== 1}>
                  <div className="hbdr-recovery-target-layout">
                    <div className="hbdr-recovery-target-main">
                      <div className="hbdr-recovery-target-section hbdr-recovery-cluster-field">
                        <div className="hbdr-recovery-target-section">
                          <label className="hbdr-recovery-plain-field">
                            <span>Target cluster</span>
                            <RecoverySelect
                              aria-label="Target cluster"
                              aria-describedby="hbdr-recovery-target-compatibility"
                              value={config.targetCluster}
                              onChange={event => chooseTargetCluster(event.target.value)}
                            >
                              {clusterOptions.map(cluster => (
                                <option key={cluster.id} value={cluster.name} disabled={!cluster.compatible}>
                                  {!cluster.compatible ? 'Unavailable — ' : ''}{cluster.name}{cluster.name === currentTargetClusterName ? ' / Current' : ''}{cluster.name === configuredTargetCluster ? ' / Configured target' : ''}{!cluster.compatible ? ' · incompatible type' : ''}
                                </option>
                              ))}
                            </RecoverySelect>
                          </label>
                        {mode === 'drill' && <div className="hbdr-recovery-cluster-cache" aria-live="polite">
                          <div className="hbdr-recovery-cluster-cache-content">
                            {cachePreviewLoading ? <span className="hbdr-recovery-cluster-cache-loading">Loading Drill data cache status…</span> : targetCacheSettings?.drillEnabled ? <>
                              <span className="hbdr-recovery-cluster-cache-copy"><strong>Drill data cache <em className="is-enabled">· Enabled</em></strong><span className="hbdr-recovery-cluster-cache-details">{targetCacheSettings.drillMaxGiB} GB per node · {targetCacheSettings.drillPath}</span></span>
                              <button type="button" className="hbdr-recovery-cluster-cache-action" onClick={() => setCacheSettingsOpen(true)}>Manage</button>
                            </> : <>
                              <span className="hbdr-recovery-cluster-cache-copy"><strong>Drill data cache <em className="is-disabled">· Disabled</em></strong><span className="hbdr-recovery-cluster-cache-details is-warning">Repeated Drill data cannot be reused</span></span>
                              <button type="button" className="hbdr-recovery-cluster-cache-action is-primary" onClick={() => setCacheSettingsOpen(true)}>Enable cache</button>
                            </>}
                          </div>
                        </div>}
                        </div>
                        {clusterOptions.some(cluster => !cluster.compatible) && <p id="hbdr-recovery-target-compatibility" className="hbdr-config-compatibility-note"><span aria-hidden="true">!</span><span><strong>Some targets are unavailable.</strong> {clusterCompatibilityMessage(currentClusterOption?.clusterType)}</span></p>}
                      </div>

                      <div className="hbdr-recovery-target-section">
                        <div className="hbdr-recovery-target-section-head">
                          <strong>Recovery mode</strong>
                        </div>
                        <div className="hbdr-recovery-namespace-options">
                          <button type="button" aria-pressed={config.namespaceMode !== 'original'} onClick={chooseCloneMode} className={config.namespaceMode !== 'original' ? 'is-active' : ''}>
                            <ShieldCheck size={16} />
                            <span>
                              <strong>Clone to new namespace</strong>
                            </span>
                            <i>{config.namespaceMode !== 'original' && <Check size={11} />}</i>
                          </button>
                          <button type="button" aria-pressed={config.namespaceMode === 'original' && config.restoreMode === 'full'} onClick={chooseFullOriginalMode} className={config.namespaceMode === 'original' && config.restoreMode === 'full' ? 'is-active' : ''}>
                            <GitBranch size={16} />
                            <span>
                              <strong>Full restore to original namespace</strong>
                            </span>
                            <i>{config.namespaceMode === 'original' && config.restoreMode === 'full' && <Check size={11} />}</i>
                          </button>
                        </div>
                        <div className="hbdr-recovery-namespace-mappings">
                          <span className="hbdr-recovery-mapping-heading">Namespace mapping</span>
                          {namespaceMappings.map(mapping => <div className="hbdr-recovery-namespace-mapping" key={mapping.source}>
                            <span className="hbdr-recovery-mapping-source" title={mapping.source}>{mapping.source}</span><span className="hbdr-recovery-mapping-arrow" aria-hidden="true">→</span>
                            {config.namespaceMode === 'original' ? <span title={mapping.target}>{mapping.target}</span> : <input
                              aria-label={`Target namespace for ${mapping.source}`}
                              value={mapping.target}
                              onChange={event => mergedRestorePackage ? updateConfig({ targetNamespaces: { ...config.targetNamespaces, [mapping.source]: event.target.value }, originalNamespaceConfirmed: false }) : updateTargetNamespace(event.target.value)}
                              placeholder="Target namespace"
                            />}
                          </div>)}
                        </div>
                        {restoresToOriginalNamespace && (
                          <div className="hbdr-recovery-danger-zone">
                            <AlertCircle size={17} />
                            <div>
                              <strong>Original namespace restore</strong>
                              <label className="hbdr-recovery-confirm-check">
                                <input
                                  type="checkbox"
                                  checked={config.originalNamespaceConfirmed}
                                  onChange={event => updateConfig({ originalNamespaceConfirmed: event.target.checked })}
                                />
                                <span>I understand this restore targets the original namespace and may affect existing resources.</span>
                              </label>
                            </div>
                          </div>
                        )}
                      </div>
                    </div>
                  </div>
                </div>

                <div className="hbdr-protect-section hbdr-recovery-scope-section" hidden={drillStep !== 0}>
                  <div className="hbdr-protect-section-title">
                    <strong>Restore scope</strong>
                    {mode !== 'drill' && <span>Choose the Kubernetes resource types restored from this point.</span>}
                  </div>
                  {mergedRestorePackage ? <div className="hbdr-drill-full-scope"><ShieldCheck size={16} /><span>All supported resources</span></div> : <ScopedResourceSelector
                    key={config.pointId}
                    detailedRestore
                    purpose="restore"
                    value={restoreSelection}
                    onChange={updateRestoreSelection}
                    disabled={contentsLoading || Boolean(contentsError)}
                    namespaceResources={restoreNamespaceOptions}
                    customResourcesLoaded={config.contentCatalogLoaded}
                    onRequestCustomResources={loadCustomResources}
                  />}
                  <div className={`hbdr-recovery-content-status-slot${contentsLoading ? ' is-loading' : ''}`} hidden={!contentsLoading && !contentsError} aria-live="polite">
                    {contentsLoading && <p className="hbdr-recovery-inline-status"><RefreshCw size={13} className="animate-spin" /> Reading the selected restore point…</p>}
                  </div>
                  {contentsError && (
                    <div className="hbdr-recovery-content-failure">
                      <p className="hbdr-recovery-inline-error">{restorePointUnavailable
                        ? 'Selected restore point is no longer available. Refresh the restore point list and select another restore point.'
                        : `Restore scope unavailable: ${contentsError}.`}</p>
                      {!restorePointUnavailable && <button type="button" onClick={() => { void loadCustomResources(); }}><RefreshCw size={12} />Retry content inspection</button>}
                    </div>
                  )}
                </div>

                <div className={`hbdr-protect-section hbdr-recovery-advanced${advancedOpen ? ' is-open' : ''}`} hidden={drillStep !== 1}>
                  <label className="hbdr-recovery-advanced-toggle">
                    <span className="hbdr-recovery-advanced-heading"><SlidersHorizontal size={15} aria-hidden="true" /><strong>Advanced options</strong><em>Optional</em></span>
                    <input
                      type="checkbox"
                      checked={advancedOpen}
                      disabled={!targetClusterOption || !targetClusterOption.compatible}
                      aria-expanded={advancedOpen}
                      onChange={event => {
                        const nextOpen = event.target.checked;
                        setAdvancedOpen(nextOpen);
                        if (!nextOpen) updateConfig({ storageClassMappings:{}, imageMappings:{}, serviceNodePortMappings:{} });
                        // Advanced mappings depend on the restore-point catalog, but
                        // keep that inspection lazy so opening the wizard stays fast.
                        if (nextOpen && !config.contentCatalogLoaded && !contentsLoading) {
                          void loadCustomResources();
                        }
                      }}
                      aria-label="Enable advanced options"
                    />
                  </label>
                  {advancedOpen && (
                    <div className="hbdr-recovery-advanced-content">
                      {contentsLoading && (
                        <div className="hbdr-recovery-advanced-loading" role="status" aria-live="polite">
                          <RefreshCw size={15} className="animate-spin" />
                          <span>
                            <strong>Loading advanced options…</strong>
                            <em>Inspecting the selected restore point for mappings and service ports.</em>
                          </span>
                        </div>
                      )}
                      <section>
                        <header><strong>Environment mappings</strong><span>Leave blank to preserve the value stored in the backup.</span></header>
                        {backupStorageClasses.map(source => <label className="hbdr-recovery-mapping" key={`sc-${source}`}><span>StorageClass <b>{source}</b></span><RecoverySelect value={config.storageClassMappings?.[source] || ''} onChange={event => updateMapping('storageClassMappings', source, event.target.value)}><option value="">Keep original</option>{(targetClusterOption?.storageClasses || []).map(item => <option key={item.name} value={item.name}>{item.name}</option>)}</RecoverySelect></label>)}
                        {backupImages.map((source, index) => <label className="hbdr-recovery-image-mapping" key={`image-${source}`}>
                          <span><em>Source image</em><b title={source}>{source}</b></span>
                          <span><em>Target image</em><input list={`hbdr-image-history-${index}`} autoComplete="off" title={config.imageMappings?.[source] || ''} value={config.imageMappings?.[source] || ''} onChange={event => updateMapping('imageMappings', source, event.target.value)} placeholder="Keep original image" />
                            <datalist id={`hbdr-image-history-${index}`}>{(imageMappingHistory[source] || []).map(value => <option key={value} value={value} />)}</datalist>
                          </span>
                        </label>)}
                        {config.contentCatalogLoaded && backupStorageClasses.length === 0 && backupImages.length === 0 && <p className="hbdr-recovery-muted">No StorageClass or container image references were found in the inspected backup.</p>}
                        {!config.contentCatalogLoaded && <p className="hbdr-recovery-muted">Mappings are unavailable until restore point content inspection succeeds.</p>}
                      </section>
                      {backupServicePorts.length > 0 && <section>
                          <header><strong>Service NodePort mappings</strong><span>Set the external port exposed by each restored Service, or leave it automatic.</span></header>
                          <div className="hbdr-recovery-nodeport-list">
                            <div className="hbdr-recovery-nodeport-head" aria-hidden="true">
                              <span>Service</span><span>Service port</span><span>Source NodePort</span><span>Target NodePort</span>
                            </div>
                            {backupServicePorts.map(port => {
                              const protocol = port.protocol || 'TCP';
                              return <label className="hbdr-recovery-nodeport-row" key={`nodeport-${port.key}`}>
                                <span className="hbdr-recovery-nodeport-service"><strong title={`${port.namespace}/${port.service}`}>{mergedRestorePackage ? `${port.namespace}/${port.service}` : port.service}</strong>{port.name && <em>{port.name}</em>}</span>
                                <span className="hbdr-recovery-nodeport-value"><b>{port.port}</b><em>{protocol}</em></span>
                                <span className="hbdr-recovery-nodeport-current">{port.nodePort || <em>None</em>}</span>
                                <span className="hbdr-recovery-nodeport-input"><input aria-label={`Target NodePort for ${port.namespace}/${port.service} service port ${port.port}`} type="number" min={30000} max={32767} placeholder="Automatic" value={config.serviceNodePortMappings?.[port.key] ?? ''} onChange={event => updateNodePort(port.key, event.target.value)} /></span>
                              </label>;
                            })}
                          </div>
                          <p className="hbdr-recovery-nodeport-note">Valid range: 30000–32767. Automatic lets Kubernetes choose an available port.</p>
                          {nodePortError && <p className="hbdr-recovery-inline-error">{nodePortError[0] === 'duplicate' ? 'Each Service must use a different NodePort.' : 'NodePort must be an integer between 30000 and 32767.'}</p>}
                        </section>}
                      <section>
                        <header><strong>Validation</strong><span>These checks run after Kubernetes resources and persistent data are restored.</span></header>
                        <label className="hbdr-recovery-confirm-check"><input type="checkbox" checked={mode === 'drill' ? !config.waitForWorkloads : config.waitForWorkloads} onChange={event => updateConfig({ waitForWorkloads: mode === 'drill' ? !event.target.checked : event.target.checked })} /><span>{mode === 'drill' ? 'Skip waiting for workloads to be ready' : 'Wait for workloads and pods to become ready'}</span></label>
                        {mode !== 'drill' && <label className="hbdr-recovery-confirm-check"><input type="checkbox" checked={config.runValidation} onChange={event => updateConfig({ runValidation: event.target.checked })} /><span>Run application validation</span></label>}
                      </section>
                    </div>
                  )}
                </div>

                {cacheSettingsOpen && targetClusterOption && <ClusterCacheSettingsDrawer clusterId={targetClusterOption.id} name={targetClusterOption.name} onClose={() => setCacheSettingsOpen(false)} onSaved={() => { setCacheRefreshKey(value => value + 1); }} />}

                {mode === 'takeover' && drillStep === 2 && <div className="hbdr-takeover-preparation-notice"><strong>Preparation confirmed · Recovery only</strong><span>After recovery, open Recovery Status to complete business validation, traffic switching and source isolation recheck, then complete takeover. This does not switch traffic automatically.</span></div>}
                {drillStep === 2 && <div className="hbdr-protect-review-groups hbdr-drill-review">
                  <section><h4><span>1</span>Restore</h4><dl><div><dt>Source cluster</dt><dd>{currentClusterName}</dd></div><div><dt>Namespace{selectedRestoreNamespaces.length > 1 ? 's' : ''}</dt><dd>{selectedRestoreNamespaces.join(', ') || sourceNamespace}</dd></div><div><dt>Restore point</dt><dd>{selectedPoint?.time || config.pointId}</dd></div><div><dt>Restore scope</dt><dd>{restoreSelection.mode === 'all' ? 'Default' : 'Custom'}<small>{restoreSelection.mode === 'all' ? 'Restore all namespace-scoped resource types. Cluster-scoped resources are excluded.' : `Restore namespace-scoped resource types except the ${excludedTypes.length} excluded types below. Cluster-scoped resources are excluded.`}</small>{restoreSelection.mode !== 'all' && <small>Excluded types: {excludedTypes.map(item => item.label).join(', ') || 'None'}</small>}</dd></div></dl></section>
                  <section><h4><span>2</span>Target</h4><dl><div><dt>Cluster</dt><dd>{config.targetCluster}</dd></div><div><dt>Namespace mapping</dt><dd className="hbdr-review-mappings">{namespaceMappings.map(mapping => <span className="hbdr-review-namespace-mapping" key={mapping.source}><span className="hbdr-review-mapping-source">{mapping.source}</span><span className="hbdr-review-mapping-arrow" aria-hidden="true">→</span><span className="hbdr-review-mapping-target">{mapping.target}</span></span>)}</dd></div><div><dt>Recovery mode</dt><dd>{restoresToOriginalNamespace ? 'Original namespace · Replace existing resources' : 'Clone to new namespace'}</dd></div><div><dt>Advanced options</dt><dd>{mode === 'drill' && !config.waitForWorkloads && <small>Skip waiting for workloads to be ready</small>}{advancedOpen ? <>Enabled
                      <div className="hbdr-review-mapping-group"><small>StorageClass mappings</small>{backupStorageClasses.length ? backupStorageClasses.map(source => <small className="hbdr-review-mapping-entry" key={source}>{source} → {config.storageClassMappings[source] || source}</small>) : <small className="hbdr-review-mapping-entry">None in backup</small>}</div>
                      <div className="hbdr-review-mapping-group"><small>Business image mappings</small>{backupImages.length ? backupImages.map(source => <small className="hbdr-review-mapping-entry" key={source}>{source} → {config.imageMappings[source] || 'Keep original'}</small>) : <small className="hbdr-review-mapping-entry">None in backup</small>}</div>
                      <div className="hbdr-review-mapping-group"><small>Service NodePorts</small>{backupServicePorts.length ? backupServicePorts.map(port => <small className="hbdr-review-mapping-entry" key={port.key}>{mergedRestorePackage ? `${port.namespace}/` : ''}{port.service}:{port.port} → {config.serviceNodePortMappings[port.key] || 'Automatic'}</small>) : <small className="hbdr-review-mapping-entry">None in selected namespaces</small>}</div>
                    </> : 'Not enabled'}</dd></div></dl></section>
                </div>}

                {submitError && (
                  <div ref={submitErrorRef} className="hbdr-recovery-submit-error" role="alert" aria-live="assertive">
                    <AlertCircle size={17} aria-hidden="true" />
                    <div>
                      <strong>Unable to start {mode === 'drill' ? 'drill' : 'takeover'}</strong>
                      <span>{submitError}</span>
                    </div>
                  </div>
                )}

              </div>
            </div>

            </div>
            <div className="hbdr-protect-wizard-footer">
              {readinessBlockers > 0 && drillStep === 2 && (
				<label className="hbdr-recovery-confirm-check" title={`${readinessBlockers} blocking readiness finding${readinessBlockers === 1 ? '' : 's'}`}>
				  <input type="checkbox" checked={config.forceProceed} onChange={event => updateConfig({ forceProceed: event.target.checked })} />
				  <span>I understand the identified risks and want to proceed anyway.</span>
				</label>
			  )}
              <span className="hbdr-drill-step-counter">Step {wizardStep + 1} of {wizardSteps.length}</span>
              <div className="hbdr-recovery-footer-actions">
              <button type="button" onClick={onClose} disabled={submitting}>Cancel</button>
              {wizardStep > 0 && <button type="button" disabled={submitting} onClick={() => {setWizardStep(step => step - 1);setSubmitError('');}}>Back</button>}
              {drillStep < 2 ? <button type="button" className="hbdr-protect-primary is-primary" disabled={submitting || contentsLoading || (drillStep < 0 && !preparationReady)} onClick={goNext}>Next</button> : <button
                type="button"
                className="hbdr-protect-primary is-primary"
                disabled={submitting}
                onClick={async () => {
                  if (submitting || submittingRef.current) return;
                  if ((mode === 'takeover' && !preparationReady) || submissionBlocker || (scopeBlocker || namespaceBlocker || namespaceMappingError)) {
                    setSubmitError((mode === 'takeover' && !preparationReady ? 'Confirm all takeover preparation items.' : '') || submissionBlocker || scopeBlocker || namespaceBlocker || namespaceMappingError);
                    window.requestAnimationFrame(() => submitErrorRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' }));
                    return;
                  }
                  setSubmitError('');
                  rememberImageMappings(config.imageMappings || {});
                  submittingRef.current = true;
                  try {
                    await onSubmit(submittedConfig);
                  } catch (error) {
                    const message = recoverySubmissionError(error);
                    setSubmitError(message);
                    window.requestAnimationFrame(() => submitErrorRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' }));
                  } finally {
                    submittingRef.current = false;
                  }
                }}
              >
                <Play size={15} />{submitting ? 'Submitting…' : submitLabel}
              </button>}
              </div>
            </div>
          </motion.div>
        </div>
      )}
    </AnimatePresence>
  );
}
