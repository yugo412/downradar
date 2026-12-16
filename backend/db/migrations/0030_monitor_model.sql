-- 0030_monitor_model.sql
--
-- User-created monitors share the services and components tables with the
-- status pages the poller reads, so the vendor pages, state history and alert
-- delivery work through one code path. `kind` separates the two: the status-page
-- poller and its detection queue only read status_page rows, and the monitor
-- runner only reads monitor rows.
--
-- A monitor component's check configuration sits beside the component, not on
-- the service, because one monitor can have several URLs and later check kinds
-- extend the same row. Poll runs gain the component so one check per URL can be
-- recorded next to the vendor-level fetch rows.

alter table services
  add column if not exists kind text not null default 'status_page'
    check (kind in ('status_page', 'monitor'));

create index if not exists services_monitor_poll_idx
  on services (slug) where kind = 'monitor' and active and status = 'published' and not paused;

create table if not exists component_checks (
    component_id bigint primary key references components (id) on delete cascade,
    kind         text        not null default 'http' check (kind in ('http')),
    url          text        not null,
    timeout_ms   integer     not null default 10000
        check (timeout_ms > 0 and timeout_ms <= 30000),
    created_at   timestamptz not null default now(),
    updated_at   timestamptz not null default now()
);

alter table poll_runs
  add column if not exists component_id bigint references components (id) on delete cascade;

create index if not exists poll_runs_component_idx
  on poll_runs (component_id, created_at desc) where component_id is not null;
