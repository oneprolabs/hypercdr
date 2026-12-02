create table tenant_sales_requests (
 id uuid primary key,
 tenant_id uuid not null references resource_scopes(id) on delete cascade,
 actor_id uuid references users(id) on delete set null,
 email text not null check (length(email) between 3 and 254),
 company text not null check (length(company) between 1 and 200),
 nodes integer not null check (nodes between 1 and 1000000),
 requirements text not null check (length(requirements) <= 2000),
 created_at timestamptz not null default now()
);
create index tenant_sales_requests_tenant_created on tenant_sales_requests(tenant_id, created_at desc);
