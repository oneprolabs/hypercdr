create table stripe_billing_runtime (
 singleton boolean primary key default true check (singleton),
 mode text not null default 'test' check (mode in ('test','live')),
 updated_at timestamptz not null default now()
);
insert into stripe_billing_runtime(singleton) values(true);

create function stripe_active_mode() returns text language sql stable as
 $$ select mode from stripe_billing_runtime where singleton $$;

alter table tenant_stripe_customers add column billing_mode text not null default 'test' check (billing_mode in ('test','live'));
alter table tenant_stripe_checkouts add column billing_mode text not null default 'test' check (billing_mode in ('test','live'));
alter table stripe_webhook_inbox add column billing_mode text not null default 'test' check (billing_mode in ('test','live'));
alter table stripe_billing_settings add column billing_mode text not null default 'test' check (billing_mode in ('test','live'));
alter table tenant_subscriptions add column billing_mode text not null default 'test' check (billing_mode in ('test','live'));
alter table tenant_subscription_history add column billing_mode text not null default 'test' check (billing_mode in ('test','live'));

alter table tenant_stripe_checkouts drop constraint tenant_stripe_checkouts_tenant_id_fkey;
alter table tenant_subscription_history drop constraint tenant_subscription_history_tenant_id_fkey;
alter table tenant_stripe_customers drop constraint tenant_stripe_customers_pkey, drop constraint tenant_stripe_customers_customer_id_key,
 add primary key (tenant_id,billing_mode), add unique (customer_id,billing_mode);
alter table tenant_stripe_checkouts add foreign key (tenant_id,billing_mode) references tenant_stripe_customers(tenant_id,billing_mode) on delete cascade;
drop index tenant_stripe_checkout_pending;
create unique index tenant_stripe_checkout_pending on tenant_stripe_checkouts(tenant_id,billing_mode) where state in ('creating','open');
alter table tenant_stripe_checkouts drop constraint tenant_stripe_checkouts_session_id_key, add unique (session_id,billing_mode);
alter table stripe_webhook_inbox drop constraint stripe_webhook_inbox_pkey, add primary key (event_id,billing_mode);
alter table stripe_billing_settings drop constraint stripe_billing_settings_pkey, add primary key (singleton,billing_mode);
alter table tenant_subscriptions drop constraint tenant_subscriptions_pkey, drop constraint tenant_subscriptions_customer_id_key, drop constraint tenant_subscriptions_subscription_id_key,
 add primary key (tenant_id,billing_mode), add unique (customer_id,billing_mode), add unique (subscription_id,billing_mode);
alter table tenant_subscription_history drop constraint tenant_subscription_history_pkey,
 add primary key (tenant_id,billing_mode,revision),
 add foreign key (tenant_id,billing_mode) references tenant_subscriptions(tenant_id,billing_mode) on delete cascade;

alter table tenant_stripe_customers alter column billing_mode set default stripe_active_mode();
alter table tenant_stripe_checkouts alter column billing_mode set default stripe_active_mode();
alter table stripe_webhook_inbox alter column billing_mode set default stripe_active_mode();
alter table stripe_billing_settings alter column billing_mode set default stripe_active_mode();
alter table tenant_subscriptions alter column billing_mode set default stripe_active_mode();
alter table tenant_subscription_history alter column billing_mode set default stripe_active_mode();
