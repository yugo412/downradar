-- 0032_service_groups.sql
--
-- A group collects the services that belong to one product, so Jira, Confluence
-- and the rest sit together under Atlassian. Staff name it and give it a url and
-- a logo; a service points at no more than one group, and deleting the group
-- leaves its services in place, ungrouped.

create table if not exists service_groups (
	id         bigint generated always as identity primary key,
	slug       text not null unique,
	name       text not null,
	url        text,
	logo_url   text,
	created_at timestamptz not null default now(),
	updated_at timestamptz not null default now()
);

-- The name is what the edit form autocompletes on, so two groups cannot share
-- one, whatever the case.
create unique index if not exists service_groups_name_key on service_groups (lower(name));

alter table services
	add column if not exists group_id bigint references service_groups (id) on delete set null;

create index if not exists services_group_idx on services (group_id) where group_id is not null;
