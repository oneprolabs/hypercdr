import type { SnapshotNamespaceCheck } from '../features/recovery/data-protection-model';

export type SnapshotStorageResult = {
  storageClass: string;
  driver?: string;
  snapshotClass: string;
  temporaryStorageClass?: string;
  temporaryFingerprint?: string;
  fingerprint?: string;
  status: string;
  completedAt: string;
  error?: string;
  cleanupError?: string;
  stages: { name: string; startedAt?: string; durationMillis: number; error?: string }[];
};

export type SnapshotStorageTask = {
  id: string;
  status: string;
  createdAt: string;
  errorMessage?: string;
  payload?: {
    selection?: { namespace: string; pvc: string; snapshotClass: string; temporaryParameters?: Record<string, string>; existingTemporaryClass?: string; newTemporaryClass?: string; deleteStorageClass?: string };
    storageClasses?: string[];
    snapshotStorageSavedAt?: string;
    snapshotStorageClearedAt?: string;
    storageValidation?: { currentStage?: string; stages?: SnapshotStorageResult["stages"]; results?: SnapshotStorageResult[] };
  };
};

type Volume = { namespace: string; name: string; reason?: string; provisioner?: string };
type BackupClassDetails = { parameters: Record<string, string> | null; owned: boolean; createdAt?: string | null };
type Group = { key: string; storageClass: string; driver: string; volumes: Volume[]; candidates: Record<string, string>; temporary: Record<string, string>; existing: Record<string, string>; supportsExisting: boolean; requiresBackupStorageClass: boolean; parameters: string; backupDetails: Record<string, BackupClassDetails> };

export const storageValidationTerminal = new Set(['succeeded', 'failed', 'canceled', 'cancelled']);

export function snapshotScopeIncludesPVCs(scope: { mode: string; namespaceScoped: string[] }, multiNamespace: boolean, included: string[] = [], excluded: string[] = []) {
  if (multiNamespace) return true;
  const hasPVC = (resources: string[]) => resources.includes('persistentvolumeclaims') || resources.includes('pvc') || resources.includes('*');
  if (scope.mode === 'custom') return hasPVC(scope.namespaceScoped);
  if (scope.mode === 'exclude') return !hasPVC(scope.namespaceScoped);
  return (included.length === 0 || hasPVC(included)) && !hasPVC(excluded);
}

function snapshotCandidates(value?: string): Record<string, string> {
  if (!value) return {};
  try {
    return Object.fromEntries(Object.entries(JSON.parse(value)).filter(([, fingerprint]) => typeof fingerprint === 'string' && fingerprint.length > 0)) as Record<string, string>;
  } catch {
    return {};
  }
}

function readBackupDetails(value?: string): Record<string, BackupClassDetails> {
  if (!value) return {};
  try {
    return JSON.parse(value) || {};
  } catch {
    return {};
  }
}

export function snapshotStorageRows(checks: SnapshotNamespaceCheck[], tasks: SnapshotStorageTask[]) {
  const groups = new Map<string, Group>();
  for (const check of checks) for (const volume of check.volumes) {
    const storageClass = volume.fields?.storageClass || '';
    const driver = volume.driver || '';
    const key = JSON.stringify([storageClass, driver]);
    const candidates = snapshotCandidates(volume.fields?.snapshotStorageCandidates);
    const existing = snapshotCandidates(volume.fields?.existingTemporaryClasses);
    const temporary = snapshotCandidates(volume.fields?.temporaryStorageCandidates);
    const group = groups.get(key) || { key, storageClass, driver, candidates, temporary, existing, supportsExisting: volume.fields?.existingTemporaryClasses !== undefined, requiresBackupStorageClass: false, parameters: volume.fields?.storageClassParameters || '{}', backupDetails: readBackupDetails(volume.fields?.backupStorageClassDetails), volumes: [] };
    group.requiresBackupStorageClass ||= volume.fields?.requiresBackupStorageClass === 'true';
    group.temporary = Object.fromEntries(Object.entries(group.temporary).filter(([name, value]) => Object.hasOwn(temporary, name) && temporary[name] === value));
    group.existing = Object.fromEntries(Object.entries(group.existing).filter(([name, value]) => existing[name] === value));
    group.candidates = Object.fromEntries(Object.entries(group.candidates).filter(([name, value]) => Object.hasOwn(candidates, name) && candidates[name] === value));
    group.volumes.push({ namespace: check.namespace, name: volume.name, reason: volume.fields?.snapshotStorageReason || volume.fields?.reason, provisioner: volume.fields?.provisioner });
    groups.set(key, group);
  }
  return [...groups.values()].map(group => {
    const matching = tasks.filter(task => {
      const result = task.payload?.storageValidation?.results?.[0];
      const selection = task.payload?.selection;
      if (!selection || selection.newTemporaryClass || selection.deleteStorageClass) return false;
      if (result?.driver) return result.storageClass === group.storageClass && result.driver === group.driver;
      return task.payload?.storageClasses?.[0] === group.storageClass && group.volumes.some(volume => volume.namespace === selection.namespace && volume.name === selection.pvc);
    });
    const latest = matching[0];
    const saved = matching.filter(task => task.payload?.snapshotStorageSavedAt).sort((a, b) => Date.parse(b.payload!.snapshotStorageSavedAt!) - Date.parse(a.payload!.snapshotStorageSavedAt!))[0];
    const savedResult = saved?.payload?.storageValidation?.results?.[0];
    const result = latest?.payload?.storageValidation?.results?.[0];
    const matches = (proof?: SnapshotStorageResult) => !!proof?.fingerprint && Object.hasOwn(group.candidates, proof.snapshotClass) && group.candidates[proof.snapshotClass] === proof.fingerprint
      && (!proof.temporaryFingerprint || (!!proof.temporaryStorageClass && group.temporary[proof.temporaryStorageClass] === proof.temporaryFingerprint));
    return {
      ...group, latest, savedTaskId: saved?.id, savedResult, result, savedParameters: saved?.payload?.selection?.temporaryParameters, savedExisting: saved?.payload?.selection?.existingTemporaryClass,
      ready: saved?.status === 'succeeded' && savedResult?.status === 'passed' && matches(savedResult),
      canSave: latest?.status === 'succeeded' && !latest.payload?.snapshotStorageSavedAt && !latest.payload?.snapshotStorageClearedAt && result?.status === 'passed' && matches(result),
      changed: !!saved && !matches(savedResult),
    };
  });
}

export function snapshotStorageConflicts(rows: ReturnType<typeof snapshotStorageRows>, combined: boolean) {
  const classes = new Map<string, { storage: string; snapshot: string }>();
  const temporaryClasses = new Map<string, string>();
  for (const row of rows) {
    if (!row.ready || !row.savedResult) continue;
    for (const namespace of new Set(row.volumes.map(volume => volume.namespace))) {
      const key = JSON.stringify([combined ? '' : namespace, row.driver]);
      const previous = classes.get(key);
      if (previous && previous.snapshot !== row.savedResult.snapshotClass) {
        return `Storage classes ${previous.storage} and ${row.storageClass} select different snapshot classes for CSI driver ${row.driver}.`;
      }
      classes.set(key, { storage: row.storageClass, snapshot: row.savedResult.snapshotClass });
      const storageKey = JSON.stringify([combined ? '' : namespace, row.storageClass]);
      const temporary = row.savedResult.temporaryStorageClass || row.storageClass;
      const priorTemporary = temporaryClasses.get(storageKey);
      if (priorTemporary && priorTemporary !== temporary) {
        return `Storage class ${row.storageClass} selects different backup StorageClasses.`;
      }
      temporaryClasses.set(storageKey, temporary);
    }
  }
  return '';
}

export function snapshotStorageSupport(checks: SnapshotNamespaceCheck[], tasks: SnapshotStorageTask[] | undefined, namespaces: string[]) {
  const scope = checks.filter(check => namespaces.includes(check.namespace));
  if (scope.some(check => check.volumes.some(volume => volume.fields?.reasonCode === 'non-csi-volume'))) return 'Unsupported';
  if (!tasks || !namespaces.length || scope.length !== new Set(namespaces).size || scope.some(check => check.status === 'error')) return 'Not checked';
  const rows = snapshotStorageRows(scope, tasks);
  return rows.every(row => row.ready) && !snapshotStorageConflicts(rows, true) ? 'Supported' : 'Not checked';
}
