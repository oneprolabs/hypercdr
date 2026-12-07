# Community update catalog

The release workflow publishes the **same signed bytes** as GitHub Release
attachments and `releases/ce-vX.Y.Z/manifest.json`. Historical manifests and
signatures are immutable. `latest.json` and its signature reference GitHub's
latest stable release, independently of the deployment result on host 47.

These generated files must only be changed through the release/synchronization
workflow. Synchronization commits do not rebuild images or deploy host 47.
There is no unsigned or GitHub REST API fallback in the platform.

`latest.json` uses schemaVersion 1, version, publishedAt (UTC RFC3339), manifest
(relative path), manifestSha256 (hex SHA256), and releaseUrl. `.sig` files are
base64 Ed25519 signatures over the exact corresponding file bytes.

The public trust root is bundled at
`backend/internal/httpserver/update-public-key.pub`. The private key must never
be committed. See `docs/development/static-update-catalog.md` for setup/recovery.
