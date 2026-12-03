# Subscription pricing

Free grants five worker nodes permanently. Cluster registration remains unlimited
in SaaS mode. Free capacity is enforced by the same store admission path used by
Sync, Drill and recovery, not just the UI. Existing overage state is cleared on subscription
refresh or admission when usage falls within the new allowance.

Flex costs USD 49 per subscribed node per month, or USD 490 per node per year.
Every subscribed node is charged, including the first five. Subscribed capacity
defaults to the current worker-node count, or six when usage is five or fewer.
Users can edit this estimate without changing their subscription. The UI keeps
billing cycle and capacity controls inside the Flex configuration section; selecting a
card or changing capacity never grants subscription access. The live price summary
provides a direct Subscribe to Flex action without a separate estimate-confirmation step.
Only verified Stripe payment reconciliation grants subscription access, never a
browser redirect. Production keys and live prices are rejected.

The private Stripe configuration supports `HCDR_STRIPE_FLEX_MONTHLY_PRICE_ID`
and `HCDR_STRIPE_FLEX_ANNUAL_PRICE_ID`; existing legacy price mappings are retained.
Checkout validates the selected price against its approved amount and billing
interval without requiring unrelated legacy prices to be configured.

Enterprise uses custom pricing with contract-defined capacity and terms. Contact
Sales opens a pricing inquiry form. Authenticated organization administrators can
record an inquiry at `POST /api/v1/saas/subscription/sales-request`. Records are
tenant- and actor-scoped, timestamped in UTC, audited, and stored in
`tenant_sales_requests`. This records a request only: it does not send a sales
email, create a Stripe product, charge money, or grant membership. Sales delivery
and contract activation are separate integrations.

Old Business monthly/annual subscriptions keep their existing prices and rights.
Their definitions remain internally available for historical Stripe verification,
but they are omitted from the public catalog and rejected by new quote/checkout
requests. Existing records are never rewritten as Enterprise.

The existing 30-day over-quota grace remains. New Sync, Drill and recovery tasks
(restore, takeover and failback) are restricted afterwards. Existing recovery
points are retained and running tasks are not interrupted. Registration, cleanup
and other management operations remain available. The subscription page shows
usage, grace status and an explicit Flex upgrade action when over quota.

## Adjusting an active Flex subscription

Node increases use Stripe's hosted confirmation flow with `always_invoice`:
only verified prorated payment activates additional capacity. Node decreases
use the same subscription and billing cycle, with the portal configuration's
`schedule_at_period_end.conditions` set to `decreasing_item_amount`. Stripe
creates the schedule after confirmation. There is no immediate refund or quota
reduction; the lower quantity and recurring price apply at the next renewal.
Requested capacity must be a positive whole number, not below current worker
usage. Moving to Free uses the separate period-end cancellation flow.

Reconciliation validates the customer, platform instance, subscription, price,
schedule and next phase before persisting the scheduled quantity/effective date.
This pending change is historical subscription data, not effective entitlement.
The subscription page shows current and scheduled capacity separately. To edit
a pending change, cancel it with confirmation and choose a new quantity. This
releases (never cancels) the schedule, retaining the existing subscription and
current capacity. Other subscription changes are blocked while a schedule is
attached, preventing conflicting changes. Unknown/complex schedules require
review instead of being silently overwritten. A later usage increase does not
silently rewrite the scheduled quantity; normal over-quota grace applies.
Once a previously recorded reduction takes effect, reconciliation releases its
remaining schedule without changing the subscription. This avoids blocking
further node adjustments for another billing period.

Webhook endpoints should include `subscription_schedule.created`, `.updated`,
`.released`, `.completed`, `.canceled` and `.aborted`, in addition to existing
subscription and invoice events. Periodic reconciliation remains the fallback.
