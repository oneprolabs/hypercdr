import { useCallback, useEffect, useRef, useState } from 'react';
import { CheckCircle2, CircleAlert, Loader2 } from 'lucide-react';
import { apiGet, apiPost } from '../api/client';
import { abortTask } from '../api/tasks';
import { StorageValidationResultDetails, storageValidationStageLabels } from './storage-validation-result-details';
import { storageValidationTerminal, type SnapshotStorageTask, snapshotStorageRows } from './snapshot-storage-model';

export function useSnapshotStorageTasks(clusterId: string | undefined, enabled: boolean) {
  const path = clusterId ? `/api/v1/clusters/${encodeURIComponent(clusterId)}/storage-validation` : '';
  const [loaded, setLoaded] = useState<{ path: string; tasks: SnapshotStorageTask[] }>();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const tasks = loaded?.path === path ? loaded.tasks : undefined;
  const active = tasks?.find(task => !storageValidationTerminal.has(task.status));
  const activeID = active?.id;
  const refresh = useCallback(async (signal?: AbortSignal) => {
    if (!path) return;
    const { tasks } = await apiGet<{ tasks: SnapshotStorageTask[] }>(path, signal);
    if (!signal?.aborted) setLoaded({ path, tasks: tasks.sort((a, b) => b.createdAt.localeCompare(a.createdAt)) });
  }, [path]);
  useEffect(() => {
    if (!enabled) {
      setLoaded(undefined);
      setError('');
      return;
    }
    const controller = new AbortController();
    const read = () => {
      void refresh(controller.signal).then(() => {
        if (!controller.signal.aborted) setError('');
      }, cause => {
        if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : String(cause));
      });
    };
    read();
    const timer = activeID ? window.setInterval(read, 2000) : undefined;
    return () => {
      controller.abort();
      if (timer !== undefined) window.clearInterval(timer);
    };
  }, [enabled, refresh, activeID]);

  const mutate = async (operation?: () => Promise<unknown>) => {
    setBusy(true);
    setError('');
    try {
      await operation?.();
      await refresh();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Storage check could not be updated.');
    } finally {
      setBusy(false);
    }
  };
  return { path, tasks, active, busy, error, mutate, retry: () => mutate() };
}

type Row = ReturnType<typeof snapshotStorageRows>[number];

export function ScopedStorageValidation({ rows, storage, loading, inventoryError, conflict, recheck, onSaved }: {
  rows: Row[];
  storage: ReturnType<typeof useSnapshotStorageTasks>;
  loading: boolean;
  inventoryError: string;
  conflict: string;
  recheck: () => void;
  onSaved: () => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const [choices, setChoices] = useState<Record<string, string>>({});
  const activeID = storage.active?.id;
  const checkingScope = !!activeID && rows.some(row => row.latest?.id === activeID);
  useEffect(() => {
    if (checkingScope) setExpanded(true);
  }, [checkingScope]);
  const [temporaryDrafts, setTemporaryDrafts] = useState<Record<string, { enabled: boolean; parameters: string }>>({});
  const [temporaryError, setTemporaryError] = useState('');
  const refreshedProofs = useRef(new Set<string>());
  const newTemporaryProof = rows.find(row => row.latest?.status === 'succeeded' && row.result?.status === 'passed'
    && row.result.temporaryFingerprint && !row.canSave && !row.latest.payload?.snapshotStorageSavedAt && !refreshedProofs.current.has(row.latest.id))?.latest?.id;
  useEffect(() => {
    if (!newTemporaryProof || refreshedProofs.current.has(newTemporaryProof)) return;
    refreshedProofs.current.add(newTemporaryProof);
    recheck();
  }, [newTemporaryProof, recheck]);
  const pending = rows.filter(row => !row.ready);
  const changed = pending.filter(row => row.changed).length;
  const unchecked = pending.length - changed;
  const countLabel = (count: number) => `${count} storage configuration${count === 1 ? '' : 's'}`;
  const ready = rows.length > 0 && pending.length === 0 && !conflict;
  const rowChoices = (row: Row) => Object.keys(row.candidates).sort();
  const currentStage = storage.active?.payload?.storageValidation?.currentStage;
  const selectClass = (row: Row) => {
    const choicesForRow = rowChoices(row);
    return choicesForRow.includes(choices[row.key]) ? choices[row.key] : row.savedResult && choicesForRow.includes(row.savedResult.snapshotClass) ? row.savedResult.snapshotClass : choicesForRow.length === 1 ? choicesForRow[0] : '';
  };
  const start = (row: Row) => {
    const volume = row.volumes[0];
    const draft = temporaryDrafts[row.key];
    let temporaryParameters: Record<string, string> | undefined;
    if (draft?.enabled) {
      try {
        const parsed = JSON.parse(draft.parameters);
        if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object' || Object.entries(parsed).some(([key, value]) => !key || typeof value !== 'string')) {
          throw new Error('invalid parameters');
        }
        temporaryParameters = parsed;
      } catch {
        setTemporaryError('Enter a JSON object with string keys and string values for StorageClass parameters.');
        return;
      }
    }
    setTemporaryError('');
    return storage.mutate(() => apiPost(storage.path, {
      sourceOnly: true, storageClasses: [row.storageClass],
      selection: { namespace: volume.namespace, pvc: volume.name, snapshotClass: selectClass(row), temporaryParameters },
    }));
  };
  return <section className="hbdr-snapshot-storage hbdr-storage-validation" aria-label="Snapshot backup check">
    <div className="hbdr-sv-detail-heading">
      <div><strong>Snapshot backup check</strong><p role="status">
        {loading ? 'Checking source storage…' : inventoryError || storage.error ? 'Storage check needs attention.'
          : !rows.length ? 'No data volumes to check in this scope.'
            : ready ? 'Snapshot backup is ready · Saved snapshot configuration will be used.'
              : [changed ? `${countLabel(changed)} changed` : '', unchecked ? `${countLabel(unchecked)} ${unchecked === 1 ? 'needs' : 'need'} checking` : '', rows.length - pending.length ? `${rows.length - pending.length} ready` : ''].filter(Boolean).join(' · ')}
      </p></div>
      {!!rows.length && <button className="hbdr-sv-refresh" type="button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>{expanded ? 'Hide results' : ready ? 'View results' : pending.some(row => row.canSave) ? 'Review checks' : 'Start check'}</button>}
    </div>
    {(inventoryError || storage.error || conflict) && <p role="alert">{inventoryError || storage.error || conflict}</p>}
    {(inventoryError || storage.error || (expanded && !ready)) && <button className="hbdr-sv-refresh" type="button" disabled={storage.busy} onClick={() => { recheck(); void storage.retry(); }}>Refresh storage</button>}
    {(expanded || checkingScope) && (ready || conflict ? rows : pending).map(row => {
      const running = storage.active?.id === row.latest?.id && !!storage.active;
      const selected = selectClass(row);
      const candidates = rowChoices(row);
      const draft = temporaryDrafts[row.key];
      const dedicated = row.savedResult?.temporaryFingerprint ? row.savedResult.temporaryStorageClass : '';
      const editTemporary = (enabled: boolean) => {
        let parameters = row.parameters;
        try { parameters = JSON.stringify(JSON.parse(parameters) || {}, null, 2); } catch { parameters = '{}'; }
        setTemporaryDrafts(previous => ({ ...previous, [row.key]: { enabled, parameters } }));
      };
      return <article className="hbdr-sv-detail" key={row.key}>
        <div className="hbdr-sv-detail-heading"><strong>{row.storageClass || 'Unknown storage class'}</strong><span>{row.volumes.length} volume{row.volumes.length === 1 ? '' : 's'}</span></div>
        <p role="status">{running ? <><Loader2 size={13} className="animate-spin" /> {(currentStage && storageValidationStageLabels[currentStage]) || 'Running storage check…'}</>
          : row.ready ? <><CheckCircle2 size={13} /> Ready</>
            : row.canSave ? 'Snapshot created and test data restored successfully.'
              : row.changed ? 'Storage configuration changed. Check it again.'
                : row.latest ? 'Check did not pass.' : candidates.length > 1 && !selected ? 'Select a snapshot configuration.' : candidates.length ? 'Ready to check.' : <><CircleAlert size={13}/> No eligible snapshot class.</>}</p>
        {(!running && candidates.length > 0 && !row.canSave) && <div className="hbdr-snapshot-storage-actions">
          <button className="hbdr-sv-refresh" type="button" disabled={storage.busy || !!storage.active} onClick={() => editTemporary(true)}>Copy to a dedicated StorageClass</button>
          {(draft?.enabled || dedicated) && <button className="hbdr-sv-refresh" type="button" disabled={storage.busy || !!storage.active} onClick={() => editTemporary(false)}>Use business StorageClass</button>}
        </div>}
        {draft?.enabled && <label className="hbdr-snapshot-storage-parameters">Dedicated StorageClass parameters<textarea rows={5} spellCheck={false} disabled={storage.busy || !!storage.active} value={draft.parameters} onChange={event => {
          const parameters = event.target.value;
          setTemporaryDrafts(previous => ({ ...previous, [row.key]: { enabled: true, parameters } }));
        }} /></label>}
        {temporaryError && draft?.enabled && <p role="alert">{temporaryError}</p>}
        {!running && (!row.ready || conflict || !!draft) && !row.canSave && candidates.length > 0 && <div className="hbdr-snapshot-storage-actions">
          {candidates.length > 1 && <label>Snapshot class <select value={selected} disabled={storage.busy || !!storage.active} onChange={event => setChoices(previous => ({ ...previous, [row.key]: event.target.value }))}><option value="">Select a snapshot class</option>{candidates.map(name => <option key={name}>{name}</option>)}</select></label>}
          <button className="hbdr-sv-refresh" type="button" disabled={!selected || storage.busy || !!storage.active} onClick={() => { void start(row); }}>{row.latest ? 'Check again' : 'Start check'}</button>
        </div>}
        {running && !!storage.active?.payload?.storageValidation?.stages?.length && <ul aria-label="Completed check steps">
          {storage.active.payload.storageValidation.stages.map(stage => <li key={stage.name}>{storageValidationStageLabels[stage.name] || stage.name}{stage.error && ` · ${stage.error}`}</li>)}
        </ul>}
        {running && <button className="hbdr-sv-refresh" type="button" disabled={storage.busy || storage.active?.status === "canceling"} onClick={() => { void storage.mutate(() => abortTask(storage.active!.id)); }}>{storage.active?.status === "canceling" ? "Canceling…" : "Cancel check"}</button>}
        {row.canSave && row.latest && <button className="hbdr-sv-refresh" type="button" disabled={storage.busy || !!storage.active} onClick={() => { void storage.mutate(async () => { await apiPost(storage.path, { saveTaskId: row.latest!.id }); setTemporaryDrafts(previous => { const next = { ...previous }; delete next[row.key]; return next; }); setExpanded(false); onSaved(); }); }}>Save and use</button>}
        {row.latest?.errorMessage && !row.ready && <p role="alert">{row.latest.errorMessage}</p>}
        <details><summary>Details</summary>
          <p>CSI driver: {row.driver || 'Unavailable'}{row.volumes[0].provisioner && ` · Provisioner: ${row.volumes[0].provisioner}`}</p>
          <p>Backup temporary volumes: {dedicated || 'Business StorageClass'}</p>
          {!!row.result?.temporaryFingerprint && <p>Tested temporary StorageClass: {row.result.temporaryStorageClass}</p>}
          {!row.result && selected && <p>Snapshot class: {selected}</p>}
          <ul>{row.volumes.map(volume => <li key={JSON.stringify([volume.namespace, volume.name])}><span>{volume.namespace} / {volume.name}</span>{!candidates.length && volume.reason && <small>{volume.reason}</small>}</li>)}</ul>
          {(row.ready ? row.savedResult : row.result) && <StorageValidationResultDetails result={(row.ready ? row.savedResult : row.result)!} />}
        </details>
      </article>;
    })}
  </section>;
}
