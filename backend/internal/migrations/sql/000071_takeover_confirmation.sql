create table takeover_confirmations (
 task_id uuid primary key references tasks(id) on delete cascade,
 tenant_id uuid not null references resource_scopes(id),
 confirmed_by text not null check (length(confirmed_by)>0),
 confirmed_at timestamptz not null default now()
);
create index takeover_confirmations_tenant_idx on takeover_confirmations(tenant_id);

create index tasks_takeover_retirement_idx on tasks(tenant_id, (payload->>'recoveryTaskId'), created_at desc, id desc)
where type='protection-cleanup' and payload->>'cleanupMode'='takeover';

create function takeover_lifecycle(recovery_task_id uuid) returns jsonb language sql stable as $$
 select jsonb_build_object(
  'state',case
   when retirement.status='succeeded' then 'retired'
   when retirement.status in ('queued','dispatched','accepted','running','syncing','finalizing','canceling') then 'retiring'
   when retirement.id is not null then 'retirement_failed'
   when confirmation.task_id is not null then 'taken_over'
   when recovery.status='succeeded' then 'awaiting_confirmation'
   when recovery.status in ('queued','dispatched','accepted','running','syncing','finalizing','canceling') then 'restoring'
   else 'restore_failed' end,
  'confirmed',confirmation.task_id is not null,
  'confirmedBy',confirmation.confirmed_by,
  'confirmedAt',confirmation.confirmed_at,
  'cleanupTaskId',retirement.id)
 from tasks recovery
 left join takeover_confirmations confirmation on confirmation.task_id=recovery.id and confirmation.tenant_id=recovery.tenant_id
 left join lateral (
  select cleanup.id,cleanup.status from tasks cleanup
  where cleanup.tenant_id=recovery.tenant_id and cleanup.type='protection-cleanup'
   and cleanup.payload->>'cleanupMode'='takeover' and cleanup.payload->>'recoveryTaskId'=recovery.id::text
  order by cleanup.created_at desc,cleanup.id desc limit 1
 ) retirement on true
 where recovery.id=recovery_task_id and recovery.type='takeover'
$$;
