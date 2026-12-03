create table takeover_handover_steps (
 task_id uuid not null references tasks(id) on delete cascade,
 tenant_id uuid not null references resource_scopes(id),
 step text not null check (step in ('business_validation','traffic_switch','source_isolation')),
 confirmed_by text not null check (length(confirmed_by)>0),
 confirmed_at timestamptz not null default now(),
 primary key(task_id,step)
);
create index takeover_handover_steps_tenant_idx on takeover_handover_steps(tenant_id,task_id);
