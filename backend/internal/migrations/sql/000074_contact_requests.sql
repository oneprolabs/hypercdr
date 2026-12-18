create table contact_requests (
 id uuid primary key,
 inquiry_type text not null check (length(inquiry_type) between 1 and 80),
 name text not null check (length(name) between 1 and 120),
 company text not null check (length(company) between 1 and 200),
 email text not null check (length(email) between 3 and 254),
 phone text not null default '' check (length(phone) <= 80),
 country text not null default '' check (length(country) <= 100),
 message text not null default '' check (length(message) <= 4000),
 created_at timestamptz not null default now()
);
create index contact_requests_created on contact_requests(created_at desc);
