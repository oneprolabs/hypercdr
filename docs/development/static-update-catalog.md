# Signed static update catalog

## Publication order

The existing release build, immutable image digest verification, GitHub Releases
and host-47 deployment remain. The publication order is:

1. Build/test images, verify their digests, and generate `release-manifest.json` once.
2. Sign those exact manifest bytes with Ed25519. Generate/sign `latest.json`.
3. Upload the installer, checksum, manifest, index, and two signatures to the
   GitHub Release. New releases stay draft until all six assets are uploaded.
4. The reusable `sync-updates` workflow downloads these **same** release assets,
   verifies both signatures and the manifest SHA256, then commits the static
   catalog to `main`. Historical manifests cannot be replaced.
5. Deploy host 47. Its failure does not roll back publication or the catalog.

Catalog synchronization depends on `publish`, never on `deploy`. Deployment waits
for synchronization to finish but can still run if synchronization fails;
the overall workflow exposes the failed sync job. Rerun that job or dispatch
**Synchronize Update Catalog** with an already-published version. This does not
rebuild images, create a release or deploy host 47. Historical replay also
reconciles the actual GitHub latest release and cannot promote an older index.

The two external surfaces cannot be updated atomically. If synchronization
fails, GitHub publication remains available and the static index remains at its
previous version until repair. This mismatch is a failed operation, not reported
as a successful release. Pushes use the `github` remote and never force-push.
The synchronization script refuses to run outside a clean GitHub Actions checkout.

The release workflow is tag/manual-triggered; synchronization is reusable/manual,
not push-triggered. Its bot commit includes `[skip ci]`; main push checks also
exclude `updates/**`. Publication does not create a build/deploy loop.

## Files and trust

```
updates/community/latest.json
updates/community/latest.json.sig
updates/community/releases/ce-vX.Y.Z/manifest.json
updates/community/releases/ce-vX.Y.Z/manifest.json.sig
```

Signatures are base64 Ed25519 over exact file bytes. The index includes the
version, UTC publication time, relative manifest path, manifest SHA256 and GitHub
release link. The platform has a bundled public key, checks the channel, complete
required component entries, image digests, and matching version. Signed indexes
cannot downgrade an already-known version or replace its immutable manifest.
Changing only the remote public-key file cannot change the platform's trust root.

The initial `ce-v0.0.74` catalog uses the exact existing GitHub Release manifest,
signed for static distribution. Existing GitHub Release assets were not changed.
Future releases publish the same signed files to both locations automatically.

## Signing key setup

The GitHub Actions secret **HCDR_UPDATE_SIGNING_KEY** holds the PEM-encoded
Ed25519 private key. Its matching public key is committed at
`backend/internal/httpserver/update-public-key.pub` and embedded in the API binary.
Preparation fails before publishing a release when the secret is absent or does
not match that public key. Private keys must never enter the repository, logs,
release artifacts, installation packages or customer environments.

The initial private key is stored only in the operator runtime under
`/data/hypercdr-runtime/secrets/release-signing/update-ed25519.pem` (0600) and the
GitHub Actions secret. Keep a separate protected backup. Key replacement is a
deliberate trust-root change and must ship to installed platforms before changing
the publishing key; this implementation does not silently trust a newly downloaded key.

For an independently maintained fork, generate and back up its own key:

```sh
umask 077
openssl genpkey -algorithm ED25519 -out /secure/location/update-signing.pem
openssl pkey -in /secure/location/update-signing.pem -pubout \
  -out backend/internal/httpserver/update-public-key.pub
gh secret set HCDR_UPDATE_SIGNING_KEY --repo OWNER/REPO \
  < /secure/location/update-signing.pem
```

The public key must be committed and built into the fork's platform. Set
`HCDR_RELEASE_REPOSITORY=OWNER/REPO` for the default raw file source, or set a
custom `HCDR_UPDATE_BASE_URL`. An explicit `HCDR_UPDATE_PUBLIC_KEY_FILE` overrides
the embedded trust root for a custom distribution; protect this operator setting.
Compose passes both optional settings; public-key files can be mounted under
the existing `/deploy` installation mount. HTTP sources are rejected except
loopback endpoints used for local validation. There is no unsigned/API fallback.

## Platform checks and persistence

The browser calls the existing authenticated platform endpoint. The platform
downloads static files using HTTPS, not the GitHub Releases REST API:

* First check: index + index signature + target manifest + manifest signature.
* Unchanged release: only index + signature; reuse the verified manifest.
* Normal checks: hourly, with background jitter. Manual refresh: at least one
  minute between checks. Concurrent requests share one check; one browser closing
  does not cancel other users' check.
* Reads have an eight-second HTTP timeout and a 25-second overall check deadline.
  Only transient read failures receive limited retries.
* The signed cache survives API restarts and is reverified on load. Expired cache
  is served immediately while checking in the background; the page polls until
  that check finishes. Failed checks retain the last verified version, timestamp
  and precise warning. A failed target manifest stays visible but cannot enable
  Upgrade. Source/signature failures never become “Up to date”.

The atomic cache is `${HCDR_DEPLOY_DIR}/updates/community/verified-cache.json`;
historical signed manifests are retained in its `releases/` directory. This is
separate from the existing deployment-runner manifests in `/deploy/releases/`.
The installed release component list comes from `HCDR_RELEASE_MANIFEST_PATH`, so
remote discovery failure does not erase current release information.

The existing release import API still verifies registry digests, and existing
upgrade prechecks remain mandatory. This change does not add an offline installer
or a separate preparation wizard, and does not automatically upgrade a platform
or managed-cluster components.

## Validation and rollout

```sh
python3 scripts/tests/static-update-catalog.py
bash scripts/tests/release-workflow.sh
bash scripts/test-backend.sh ./internal/httpserver ./internal/config
bash scripts/tests/upgrade-runner.sh
bash scripts/tests/blue-green-deploy.sh
```

Run frontend lint/typecheck, affected tests and build, then check the real page in
149 in light/dark themes and a narrow viewport. Local preview serves the actual
published 74 manifest from the new catalog; it does not publish a new tag or run
the host-47 deployment. The official raw-file URL becomes available only after
these directory changes are pushed. Older platforms must first upgrade to a
version containing this reader; their existing code does not change remotely.
