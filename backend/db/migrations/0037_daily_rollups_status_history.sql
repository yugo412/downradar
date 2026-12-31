-- 0037_daily_rollups_status_history.sql
--
-- The daily rollup covers both a service's overall status and each component's
-- status, with the seconds actually observed. The old primary key assumed every
-- row belonged to a component; a nullable component_id needs two partial unique
-- indexes instead, one for the service row and one for each component row.

alter table daily_rollups
    add column if not exists service_id bigint references services (id) on delete cascade,
    add column if not exists tracked_seconds integer not null default 0;

update daily_rollups dr
set service_id = c.service_id
from components c
where dr.component_id = c.id and dr.service_id is null;

alter table daily_rollups
    drop constraint if exists daily_rollups_pkey;

alter table daily_rollups alter column component_id drop not null;
alter table daily_rollups alter column service_id set not null;

create unique index if not exists daily_rollups_service_day_idx
    on daily_rollups (service_id, day) where component_id is null;
create unique index if not exists daily_rollups_component_day_idx
    on daily_rollups (component_id, day) where component_id is not null;

alter table daily_rollups
    add constraint daily_rollups_tracked_seconds_check
        check (tracked_seconds >= 0 and tracked_seconds <= 86400),
    add constraint daily_rollups_status_sum_check
        check (ok_seconds + degraded_seconds + partial_seconds + major_seconds
               + maintenance_seconds + unknown_seconds <= tracked_seconds),
    add constraint daily_rollups_seconds_nonnegative_check
        check (ok_seconds >= 0 and degraded_seconds >= 0 and partial_seconds >= 0
               and major_seconds >= 0 and maintenance_seconds >= 0 and unknown_seconds >= 0);
