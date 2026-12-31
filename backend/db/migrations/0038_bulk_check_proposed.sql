-- 0038_bulk_check_proposed.sql
--
-- Bulk checking proposed services runs in the background, so its progress and
-- per-service outcomes have to outlive the request and survive a restart. A job
-- has one row per selected service; the service row itself stays the source of
-- truth for profile and publication.
--
-- last_detected_at records the last profile-detection attempt for the admin
-- catalogue. It is nullable because rows that predate this migration have never
-- been checked.

alter table services add column if not exists last_detected_at timestamptz;

create table if not exists bulk_check_jobs (
  id          bigserial   primary key,
  created_by  bigint      references users (id) on delete set null,
  status      text        not null default 'running'
              check (status in ('running', 'completed', 'interrupted')),
  total       integer     not null check (total > 0),
  processed   integer     not null default 0 check (processed >= 0),
  published   integer     not null default 0 check (published >= 0),
  unmatched   integer     not null default 0 check (unmatched >= 0),
  failed      integer     not null default 0 check (failed >= 0),
  skipped     integer     not null default 0 check (skipped >= 0),
  created_at  timestamptz not null default now(),
  updated_at  timestamptz not null default now(),
  finished_at timestamptz
);

-- At most one bulk check runs at a time, so two staff members cannot double the
-- outbound page fetches by accident. A finished or interrupted job clears the
-- slot for the next one.
create unique index if not exists bulk_check_jobs_running_idx
  on bulk_check_jobs (status) where status = 'running';

create table if not exists bulk_check_items (
  job_id          bigint      not null references bulk_check_jobs (id) on delete cascade,
  service_id      bigint      not null,
  slug            text        not null default '',
  name            text        not null default '',
  outcome         text        not null default 'pending'
                  check (outcome in ('pending', 'published', 'unmatched', 'failed', 'skipped')),
  profile         text,
  error           text,
  last_detected_at timestamptz,
  updated_at      timestamptz not null default now(),
  primary key (job_id, service_id)
);

create index if not exists bulk_check_items_job_idx
  on bulk_check_items (job_id, outcome);
