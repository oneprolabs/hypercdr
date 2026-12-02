create table platform_organization_identity (
  singleton boolean primary key default true check (singleton),
  tenant_id uuid not null unique references resource_scopes(id)
);

insert into platform_organization_identity(singleton,tenant_id)
select true,id from resource_scopes
where id='00000000-0000-0000-0000-000000000001';
