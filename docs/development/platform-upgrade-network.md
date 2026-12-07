# Upgrade network failures

Release discovery has a 25-second total deadline, including GitHub metadata,
asset redirects and manifest bodies. Four workers process manifests, with the
newest entries queued first. Metadata GET reads use a 15-second HTTP timeout and at
most three attempts for network failures, HTTP 408/429/500/502/503/504. Backoff
and authentication requests honor cancellation and the enclosing deadline.
Malformed JSON, missing assets and permanent HTTP errors are not retried.

Manifest downloads prefer GitHub's official asset API with an exact
`application/octet-stream` Accept header, avoiding an extra github.com hop.
The published browser URL remains a fallback for asset metadata responses or
failed API downloads, bounded by the same total deadline.

The catalog retains failed versions with `manifestErrors[version]` instead of
silently hiding them or offering an older version as the latest. The response
shape remains `{items, cached, manifestErrors?}`. Successful catalogs cache for
five minutes; partial catalogs for 30 seconds. `?refresh=true` bypasses that
cache; upstream failures have a five-second retry backoff.

Image digest resolution shares connections, allows eight seconds per HTTP
request and three attempts within a 30-second per-image deadline. Importing a
release has a 60-second overall deadline. The existing immutable digest and
media-type checks remain mandatory; a mismatch is still rejected. No release
or upgrade job is created when validation fails. The returned error names the
component and image, preserves the underlying error and explains that upgrading
has not started. This change does not retry release writes or start upgrades.

The page separately bounds catalog fetches to 30 seconds. Pending/unavailable
manifests display loading/error states instead of `Not included`, and cannot
enable Upgrade. The real version and upgrade history remain readable when
remote discovery fails. Upgrade-start errors remain visible with component,
request ID and a retry action. Retrying metadata explicitly bypasses the cache.

Validation includes transient registry and token-service errors, transport
timeouts, cancellation, permanent failures, bounded concurrent manifest fetches,
manifest integrity, and page loading/error/retry behavior. The existing 159
installation is not replaced or upgraded by these diagnostics.
