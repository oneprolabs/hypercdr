alter table tenant_stripe_customers add column creation_key text;
update tenant_stripe_customers set creation_key='hcdr-sandbox-customer-' || tenant_id::text;
alter table tenant_stripe_checkouts add column creation_key text;
update tenant_stripe_checkouts set creation_key='hcdr-sandbox-checkout-' || id::text;
