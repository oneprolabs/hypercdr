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
