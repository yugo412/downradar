-- The home page reads the newest open and resolved incidents separately, so
-- these partial indexes bound each scan without sorting the whole timeline.
create index if not exists incidents_open_started_idx
  on incidents (started_at desc)
  where resolved_at is null and started_at is not null;

create index if not exists incidents_resolved_idx
  on incidents (resolved_at desc)
  where resolved_at is not null and started_at is not null;
