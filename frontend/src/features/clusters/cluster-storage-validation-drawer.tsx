import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { CheckCircle2, ChevronDown, ChevronRight, Circle, CircleAlert, Loader2, RefreshCw, ShieldCheck } from 'lucide-react';
import { apiGet, apiPost } from '../../api/client';
import { ResourceCreateDrawer } from '../../components/resource-create-drawer';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import { StorageValidationResultDetails } from '../../components/storage-validation-result-details';
import { ScopedStorageValidation, useSnapshotStorageTasks } from '../../components/scoped-storage-validation';
import { snapshotStorageConflicts, snapshotStorageRows } from '../../components/snapshot-storage-model';
import type { SnapshotNamespaceCheck } from '../recovery/data-protection-model';
import { formatLocalDateTime } from '../../lib/date-time';

type StorageClass = { name: string; driver: string; usage: string; namespaces: string[]; businessPVCs: number; systemPVCs: number; prerequisites: string; reason?: string; fingerprint?: string; sourceFingerprint?: string };
type Result = { sourceOnly?: boolean; storageClass: string; temporaryStorageClass: string; snapshotClass: string; status: string; completedAt: string; fingerprint?: string; error?: string; cleanupError?: string; stages: { name: string; durationMillis: number; error?: string }[] };
type Task = { id: string; status: string; createdAt: string; errorMessage?: string; payload?: { sourceOnly?: boolean; discoverOnly?: boolean; storageClasses?: string[]; storageValidation?: { classes?: StorageClass[]; results?: Result[] } } };
type Response = { tasks: Task[] };
const terminal = new Set(['succeeded', 'failed', 'canceled', 'cancelled']);

function configurationState(item: StorageClass) {
  if (item.prerequisites === 'configured') return { label: 'Ready', reason: 'Configuration checks passed. Run validation to test snapshot and restore.' };
  const reason = item.reason || 'Unable to determine CSI snapshot configuration. Refresh storage to retry.';
  if (/could not find the requested resource|Snapshot API client is unavailable/i.test(reason)) return { label: 'Snapshot API unavailable', reason: 'Install or check the CSI snapshot CRDs and snapshot controller.' };
  if (/No matching VolumeSnapshotClass/i.test(reason)) return { label: 'Snapshot class missing', reason: 'Create a VolumeSnapshotClass matching this CSI driver.' };
  if (/Multiple matching snapshot classes/i.test(reason)) return { label: 'Snapshot class ambiguous', reason: 'Multiple matching snapshot classes were found; validation currently requires one.' };
  return { label: 'Check failed', reason };
}

type StorageValidationScope = { storageClass: string; namespace: string; pvc: string }[];

function SourceSnapshotChecks({ clusterId }: { clusterId: string }) {
  const [namespace, setNamespace] = useState('');
  const [checks, setChecks] = useState<SnapshotNamespaceCheck[]>([]);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const storage = useSnapshotStorageTasks(clusterId, true);
  const rows = snapshotStorageRows(checks, storage.tasks || []);
  const refresh = async (selected: string) => {
    setChecks([]);
    setLoading(true);
    setError('');
    try {
      const { volumes } = await apiGet<Pick<SnapshotNamespaceCheck, 'volumes'>>(`${storage.path}?snapshotNamespace=${encodeURIComponent(selected)}`);
      setChecks([{ namespace: selected, volumes, status: 'configured' }]);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Unable to read source storage.');
    } finally {
      setLoading(false);
    }
  };
  return <div>
    <div className="hbdr-snapshot-storage-actions">
      <label>Source namespace <input value={namespace} disabled={loading || storage.busy || !!storage.active} onChange={event => { setNamespace(event.target.value); setChecks([]); setError(''); }} /></label>
      <button type="button" disabled={!namespace.trim() || loading} onClick={() => { void refresh(namespace.trim()); }}>Check namespace</button>
    </div>
    {(checks.length > 0 || loading || error) && <ScopedStorageValidation rows={rows} storage={storage} loading={loading} inventoryError={error} conflict={snapshotStorageConflicts(rows, true)} recheck={() => { void refresh(namespace.trim()); }} onSaved={() => { void refresh(namespace.trim()); }} />}
  </div>;
}

export function ClusterStorageValidationDrawer({ clusterId, name, onClose, scope }: { clusterId: string; name: string; onClose: () => void; scope?: StorageValidationScope }) {
  const [showSource, setShowSource] = useState(false);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [initialized, setInitialized] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [configurationDetail, setConfigurationDetail] = useState<string | null>(null);
  const initialDiscovery = useRef(false);
  const path = `/api/v1/clusters/${encodeURIComponent(clusterId)}/storage-validation`;
  const refresh = useCallback(async () => {
    const response = await apiGet<Response>(path);
    setTasks(response.tasks.sort((left, right) => right.createdAt.localeCompare(left.createdAt)));
  }, [path]);
  useEffect(() => { let disposed = false; void refresh().catch(cause => { if (!disposed) setError(cause instanceof Error ? cause.message : 'Unable to load storage validation.'); }); return () => { disposed = true; }; }, [refresh]);
  const active = tasks.find(task => !terminal.has(task.status));
  useEffect(() => {
    if (!scope?.length || initialDiscovery.current) return;
    initialDiscovery.current = true;
    setBusy(true);
    void apiGet<Response>(path).then(async response => {
      if (!response.tasks.some(task => !terminal.has(task.status))) {
        await apiPost(path, { sourceOnly: true, discoverOnly: true, storageClasses: [] });
      }
      await refresh();
    }).catch(cause => setError(cause instanceof Error ? cause.message : 'Unable to check storage configuration.')).finally(() => setBusy(false));
  }, [path, refresh, scope]);
  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => { void refresh().catch(cause => setError(cause instanceof Error ? cause.message : 'Unable to refresh validation.')); }, 3000);
    return () => window.clearInterval(timer);
  }, [active?.id, refresh]);
  const inventory = tasks.find(task => task.payload?.storageValidation?.classes?.length)?.payload?.storageValidation?.classes || [];
  const classes = scope ? inventory.filter(item => scope.some(volume => volume.storageClass === item.name)).map(item => ({ ...item, fingerprint: item.sourceFingerprint })) : inventory;
  const eligibleSelected = selected.filter(name => classes.some(item => item.name === name && item.prerequisites === 'configured'));
  const results = useMemo(() => {
    const latest = new Map<string, Result>();
    for (const task of tasks) for (const result of task.payload?.storageValidation?.results || []) if (!!result.sourceOnly === !!scope && !latest.has(result.storageClass)) latest.set(result.storageClass, result);
    return latest;
  }, [tasks, scope]);
  useEffect(() => {
    if (!initialized && classes.length) {
      setSelected(classes.filter(item => {
        const result = results.get(item.name);
        const valid = result?.status === 'passed' && !!item.fingerprint && item.fingerprint === result.fingerprint && Date.now() - Date.parse(result.completedAt) <= 86400000;
        return item.prerequisites === 'configured' && (scope ? !valid : item.businessPVCs > 0);
      }).map(item => item.name));
      setInitialized(true);
    }
  }, [classes, initialized, results, scope]);
  const submit = async (discoverOnly: boolean) => {
    setBusy(true); setError('');
    try { if (!discoverOnly && !eligibleSelected.length) return; await apiPost(path, { sourceOnly: !!scope, discoverOnly, storageClasses: discoverOnly ? [] : eligibleSelected }); await refresh(); }
    catch (cause) { setError(cause instanceof Error ? cause.message : 'Unable to start storage validation.'); }
    finally { setBusy(false); }
  };
  const columns: HyperTableColumn<StorageClass>[] = [
    { id: 'select', header: '', size: 34, cell: ({ row }) => <input type="checkbox" aria-label={`Select ${row.original.name}`} title={row.original.prerequisites === 'configured' ? 'Select for snapshot and restore testing' : 'Resolve the configuration issue, then refresh storage before testing'} checked={eligibleSelected.includes(row.original.name)} disabled={busy || !!active || row.original.prerequisites !== 'configured'} onChange={event => setSelected(previous => event.target.checked ? [...previous, row.original.name] : previous.filter(value => value !== row.original.name))} /> },
    { accessorKey: 'name', header: 'Storage class', size: 250, meta: { kind: 'primary' }, cell: ({ row }) => <span className="hbdr-sv-name" title={`${row.original.name}\n${row.original.driver}`}>{row.original.name}<small>{row.original.driver}</small></span> },
    { id: 'usage', header: scope ? 'Used by' : 'Current PVCs', size: 185, cell: ({ row }) => {
      if (!scope) return <span className="hbdr-sv-nowrap" title={`Current business PVCs: ${row.original.businessPVCs}; system / Agent PVCs: ${row.original.systemPVCs}. Namespaces: ${row.original.namespaces.join(', ') || 'None'}`}>{`${row.original.businessPVCs} business · ${row.original.systemPVCs} system`}</span>;
      const volumes = scope.filter(volume => volume.storageClass === row.original.name);
      const namespaces = [...new Set(volumes.map(volume => volume.namespace))];
      return <details className="hbdr-sv-usage"><summary>{namespaces.length} namespace{namespaces.length === 1 ? '' : 's'} · {volumes.length} PVC{volumes.length === 1 ? '' : 's'}</summary><ul>{volumes.map(volume => <li key={`${volume.namespace}/${volume.pvc}`}><span>{volume.namespace}</span><small>{volume.pvc}</small></li>)}</ul></details>;
    } },
    { id: 'prerequisites', header: 'CSI setup', size: 180, cell: ({ row }) => { const state = configurationState(row.original); const ready = row.original.prerequisites === 'configured'; return <div className="hbdr-sv-config"><span className={`hbdr-sv-state ${ready ? 'is-ready' : 'is-warning'}`}>{ready ? <CheckCircle2 size={13} /> : <CircleAlert size={13} />}{state.label}</span>{!ready && <button type="button" className="hbdr-sv-detail-link" aria-expanded={configurationDetail === row.original.name} onClick={() => { setConfigurationDetail(configurationDetail === row.original.name ? null : row.original.name); setExpanded(null); }}>View reason<ChevronRight size={12} /></button>}</div>; } },
    { id: 'result', header: 'Test result', size: 165, cell: ({ row }) => {
      const result = results.get(row.original.name);
      const stale = result && (!row.original.fingerprint || result.fingerprint !== row.original.fingerprint || Date.now() - Date.parse(result.completedAt) > 86400000);
      const running = active && !!active.payload?.sourceOnly === !!scope && !active.payload?.discoverOnly && (active.payload?.storageClasses?.length ? active.payload.storageClasses.includes(row.original.name) : row.original.businessPVCs > 0) && !active.payload?.storageValidation?.results?.some(item => item.storageClass === row.original.name);
      const waitingToStart = active && ['queued', 'dispatched'].includes(active.status);
      const nextClass = classes.find(item => (active?.payload?.storageClasses?.length ? active.payload.storageClasses.includes(item.name) : item.businessPVCs > 0) && !active?.payload?.storageValidation?.results?.some(result => result.storageClass === item.name));
      const label = running ? waitingToStart ? 'Starting…' : nextClass?.name === row.original.name ? 'Testing…' : 'Waiting for turn' : !result ? 'Not tested' : result.status === 'passed' ? 'Passed' : 'Failed';
      return <div className="hbdr-sv-result"><span title={result ? `Last tested: ${formatLocalDateTime(result.completedAt)}` : undefined} className={`hbdr-sv-state ${!running && !stale && result?.status === 'passed' ? 'is-ready' : !running && result?.status === 'failed' ? 'is-warning' : ''}`}>{running ? <Loader2 size={13} className="animate-spin" /> : result ? result.status === 'passed' ? <CheckCircle2 size={13} /> : <CircleAlert size={13} /> : <Circle size={13} />}{stale && !running ? `${label} · outdated` : label}</span>{result && <button className="hbdr-sv-detail-link" type="button" aria-expanded={expanded === row.original.name} onClick={() => { setExpanded(expanded === row.original.name ? null : row.original.name); setConfigurationDetail(null); }}>Details{expanded === row.original.name ? <ChevronDown size={12} /> : <ChevronRight size={12} />}</button>}</div>;
    } },
  ];
  const detail = expanded ? results.get(expanded) : undefined;
  return <ResourceCreateDrawer title={scope ? 'Test CSI snapshot capability' : 'Storage validation'} kind="cluster" className={`hbdr-storage-validation ${scope ? 'is-scoped' : ''}`} onClose={onClose} actions={<><button type="button" onClick={onClose}>Close</button>{!showSource && <button type="button" className="is-primary" disabled={busy || !!active || !eligibleSelected.length} onClick={() => { void submit(false); }}><ShieldCheck size={14} />{active && !active.payload?.discoverOnly ? 'Testing…' : `Run test (${eligibleSelected.length})`}</button>}</>}>
    {!scope && <button type="button" aria-expanded={showSource} onClick={() => setShowSource(value => !value)}>{showSource ? 'Backup storage mapping checks' : 'Source snapshot checks'}</button>}
    {showSource ? <SourceSnapshotChecks clusterId={clusterId} /> : <>
    <div className="hbdr-sv-intro">{!scope && <strong>{name}</strong>}<p>Test snapshot and restore with isolated 1 GiB volumes. Business data stays unchanged.</p></div>
    <div className="hbdr-sv-toolbar"><span>{classes.length} storage class{classes.length === 1 ? '' : 'es'}<span className="hbdr-sv-toolbar-selection"> · {eligibleSelected.length} selected</span></span><button type="button" className="hbdr-sv-refresh" title="Refresh storage classes and configuration only; no test volumes are created" disabled={busy || !!active || (scope && !scope.length)} onClick={() => { void submit(true); }}><RefreshCw size={13} className={busy || active?.payload?.discoverOnly ? 'animate-spin' : ''} />Refresh</button></div>
    {error && <p role="alert">{error}</p>}
    {active && <p role="status" className="flex items-center gap-2"><Loader2 size={14} className="animate-spin" />{['queued', 'dispatched'].includes(active.status) ? 'Preparing storage checks…' : active.payload?.discoverOnly ? 'Checking storage configuration…' : 'Testing selected storage classes one at a time…'}</p>}
    {!active && tasks[0]?.errorMessage && <p role="alert">{tasks[0].errorMessage}</p>}
    <HyperTable variant="modal" density="compact" pagination={classes.length > 10} columns={columns} data={classes} getRowId={item => item.name} emptyMessage={scope && !scope.length ? 'No PVC storage classes in the selected namespaces. No volume test is needed.' : 'Refresh storage to load storage classes and configuration.'} />
    <div className="hbdr-sv-footnote">{classes.length > 0 && <span>Updated {formatLocalDateTime(tasks.find(task => task.payload?.storageValidation?.classes?.length)?.createdAt)}</span>}<details className="hbdr-sv-about"><summary>About this test</summary><p>{scope ? 'Tests only storage classes used by the selected namespaces. Snapshot and restore use the same business class, not a dedicated backup class. ' : 'Tests the configured backup storage class mapping. '}Test resources are cleaned up afterwards. Results can be reused for 24 hours if configuration is unchanged. Passing does not guarantee application consistency or fast cloning.</p></details></div>
    {configurationDetail && classes.filter(item => item.name === configurationDetail).map(item => <section className="hbdr-sv-detail" key={item.name}><strong>{item.name} · {configurationState(item).label}</strong><p>{configurationState(item).reason}</p><p className="hbdr-sv-secondary">After fixing the configuration, click Refresh storage. Only classes with ready configuration can be selected for testing.</p>{item.reason && <details><summary>Technical details</summary><p>{item.reason}</p></details>}</section>)}
    {detail && <section className="hbdr-sv-detail"><strong>{detail.storageClass}</strong><dl><div><dt>Temporary volume class</dt><dd>{detail.temporaryStorageClass || '—'}</dd></div></dl><StorageValidationResultDetails result={detail} /></section>}
    </>}
  </ResourceCreateDrawer>;
}
