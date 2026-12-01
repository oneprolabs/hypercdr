import { useCallback, useEffect, useMemo, useState } from 'react';
import { CheckCircle2, ChevronDown, ChevronRight, Circle, CircleAlert, Loader2, RefreshCw, ShieldCheck } from 'lucide-react';
import { apiGet, apiPost } from '../../api/client';
import { ResourceCreateDrawer } from '../../components/resource-create-drawer';
import { HyperTable, type HyperTableColumn } from '../../components/table';
import { formatLocalDateTime } from '../../lib/date-time';

type StorageClass = { name: string; driver: string; usage: string; namespaces: string[]; businessPVCs: number; systemPVCs: number; prerequisites: string; reason?: string; fingerprint?: string };
type Result = { storageClass: string; temporaryStorageClass: string; snapshotClass: string; status: string; completedAt: string; fingerprint?: string; error?: string; cleanupError?: string; stages: { name: string; durationMillis: number; error?: string }[] };
type Task = { id: string; status: string; createdAt: string; errorMessage?: string; payload?: { discoverOnly?: boolean; storageClasses?: string[]; storageValidation?: { classes?: StorageClass[]; results?: Result[] } } };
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

const stageLabels: Record<string, string> = {
  prerequisites: 'Check configuration', 'create-isolated-namespace': 'Create test workspace',
  'provision-source': 'Create test volume', 'write-test-data': 'Write test data',
  'create-snapshot': 'Create CSI snapshot', 'restore-temporary-volume': 'Create volume from snapshot',
  'verify-restored-data': 'Verify restored data', cleanup: 'Clean up test resources',
};

export function ClusterStorageValidationDrawer({ clusterId, name, onClose }: { clusterId: string; name: string; onClose: () => void }) {
  const [tasks, setTasks] = useState<Task[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [initialized, setInitialized] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [configurationDetail, setConfigurationDetail] = useState<string | null>(null);
  const path = `/api/v1/clusters/${encodeURIComponent(clusterId)}/storage-validation`;
  const refresh = useCallback(async () => {
    const response = await apiGet<Response>(path);
    setTasks(response.tasks.sort((left, right) => right.createdAt.localeCompare(left.createdAt)));
  }, [path]);
  useEffect(() => { let disposed = false; void refresh().catch(cause => { if (!disposed) setError(cause instanceof Error ? cause.message : 'Unable to load storage validation.'); }); return () => { disposed = true; }; }, [refresh]);
  const active = tasks.find(task => !terminal.has(task.status));
  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => { void refresh().catch(cause => setError(cause instanceof Error ? cause.message : 'Unable to refresh validation.')); }, 3000);
    return () => window.clearInterval(timer);
  }, [active?.id, refresh]);
  const classes = tasks.find(task => task.payload?.storageValidation?.classes?.length)?.payload?.storageValidation?.classes || [];
  useEffect(() => { if (!initialized && classes.length) { setSelected(classes.filter(item => item.businessPVCs > 0 && item.prerequisites === 'configured').map(item => item.name)); setInitialized(true); } }, [classes, initialized]);
  const eligibleSelected = selected.filter(name => classes.some(item => item.name === name && item.prerequisites === 'configured'));
  const results = useMemo(() => {
    const latest = new Map<string, Result>();
    for (const task of tasks) for (const result of task.payload?.storageValidation?.results || []) if (!latest.has(result.storageClass)) latest.set(result.storageClass, result);
    return latest;
  }, [tasks]);
  const submit = async (discoverOnly: boolean) => {
    setBusy(true); setError('');
    try { if (!discoverOnly && !eligibleSelected.length) return; await apiPost(path, { discoverOnly, storageClasses: discoverOnly ? [] : eligibleSelected }); await refresh(); }
    catch (cause) { setError(cause instanceof Error ? cause.message : 'Unable to start storage validation.'); }
    finally { setBusy(false); }
  };
  const columns: HyperTableColumn<StorageClass>[] = [
    { id: 'select', header: '', size: 34, cell: ({ row }) => <input type="checkbox" aria-label={`Select ${row.original.name}`} title={row.original.prerequisites === 'configured' ? 'Select for snapshot and restore testing' : 'Resolve the configuration issue, then refresh storage before testing'} checked={eligibleSelected.includes(row.original.name)} disabled={busy || !!active || row.original.prerequisites !== 'configured'} onChange={event => setSelected(previous => event.target.checked ? [...previous, row.original.name] : previous.filter(value => value !== row.original.name))} /> },
    { accessorKey: 'name', header: 'Storage class / driver', size: 220, meta: { kind: 'primary' }, cell: ({ row }) => <span className="hbdr-sv-name" title={`${row.original.name}\n${row.original.driver}`}>{row.original.name}<small>{row.original.driver}</small></span> },
    { id: 'usage', header: 'Current PVCs', size: 170, cell: ({ row }) => <span className="hbdr-sv-nowrap" title={`Current business PVCs: ${row.original.businessPVCs}; system / Agent PVCs: ${row.original.systemPVCs}. Namespaces: ${row.original.namespaces.join(', ') || 'None'}`}>{`${row.original.businessPVCs} business · ${row.original.systemPVCs} system`}</span> },
    { id: 'prerequisites', header: 'CSI configuration', size: 215, cell: ({ row }) => { const state = configurationState(row.original); const ready = row.original.prerequisites === 'configured'; return <div className="hbdr-sv-config"><span className={`hbdr-sv-state ${ready ? 'is-ready' : 'is-warning'}`}>{ready ? <CheckCircle2 size={13} /> : <CircleAlert size={13} />}{state.label}</span>{!ready && <button type="button" className="hbdr-sv-detail-link" aria-expanded={configurationDetail === row.original.name} onClick={() => { setConfigurationDetail(configurationDetail === row.original.name ? null : row.original.name); setExpanded(null); }}>View reason<ChevronRight size={12} /></button>}</div>; } },
    { id: 'result', header: 'Test result', size: 165, cell: ({ row }) => {
      const result = results.get(row.original.name);
      const stale = result && (!row.original.fingerprint || result.fingerprint !== row.original.fingerprint || Date.now() - Date.parse(result.completedAt) > 86400000);
      const running = active && !active.payload?.discoverOnly && (active.payload?.storageClasses?.length ? active.payload.storageClasses.includes(row.original.name) : row.original.businessPVCs > 0) && !active.payload?.storageValidation?.results?.some(item => item.storageClass === row.original.name);
      const waitingToStart = active && ['queued', 'dispatched'].includes(active.status);
      const nextClass = classes.find(item => (active?.payload?.storageClasses?.length ? active.payload.storageClasses.includes(item.name) : item.businessPVCs > 0) && !active?.payload?.storageValidation?.results?.some(result => result.storageClass === item.name));
      const label = running ? waitingToStart ? 'Starting…' : nextClass?.name === row.original.name ? 'Testing…' : 'Waiting for turn' : !result ? 'Not tested' : result.status === 'passed' ? 'Passed' : 'Failed';
      return <div><span className={`hbdr-sv-state ${!running && result?.status === 'passed' ? 'is-ready' : !running && result?.status === 'failed' ? 'is-warning' : ''}`}>{running ? <Loader2 size={13} className="animate-spin" /> : result ? result.status === 'passed' ? <CheckCircle2 size={13} /> : <CircleAlert size={13} /> : <Circle size={13} />}{stale && !running ? `${label} · outdated` : label}</span>{result && <button className="hbdr-sv-detail-link" type="button" aria-expanded={expanded === row.original.name} onClick={() => { setExpanded(expanded === row.original.name ? null : row.original.name); setConfigurationDetail(null); }}>Details{expanded === row.original.name ? <ChevronDown size={12} /> : <ChevronRight size={12} />}</button>}</div>;
    } },
  ];
  const detail = expanded ? results.get(expanded) : undefined;
  return <ResourceCreateDrawer title="Storage validation" kind="cluster" className="hbdr-storage-validation" onClose={onClose} actions={<><button type="button" onClick={onClose}>Close</button><button type="button" title="Refresh storage classes and configuration checks without creating test volumes" disabled={busy || !!active} onClick={() => { void submit(true); }}><RefreshCw size={14} />Refresh storage</button><button type="button" className="is-primary" disabled={busy || !!active || !eligibleSelected.length} onClick={() => { void submit(false); }}><ShieldCheck size={14} />{active && !active.payload?.discoverOnly ? 'Testing…' : `Run test (${eligibleSelected.length})`}</button></>}>
    <div className="hbdr-sv-intro"><strong>{name}</strong><p>Test CSI snapshot and restore using isolated 1 GiB volumes. Business volumes stay unchanged.</p></div>
    {classes.length > 0 && <div className="hbdr-sv-scan-meta">Last storage scan: {formatLocalDateTime(tasks.find(task => task.payload?.storageValidation?.classes?.length)?.createdAt)} · Refresh after configuration changes.</div>}
    {error && <p role="alert">{error}</p>}
    {active && <p role="status" className="flex items-center gap-2"><Loader2 size={14} className="animate-spin" />{['queued', 'dispatched'].includes(active.status) ? 'Preparing storage checks…' : active.payload?.discoverOnly ? 'Checking storage configuration…' : 'Testing selected storage classes one at a time…'}</p>}
    {!active && tasks[0]?.errorMessage && <p role="alert">{tasks[0].errorMessage}</p>}
    <HyperTable variant="modal" density="compact" columns={columns} data={classes} getRowId={item => item.name} emptyMessage="Refresh storage to list this cluster’s storage classes." />
    {configurationDetail && classes.filter(item => item.name === configurationDetail).map(item => <section className="hbdr-sv-detail" key={item.name}><strong>{item.name} · {configurationState(item).label}</strong><p>{configurationState(item).reason}</p><p className="hbdr-sv-secondary">After fixing the configuration, click Refresh storage. Only classes with ready configuration can be selected for testing.</p>{item.reason && <details><summary>Technical details</summary><p>{item.reason}</p></details>}</section>)}
    {detail && <section className="hbdr-sv-detail"><div className="hbdr-sv-detail-heading"><strong>{detail.storageClass}</strong><span>{formatLocalDateTime(detail.completedAt)}</span></div><dl><div><dt>Snapshot class</dt><dd>{detail.snapshotClass || '—'}</dd></div><div><dt>Temporary volume class</dt><dd>{detail.temporaryStorageClass || '—'}</dd></div></dl>{detail.error && <p role="alert">{detail.error}</p>}{detail.cleanupError && <p role="alert">Cleanup failed: {detail.cleanupError}</p>}<ul>{detail.stages.map(stage => <li key={stage.name}><span>{stage.error ? <CircleAlert size={13} /> : <CheckCircle2 size={13} />}{stageLabels[stage.name] || stage.name}</span><span>{(stage.durationMillis / 1000).toFixed(1)}s</span>{stage.error && <small>{stage.error}</small>}</li>)}</ul><p className="hbdr-sv-secondary">Verifies snapshot creation, volume restore and test-data integrity. Does not certify application consistency, upload performance or fast cloning.</p></section>}
  </ResourceCreateDrawer>;
}
