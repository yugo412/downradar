-- 0031_poll_runs_created_idx.sql
--
-- Fetch log rows are now pruned by age on a schedule. Without an index on the
-- timestamp every prune would scan the whole table, which is the largest one in
-- the database; this lets the cleanup find the oldest rows directly and delete
-- them in batches.

create index if not exists poll_runs_created_idx
  on poll_runs (created_at, id);
