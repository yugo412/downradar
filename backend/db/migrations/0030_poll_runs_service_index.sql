-- 0030_poll_runs_service_index.sql
--
-- The fetch log asks for the newest fifty runs of one service, ordered by
-- created_at desc, id desc. The old index stopped at created_at, so Postgres
-- still had to read every run of the service and sort them before applying the
-- limit: tens of thousands of rows on a busy vendor in a table that only grows.
--
-- The tie-breaker on id lets the same index satisfy the whole order, so the
-- scan can stop after the rows the page actually shows.

drop index if exists poll_runs_service_idx;

create index if not exists poll_runs_service_idx
  on poll_runs (service_id, created_at desc, id desc);
