import { useState } from 'react';
import { ClusterStorageValidationDrawer, type StorageValidationScope } from '../features/clusters/cluster-storage-validation-drawer';

export function ScopedStorageValidation({ clusterId, scope }: { clusterId?: string; scope: StorageValidationScope }) {
  const [open, setOpen] = useState(false);
  if (!clusterId) return null;
  return <div className="hbdr-scoped-storage-validation">
    <button type="button" className="hbdr-sv-subtle-link" onClick={() => setOpen(true)}>Test CSI snapshot capability</button>
    {open && <ClusterStorageValidationDrawer clusterId={clusterId} name="Selected namespace storage" scope={scope} onClose={() => setOpen(false)} />}
  </div>;
}
