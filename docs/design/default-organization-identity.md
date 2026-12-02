# Default organization identity

New installations generate a cryptographically random UUID v4 for the built-in
Admin organization. Initialization stores that UUID in the singleton
`platform_organization_identity` record alongside the organization in one
transaction. An advisory lock serializes initialization. Restarts and upgrades
reuse the persisted UUID instead of generating another one.

Existing installations keep all organization IDs and related user, resource,
license and Stripe records unchanged. Migration 000067 records the historical
default organization when it exists; it does not rename or reassign it.
Auxiliary upgrade processes can still read the historical organization before
the API has applied the new migration.

Admin initialization, platform settings, platform releases and upgrade jobs,
default resource ownership, registration fallback and system-organization
protection resolve the persisted identity. The historical `DefaultTenantID`
constant is retained only for compatibility with old installations and fixtures;
it is not the ID to use when creating new resources.

Docker, Kubernetes and host installers share backend database initialization,
so no installer-generated environment variable or hardcoded UUID is required.
The identity table must be included in normal database backups. Restoring or
cloning a database preserves its organization IDs; it is not a fresh installation.
