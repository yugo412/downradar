-- 0029_pinned_services.sql
--
-- A pinned service is one staff put above the rest of the board while it is
-- drawing attention. It is a moment rather than a setting: the poller clears the
-- pin when the service is operational again, so a recovered service does not
-- keep the highlight.

alter table services add column pinned_at timestamptz;

create index services_pinned_idx on services (pinned_at) where pinned_at is not null;
