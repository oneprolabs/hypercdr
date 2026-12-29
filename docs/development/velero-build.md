# HyperCDR Velero

This repository keeps the Velero source used by HyperCDR.

Current baseline:

- Upstream Velero version: `v1.19.0`
- Upstream commit: `037f46918b63b9d4141e4051a22380802c2d615a`
- Deployed runtime image: use the active release manifest; historical fix tags are not the current deployment source.
- Source directory: `third_party/velero/`

The HyperCDR platform repository does not build Velero as part of the platform
or agent build. The runtime image is built from the source in this repository
with the upstream Dockerfile workflow. Platform deployment consumes that published image and the
bundled CRDs kept in `backend/internal/veleroassets`.

HyperCDR builds use the upstream Dockerfile and are published with an immutable
`v1.19.0-hcdr.N` tag. Future source extensions are maintained in this
directory and must pass the platform backup and Drill regression suite.

## Build and publish

Run the release build from the repository root. It stages the Velero source and
pinned Kopia fork outside the repository, applies the maintained build-time
patches, and builds with the upstream Dockerfile.

```bash
bash scripts/release/build-velero.sh --registry REGISTRY/NAMESPACE --push
```

The script verifies the upstream baseline, the three runtime binaries and the
`cnb:cnb` runtime user before publishing. Use the published digest as the
deployment identity. The 1.19 release uses AWS, Azure and GCP plugins from the
v1.15 series.

Velero 1.19 uses Kopia for file-system backups and CSI data movement. Legacy
Restic restore and maintenance require a compatible 1.18 runtime.

## v1.18 runtime defaults

- Velero backup workers: 2. Velero queues backups whose namespace sets overlap.
- Node-agent data movement workers per node: 2.
- Node-agent prepare queue length: 4.
- DataMover cache PVC: enabled when the cluster reports a default StorageClass;
  backups below 1024 MiB stay on ephemeral cache.
- Incremental bytes: read from v1.18 `DataUpload` and `PodVolumeBackup` status
  and stored separately from logical volume size.

## HyperCDR v1.18.2 fixes

- `v1.18.2-hcdr.2` clamps a small Kopia cached-byte accounting skew to zero so
  `incrementalBytes` can never be negative.
- A completed `DataUpload` or `PodVolumeBackup` with an omitted
  `incrementalBytes` field is treated as a known zero. The Velero API uses
  `omitempty`, so zero is normally absent from the serialized object.
- Restore-point `totalBytes` and `volumeBytes` describe the logical protected
  data. `uploadedBytes` and `uploadedVolumeBytes` describe bytes uploaded by
  that backup. For a fully deduplicated backup, uploaded volume bytes are zero
  while logical volume bytes remain unchanged.
- Comm Agent `v20260805.4` carries the known-zero value through terminal task
  size aggregation. Earlier agents could incorrectly replace it with the
  logical volume size.
- `scripts/release/build-velero.sh` passes the image tag as the binary version;
  the image tag and `velero version` output must therefore match.
- Terminal task completion explicitly clears the last running
  `volumeProgress` sample. This prevents a succeeded task from displaying a
  stale `InProgress` volume while retaining final restore-point size data.

## Release gate

Before making a custom image the platform default:

1. Compare its runtime user, architecture, image layout, Velero version, and binary inventory with the upstream image.
2. Deploy the same immutable image digest to the Velero deployment and every
   node-agent pod.
3. Create a new backup through the HyperCDR platform, not by manually creating
   a Velero CR.
4. Run a cross-cluster Drill from that recovery point.
5. Verify the Restore and PodVolumeRestore completed, workloads are Ready, PVCs
   are Bound, and application data matches the source data.
6. Run the platform backend, agent, and frontend build/test suites.

## Rollback validation

Keep the previous Velero image, the matching plugin digests and its CRD bundle
together. When reverting from Velero 1.19 to 1.18, apply the 1.18 CRDs as part of
the managed rollback. The 1.19 DataDownload and PodVolumeRestore schemas
require `spec.restoreType`, which 1.18 does not set. Server and node-agent
readiness alone does not verify the ability to restore.

Verify a CSI and a file-system recovery point from before the upgrade and
repeat with recovery points written by the candidate. Confirm application data
after each Drill.
