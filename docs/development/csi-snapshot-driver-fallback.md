# CSI snapshot driver compatibility

HyperCDR's bundled Velero preserves its existing snapshot-class selection path.
Only a lookup with no classes matching the StorageClass provisioner enables the
bound-PV fallback. API failures and ambiguous legacy matches do not enable it.

The fallback reads `PVC.spec.volumeName`, retrieves that PV, and uses
`PV.spec.csi.driver` when it differs from the StorageClass provisioner. This
supports aggregating provisioners such as CCE Everest without changing customer
StorageClasses or VolumeSnapshotClasses, or hardcoding vendor names.

Fallback selection order:

1. PVC snapshot-class annotation.
2. Backup snapshot-class annotation for the real driver, then for the original
   provisioner (for existing configurations).
3. A uniquely Velero-labeled class matching the real driver.
4. A uniquely default-annotated class matching the real driver.
5. The sole class matching the real driver.

An explicit missing or incompatible class is an error, not permission to choose
another class. Ambiguous fallback choices are errors. Non-CSI PVs and unbound
PVCs cannot use this fallback; it does not change the selected backup method or
automatically switch to file-system backup. Failed snapshot creation does not
trigger another selection attempt.

Successful fallbacks log PVC, PV, provisioner, real CSI driver, and selected
snapshot class. Failure messages retain the identifying resource and driver
details. Snapshot data-mover exposure already copies the actual snapshot-content
driver; it does not use this StorageClass provisioner comparison.

Tests (from `third_party/velero`, with a new output directory outside the repository):

```bash
./deployments/prepare-patched-source.sh /data/hypercdr-runtime/validation/csi-driver-fallback
cd /data/hypercdr-runtime/validation/csi-driver-fallback
GOWORK=off go test ./pkg/util/csi ./pkg/backup/actions/csi ./pkg/exposer
```

Before rollout, build the managed Velero image and upgrade through HyperCDR's
managed runtime reconciliation, preserving image-bound capability annotations
and EnableCSI. Validate both server and node-agent readiness, then perform CCE
snapshot/data-mover/restore checks and existing-cluster regression checks. Unit
tests alone do not establish live-cluster compatibility.

References:

- https://github.com/velero-io/velero/issues/8277
- https://github.com/velero-io/velero/pull/9214
- https://velero.io/docs/main/csi/

## Saved source snapshot configuration

Application DR and the Clusters storage validation drawer use the same source
snapshot check. The read-only
`GET /api/v1/clusters/{id}/storage-validation?snapshotNamespace=<namespace>`
requests a fresh, correlated PVC/PV inventory from the Agent. The original GET
still returns validation tasks.

Send `sourceOnly: true`, one `storageClasses` value and a `selection`
containing `namespace`, `pvc` and `snapshotClass` to the existing POST
endpoint to start a check. An empty snapshot class requests the unique matching
candidate. The Agent reads the bound PV's CSI driver and verifies it again on
the isolated test volume, then checks snapshot creation and restored data.
Probe classes must use Delete policies for both volume reclamation and snapshot
content. Existing validation tasks and their cancellation use the normal
task protocol and owner-verified namespace cleanup.

POST `{"saveTaskId":"<task-id>"}` to the same endpoint to enable its successful
result. The API verifies the current source PVC and class fingerprint before
saving. The PostgreSQL validation task stores the original proof, including
resource UIDs, UTC stage times, and a separate UTC enablement marker.
Enabled proofs are scoped by tenant, source cluster, StorageClass and actual
CSI driver. A new class UID or changed relevant configuration invalidates the
affected proof. The new protection endpoint behavior verifies all selected PVC
configuration again and rejects incompatible choices for a single Backup.

The `snapshot-storage-selection-v1` Agent capability gates the read-only
inventory, explicit validation request and backup configuration. Plans created
with this check require an Agent that supports the new configuration. Backup
dispatch carries the enabled tuples and the Agent verifies current PVC/PV and
class fingerprints again. The Backup annotations carry the selected class per
driver and an explicit mode marker. Managed Velero `v1.18.2-hcdr.14` checks
the bound PV driver and rejects conflicting PVC annotations for those backups.
Existing snapshot plans without this requirement and file-level plans retain
their previous paths. Drill from a published restore point uses the existing
target storage mapping and recovery evidence.

The probe covers snapshot creation and restored data integrity. Object-storage
upload, cross-cluster recovery, and the managed Velero rollout are separate
verification steps.

### Dedicated backup temporary StorageClass

In source snapshot checks, **Copy to a dedicated StorageClass** starts with
the business class parameters. Edit them before starting the probe. The Agent
creates or reuses a dedicated class with Delete reclaim policy and without
the business class's default annotation. The test source PVC still uses the
business class. The restored test PVC uses the dedicated class. Saving enables
the pair, including the dedicated class UID and configuration fingerprint.
A deleted or changed dedicated class invalidates the corresponding proof.

Configured backups place the verified class mapping on the Backup and it is
carried into DataUpload. Without a dedicated class, the mapping explicitly
uses the business class. This takes precedence over the node-agent legacy
backupPVC mapping for configured backups. Legacy backups still use their
existing mapping. The dedicated class is retained for reuse across checks and
backups. Probe PVCs and snapshots are cleaned up independently.
