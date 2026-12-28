# Cluster storage validation

Storage validation is an explicit, isolated test, independent of synchronization.
It does not stop applications or mount business PVCs. Registration and file-level
backups do not depend on an actual storage validation result.

## API and transport

- `GET /api/v1/clusters/{id}/storage-validation` returns persisted validation tasks.
- `POST` accepts `storageClasses` and `discoverOnly`. Discovery lists all classes
  and actual PVC references. An empty selection for an actual test selects classes
  with business PVCs. At most 64 explicitly selected classes are accepted.
- Requests use the cluster tenant and `cluster.manage` permission. Task creation
  locks the cluster row to atomically reject a second unfinished validation task.
- The `storage-validation` command is additive; older Agents reject unsupported
  commands without affecting ordinary backups. Upgrade the communication Agent
  before using this feature.
- Results are stored in task payload `storageValidation`, including source,
  snapshot and effective temporary classes, stages, UTC timestamps and errors.

## Test lifecycle

The Protection wizard exposes an optional subtle text link only in CSI mode.
Its centered dialog scopes the inventory to PVC storage classes referenced by
the selected namespaces, deduplicating classes across namespaces. Empty PVC
scopes never fall back to testing all business classes.

Wizard requests use `sourceOnly: true`: the source and restored test PVC both
use the business StorageClass with RWO, ignoring `backupPVC` mappings. This mode
requires the live Agent capability `source-storage-validation-v1`; older Agents
are rejected with an upgrade instruction rather than silently testing a mapped
class. Cluster-level tests retain their existing effective-backup-mapping mode.
Results carry `sourceOnly`, and inventory carries `sourceFingerprint` separately
from the mapped fingerprint. The UI never reuses results across these modes.
Passing results are reused for 24 hours while the corresponding configuration
fingerprint is unchanged; explicit retests remain available. This does not prove
that a modified dedicated backup class will work or guarantee fast cloning.

The Agent tests selected classes sequentially. It reads the effective Velero
`backupPVC` mapping, including `readOnly`, rather than changing storage parameters
for arbitrary CSI drivers. Unknown drivers use standard CSI provisioning.

Each test provisions an isolated 1 GiB source PVC, writes and fsyncs known data,
creates a CSI snapshot, restores a temporary PVC and verifies the restored data.
Only a unique matching snapshot class with `Delete` policy is currently accepted;
ambiguous classes and `Retain` policies return an explicit prerequisite failure.
In Prepare CSI snapshots, a business StorageClass with `Retain` can be kept.
Click **New** to create a compatible backup StorageClass with `Delete` reclaim
policy, select it and a matching snapshot class, then click **Apply**. The
validation provisions both test volumes with the backup class in this case.
The business class and existing volumes keep their reclaim policy.
The test Pod reuses the configured Agent image and its dedicated
`storage-validation-probe` subcommand, avoiding an additional public image pull.
It has no service account token, runs non-root and has bounded CPU/memory.

The namespace name and ownership marker are derived from the task and class.
Deletion uses the recorded namespace UID as a precondition. A namespace collision
without matching ownership is never deleted. Cleanup uses a separate deadline,
including when the test is canceled or fails; cleanup errors prevent a passing
result. Validation tasks are recorded in the Agent ledger for restart recovery.

## Interpretation and limits

Read-only prerequisites and actual validation are separate. Unverified is not
unsupported. A passed small-volume test does not certify fast cloning, database
application consistency, object-storage uploads, large-volume performance or
every volume in that class. Drivers not tested in a real environment must not be
advertised as verified.

New installations must grant the communication Agent list/get/create/delete
access for isolated namespaces, Pods, PVCs and CSI snapshots, plus read access to
StorageClasses, snapshot classes and the node-agent ConfigMap. Existing managed
registration permissions must remain compatible with these operations.

Session shutdown cancels local task observers, not the underlying Velero backup.
A canceled snapshot completion read must not emit `SNAPSHOT_COMPLETION_UNPROVEN`
or request backup cancellation. The durable task ledger remains recoverable, so
the replacement session can re-read the backup and verify its final evidence.
Closed sessions likewise must not publish status-read failures caused by their
observer cancellation. Genuine evidence failures in an active session still fail
closed; a task deadline or an explicit user abort retains its existing semantics.
