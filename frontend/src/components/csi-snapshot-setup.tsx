import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Check, ChevronRight, CircleAlert, Loader2, ShieldCheck, X } from 'lucide-react';
import { ScopedStorageValidation, useSnapshotStorageTasks } from './scoped-storage-validation';
import { useSnapshotStorageInventory } from './use-snapshot-storage-inventory';
import { snapshotStorageConflicts, snapshotStorageRows } from './snapshot-storage-model';

type SourceStorageClass = { name: string; provisioner: string };

export function useCSISnapshotSetup({ enabled, needsPVCs, clusterId, namespaces, combined, sourceStorageClasses }: {
  enabled: boolean; needsPVCs: boolean; clusterId?: string; namespaces: string[];
  combined: boolean; sourceStorageClasses?: SourceStorageClass[];
}) {
  const [revision, setRevision] = useState(0);
  const storage = useSnapshotStorageTasks(clusterId, enabled);
  const inventory = useSnapshotStorageInventory(clusterId, namespaces, enabled, revision);
  const rows = snapshotStorageRows(inventory || [], storage.tasks || []);
  const conflict = snapshotStorageConflicts(rows, combined);
  const loading = enabled && !!clusterId && (!inventory || (!storage.tasks && !storage.error));
  const inventoryError = needsPVCs ? inventory?.find(check => check.error)?.error || (!clusterId ? 'Select a source cluster first.' : '') : '';
  const ready = !needsPVCs || (enabled && !loading && !inventoryError && !storage.error && !conflict && rows.every(row => row.ready));
  const running = !!storage.active && rows.some(row => row.latest?.id === storage.active?.id);
  const refresh = () => setRevision(value => value + 1);
  const panel = <ScopedStorageValidation
    rows={rows} storage={storage} loading={loading} inventoryError={inventoryError} conflict={conflict}
    recheck={refresh} onSaved={refresh} showConfiguration
    otherClasses={inventory && !inventoryError ? sourceStorageClasses?.filter(item => !rows.some(row => row.storageClass === item.name)) : []}
  />;
  return { ready, loading, running, rows, conflict, inventoryError, error: storage.error, panel };
}

export function CSISnapshotSetupDrawer({ targetNames, panel, running, submitting, onClose, preparation, editing }: {
  targetNames: string[]; panel: ReactNode; running: boolean; submitting?: boolean; onClose: () => void;
  preparation?: { skipped: boolean; setSkipped: (value: boolean) => void; canContinue: boolean; onContinue: () => void };
  editing?: boolean;
}) {
  const drawer = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (drawer.current && !drawer.current.open) drawer.current.showModal();
  }, []);
  const close = () => {
    if (running) return;
    drawer.current?.close();
    onClose();
  };
  const title = preparation ? 'Prepare CSI snapshots' : editing ? 'Edit CSI snapshot settings' : 'Configure CSI snapshots';
  return <dialog ref={drawer} className="hbdr-protect-wizard is-preparing-backup hbdr-csi-storage-drawer" aria-labelledby="hbdr-csi-storage-drawer-title" onCancel={event => {
    event.preventDefault();
    close();
  }}>
    <header className="hbdr-protect-wizard-header">
      <span className="hbdr-protect-wizard-mark"><ShieldCheck size={22} /></span>
      <div><h2 id="hbdr-csi-storage-drawer-title">{title}</h2>
        <p><span className="hbdr-prepare-header-scope">{targetNames.join(', ')} · {targetNames.length} namespace{targetNames.length === 1 ? '' : 's'}</span>
          <span aria-hidden="true"> — </span>
          <span>Verify CSI snapshot support by creating a test snapshot and restoring a temporary volume.</span>
        </p>
      </div>
      <button type="button" aria-label={`Close ${title.toLowerCase()}`} disabled={running} onClick={close}><X size={20} /></button>
    </header>
    <div className="hbdr-protect-wizard-body">
      <main className="hbdr-protect-wizard-content">
        <section className="hbdr-prepare-csi-section" aria-label="CSI snapshot backup setup">
          <div className="hbdr-prepare-csi-scroll">
            <div hidden={preparation?.skipped}>{panel}</div>
            {preparation && <ul className="hbdr-prepare-backup-notes">
              <li>DR setup offers two backup methods: CSI snapshots and File-level backup.</li>
              <li>CSI snapshots are recommended. To use them, check and save the snapshot storage configuration.</li>
              <li>If you skip this check, you can configure CSI storage during DR setup.</li>
            </ul>}
          </div>
          {preparation && <div className="hbdr-prepare-skip-region"><label className="hbdr-prepare-skip-csi"><input type="checkbox" checked={preparation.skipped} disabled={running} onChange={event => preparation.setSkipped(event.target.checked)} />Skip CSI snapshot setup for now</label></div>}
        </section>
      </main>
    </div>
    <footer className="hbdr-protect-wizard-footer"><span>{preparation ? 'Select application' : 'DR setup'}</span><div>
      <button type="button" disabled={running || submitting} onClick={close}>{preparation ? 'Cancel' : editing ? 'Back to edit' : 'Back to DR setup'}</button>
      {preparation && <button type="button" className="is-primary" disabled={!preparation.canContinue || submitting || running} onClick={preparation.onContinue}>{submitting ? 'Preparing…' : 'Continue to DR setup'}<ChevronRight size={16}/></button>}
    </div></footer>
  </dialog>;
}

export function CSISnapshotConfigurationActions({ setup, onEdit, editing }: {
  setup: Pick<ReturnType<typeof useCSISnapshotSetup>, 'ready' | 'loading' | 'rows'>;
  onEdit: () => void;
  editing?: boolean;
}) {
  const [viewing, setViewing] = useState(false);
  const drawer = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (viewing && drawer.current && !drawer.current.open) drawer.current.showModal();
  }, [viewing]);
  const savedRows = setup.rows.filter(row => row.ready && row.savedResult);
  return <>
    <div className="hbdr-csi-method-footer">
      <span className="hbdr-csi-method-status" role="status" data-state={setup.loading ? 'loading' : setup.ready ? 'ready' : 'required'}>
        {setup.loading ? <Loader2 size={13} className="animate-spin" aria-hidden="true" /> : setup.ready ? <Check size={13} aria-hidden="true" /> : <CircleAlert size={13} aria-hidden="true" />}
        {setup.loading ? 'Checking configuration…' : setup.ready ? 'Configured' : 'Not configured'}
      </span>
      <div className="hbdr-csi-method-actions">
        {setup.ready && savedRows.length > 0 && <button type="button" onClick={() => setViewing(true)}>View</button>}
        <button type="button" disabled={setup.loading} onClick={onEdit}>{setup.ready ? 'Edit' : 'Configure'}</button>
      </div>
    </div>
    {viewing && <dialog ref={drawer} className="hbdr-protect-wizard is-preparing-backup hbdr-csi-storage-drawer is-view-csi-storage"
      aria-labelledby="hbdr-csi-storage-view-title" onClose={() => setViewing(false)}>
      <header className="hbdr-protect-wizard-header">
        <span className="hbdr-protect-wizard-mark"><ShieldCheck size={22} /></span>
        <h2 id="hbdr-csi-storage-view-title">CSI snapshot configuration</h2>
        <button type="button" aria-label="Close CSI snapshot configuration" onClick={() => drawer.current?.close()}><X size={20} /></button>
      </header>
      <div className="hbdr-protect-wizard-body">
        <div className="hbdr-protect-wizard-content">
          <div className="hbdr-snapshot-storage-table-scroll">
            <table className="hbdr-snapshot-storage-table">
              <thead><tr>{['Business StorageClass', 'CSI driver', 'Volumes', 'Snapshot class', 'Backup StorageClass'].map(label => <th scope="col" key={label}>{label}</th>)}</tr></thead>
              <tbody>{savedRows.map(row => <tr key={row.key}>
                <th scope="row">{row.storageClass}</th><td>{row.driver}</td>
                <td title={row.volumes.map(volume => `${volume.namespace}/${volume.name}`).join(', ')}>{row.volumes.length} PVC{row.volumes.length === 1 ? '' : 's'}</td>
                <td>{row.savedResult?.snapshotClass}</td><td>{row.savedResult?.temporaryStorageClass || row.storageClass}</td>
              </tr>)}</tbody>
            </table>
          </div>
        </div>
      </div>
      <footer className="hbdr-protect-wizard-footer"><div>
        <button type="button" onClick={() => drawer.current?.close()}>{editing ? 'Back to edit' : 'Back to DR setup'}</button>
      </div></footer>
    </dialog>}
  </>;
}
