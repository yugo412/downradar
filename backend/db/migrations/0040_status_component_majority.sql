-- Component-majority policy replaces the vendor/last-worst overall status on
-- the next poll. Clear the source marker so that first poll can lower stored
-- statuses without sending a correction alert to existing subscribers.
update service_state set status_source = null where status_source is not null;
