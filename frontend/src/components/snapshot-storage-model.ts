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
  stages: { name: string; durationMillis: number; error?: string }[];
};

export type SnapshotStorageTask = {
  id: string;
  status: string;
  createdAt: string;
  errorMessage?: string;
  payload?: {
    selection?: { namespace: string; pvc: string; snapshotClass: string };
    storageClasses?: string[];
    snapshotStorageSavedAt?: string;
    storageValidation?: { currentStage?: string; stages?: SnapshotStorageResult["stages"]; results?: SnapshotStorageResult[] };
  };
};

type Volume = { namespace: string; name: string; reason?: string; provisioner?: string };
type Group = { key: string; storageClass: string; driver: string; volumes: Volume[]; candidates: Record<string, string>; temporary: Record<string, string>; parameters: string };

export const storageValidationTerminal = new Set(['succeeded', 'failed', 'canceled', 'cancelled']);

export function snapshotScopeIncludesPVCs(scope: { mode: string; namespaceScoped: string[] }, multiNamespace: boolean) {
  if (multiNamespace) return true;
  const includes = scope.namespaceScoped.includes('persistentvolumeclaims') || scope.namespaceScoped.includes('pvc') || scope.namespaceScoped.includes('*');
  return scope.mode === 'custom' ? includes : scope.mode !== 'exclude' || !includes;
}

function snapshotCandidates(value?: string): Record<string, string> {
  if (!value) return {};
  try {
    return Object.fromEntries(Object.entries(JSON.parse(value)).filter(([, fingerprint]) => typeof fingerprint === 'string' && fingerprint.length > 0)) as Record<string, string>;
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
    const temporary = snapshotCandidates(volume.fields?.temporaryStorageCandidates);
    const group = groups.get(key) || { key, storageClass, driver, candidates, temporary, parameters: volume.fields?.storageClassParameters || '{}', volumes: [] };
    group.temporary = Object.fromEntries(Object.entries(group.temporary).filter(([name, value]) => Object.hasOwn(temporary, name) && temporary[name] === value));
    group.candidates = Object.fromEntries(Object.entries(group.candidates).filter(([name, value]) => Object.hasOwn(candidates, name) && candidates[name] === value));
    group.volumes.push({ namespace: check.namespace, name: volume.name, reason: volume.fields?.snapshotStorageReason || volume.fields?.reason, provisioner: volume.fields?.provisioner });
    groups.set(key, group);
  }
  return [...groups.values()].map(group => {
    const matching = tasks.filter(task => {
      const result = task.payload?.storageValidation?.results?.[0];
      const selection = task.payload?.selection;
      if (!selection) return false;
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
      ...group, latest, savedResult, result,
      ready: saved?.status === 'succeeded' && savedResult?.status === 'passed' && matches(savedResult),
      canSave: latest?.status === 'succeeded' && !latest.payload?.snapshotStorageSavedAt && result?.status === 'passed' && matches(result),
      changed: !!saved && !matches(savedResult),
    };
  });
}

export function snapshotStorageConflicts(rows: ReturnType<typeof snapshotStorageRows>, combined: boolean) {
  const classes = new Map<string, { storage: string; snapshot: string }>();
  for (const row of rows) {
    if (!row.ready || !row.savedResult) continue;
    for (const namespace of new Set(row.volumes.map(volume => volume.namespace))) {
      const key = JSON.stringify([combined ? '' : namespace, row.driver]);
      const previous = classes.get(key);
      if (previous && previous.snapshot !== row.savedResult.snapshotClass) {
        return `Storage classes ${previous.storage} and ${row.storageClass} select different snapshot classes for CSI driver ${row.driver}.`;
      }
      classes.set(key, { storage: row.storageClass, snapshot: row.savedResult.snapshotClass });
    }
  }
  return '';
}
