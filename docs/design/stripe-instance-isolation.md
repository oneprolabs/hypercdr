# Stripe platform instance isolation

HyperCDR reuses `platform_settings.platform_instance_id` as its deployment identity.
Migration 000068 changes only the default for future rows to UUID v4. Existing
identities (including 32-character historical IDs) are not rewritten. Platform
initialization creates settings; standalone billing also initializes missing settings
for the default organization without overwriting configured settings. Upserts and
restarts preserve the instance identity independently of the organization UUID.

Customer, Checkout Session and subscription metadata carry `instance_id` and
`organization_id`, alongside the legacy `hypercdr_tenant_id`. Checkout explicitly
sets `subscription_data.metadata`; Stripe does not copy session metadata there.
Customer creation and checkout/expiration/portal idempotency keys include the
instance identity. Products and prices may be shared between deployments.

Migration 000069 retains persisted creation keys for pre-upgrade customer/checkout
intents. Retrying those unfinished operations preserves both the original key and
original metadata parameters to avoid Stripe idempotency conflicts or duplicate
objects. Newly created intents use instance-scoped keys and metadata.

Existing local customer bindings are verified against the remote Customer before
checkout, portal access or reconciliation. Explicit foreign-instance or conflicting
organization metadata is never accepted. Webhooks with unknown local customers
or foreign metadata are acknowledged without entering the local inbox; transient
ownership lookup failures return 503 for Stripe retry. Reconciliation independently
validates customer and subscription ownership before updating entitlements.

Unmarked historical customers require an existing local customer binding. An
unmarked historical subscription additionally requires its exact local subscription
ID, or a locally recorded Checkout Session retrieved from Stripe whose completed
session identifies that subscription, customer and organization. Organization ID
alone cannot claim a subscription. Ambiguous ownership fails closed and requires
administrator review; this implementation does not rewrite Stripe metadata.

Each deployment needs its own public origin, webhook endpoint and endpoint signing
secret. A cloned database also clones its instance identity and payment bindings;
do not run the clone as an independent billing deployment without a controlled
identity/billing-binding separation. Historical unmarked bindings copied into both
databases cannot be disambiguated by metadata that never existed.

Validation uses isolated PostgreSQL databases and a fake Stripe provider: UUID
persistence, identical organization IDs on distinct instances, outgoing metadata,
customer idempotency separation, foreign webhook rejection/deduplication and
unmarked subscription rejection. No live Stripe resources are changed.
