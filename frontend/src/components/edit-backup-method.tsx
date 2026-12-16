import { useEffect, useState } from 'react';
import { ShieldCheck } from 'lucide-react';
import type { DataProtectionSettings } from '../features/recovery/data-protection-model';
import { CSISnapshotConfigurationActions, CSISnapshotSetupDrawer, useCSISnapshotSetup } from './csi-snapshot-setup';
import './edit-backup-method.css';

type Props = {
  open: boolean;
  clusterId?: string;
  namespaces: string[];
  sourceStorageClasses?: { name: string; provisioner: string }[];
  needsPVCs: boolean;
  value: DataProtectionSettings | undefined;
  onChange: (value: DataProtectionSettings) => void;
  onValidityChange: (valid: boolean) => void;
};

export function EditBackupMethod(props: Props) {
  const [editingStorage, setEditingStorage] = useState(false);
  const snapshotMode = props.value?.mode === 'snapshot-crash-consistent';
  const setup = useCSISnapshotSetup({
    enabled: props.open && snapshotMode && props.needsPVCs, needsPVCs: props.needsPVCs,
    clusterId: props.clusterId, namespaces: props.namespaces, combined: true,
    sourceStorageClasses: props.sourceStorageClasses,
  });
  const valid = !props.value?.mode || props.value.mode === 'live-filesystem' || (snapshotMode && setup.ready && !setup.running);
  useEffect(() => { props.onValidityChange(valid); }, [valid, props.onValidityChange]);
  return <section className="hbdr-config-section hbdr-protect-backup-method hbdr-edit-backup-method" aria-label="Backup method">
    <div className="hbdr-config-section-head"><ShieldCheck size={17} /><strong>Backup method</strong></div>
    <div className="hbdr-protect-wizard-options">
      <div className={`hbdr-csi-method${snapshotMode ? ' is-selected' : ''}`}>
        <label>
          <input type="radio" name="edit-backup-method" checked={snapshotMode} onChange={() => props.onChange({ mode: 'snapshot-crash-consistent' })} />
          <span><strong>CSI snapshots</strong><small>Crash-consistent snapshots. Apps keep running.</small></span>
        </label>
        {snapshotMode && props.needsPVCs && <CSISnapshotConfigurationActions editing setup={setup} onEdit={() => setEditingStorage(true)} />}
      </div>
      <label className={!props.value?.mode || props.value.mode === 'live-filesystem' ? 'is-selected' : ''}>
        <input type="radio" name="edit-backup-method" checked={!props.value?.mode || props.value.mode === 'live-filesystem'} onChange={() => props.onChange({ mode: 'live-filesystem', riskAcknowledgement: 'live-filesystem-no-application-consistency-v1' })} />
        <span><strong>File-level backup</strong><small>Live files, no snapshots. Consistency is not guaranteed.</small></span>
      </label>
    </div>
    {props.value?.mode === 'application-consistent' && <p role="alert">Select CSI snapshots or file-level backup. Application stop/freeze coordination is no longer supported.</p>}
    {snapshotMode && props.needsPVCs && <p className="hbdr-edit-backup-method-note">After saving, new syncs use the checked CSI storage configuration for this cluster.</p>}
    {editingStorage && <CSISnapshotSetupDrawer targetNames={props.namespaces} panel={setup.panel} running={setup.running} onClose={() => setEditingStorage(false)} editing />}
  </section>;
}
