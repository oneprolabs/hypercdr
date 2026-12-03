alter table tenant_subscriptions
 add column pending_schedule_id text not null default '',
 add column pending_quantity integer not null default 0 check (pending_quantity between 0 and 1000000),
 add column pending_effective_at timestamptz,
 add constraint tenant_subscription_pending_capacity_check check (
  (pending_quantity=0 and pending_schedule_id='' and pending_effective_at is null)
  or (pending_quantity>0 and pending_quantity<max_clusters and length(pending_schedule_id) between 1 and 255 and pending_effective_at is not null and pending_effective_at=period_end and not cancel_at_period_end)
 );

alter table tenant_subscription_history
 add column pending_quantity integer not null default 0,
 add column pending_effective_at timestamptz;
