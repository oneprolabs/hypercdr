import { useState } from 'react';
import { ModalFrame } from '../../components/modal-frame';
import { ScopedStorageValidation, useSnapshotStorageTasks } from '../../components/scoped-storage-validation';
import { snapshotStorageRows } from '../../components/snapshot-storage-model';
import { useSnapshotStorageInventory } from '../../components/use-snapshot-storage-inventory';

export function BackupStorageClassesDrawer({ clusterId, name, namespaces, onClose }: {
  clusterId: string;
  name: string;
  namespaces: string[];
  onClose: () => void;
}) {
  const [namespace, setNamespace] = useState('');
  const [revision, setRevision] = useState(0);
  const inventory = useSnapshotStorageInventory(clusterId, namespace ? [namespace] : [], !!namespace, revision);
  const storage = useSnapshotStorageTasks(clusterId, true);
  return <ModalFrame title="Backup StorageClasses" subtitle={name} onClose={onClose}>
    <label className="hbdr-snapshot-storage-parameters">Source namespace
      <select value={namespace} disabled={!!storage.active} onChange={event => setNamespace(event.target.value)}>
        <option value="">Select a namespace</option>
        {namespaces.map(value => <option key={value}>{value}</option>)}
      </select>
    </label>
    <p>Choose a namespace with a bound volume to identify its CSI driver and compatible StorageClasses.</p>
    {namespace && <ScopedStorageValidation key={namespace} managementOnly rows={snapshotStorageRows(inventory || [], storage.tasks || [])}
      storage={storage} loading={!inventory} inventoryError={inventory?.find(item => item.error)?.error || ''}
      conflict="" recheck={() => setRevision(value => value + 1)} onSaved={() => undefined} />}
    {inventory && !inventory.some(item => item.volumes.length || item.error) && <p>No data volumes found in this namespace.</p>}
  </ModalFrame>;
}
