-- Separate the status a vendor publishes from the status calculated from its
-- components and the scope those components cover. Existing rows keep a null
-- source so the first poll after deploy can correct a derived-only row without
-- sending a downgrade alert.
alter table service_state add column if not exists status_source text;
alter table service_state add column if not exists reported_status text;
alter table service_state add column if not exists derived_status text;
alter table service_state add column if not exists source_updated_at timestamptz;
