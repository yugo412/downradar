-- 0037_incident_alerts.sql
--
-- An alert used to be only about a status change. It can now also cover the
-- incidents a status page reports: a new incident, an incident being resolved,
-- and in beta the updates an open incident goes through. The chosen events sit
-- on the subscription, so every channel and target of one alert shares them.
--
-- Existing subscriptions stay status only: the column default is a status
-- array, which PostgreSQL writes into every row that is already there. New
-- subscriptions are given the wider default by the store rather than by this
-- column, because an old client that omits the field on a new alert should get
-- the new default while the same omission on an existing alert keeps what it had.

alter table alert_subscriptions
    add column event_kinds text[] not null default '{status}';

alter table alert_subscriptions
    add constraint alert_subscriptions_event_kinds_check
    check (
        cardinality(event_kinds) > 0
        and event_kinds <@ array['status', 'incident_opened', 'incident_resolved', 'incident_updated']::text[]
    );

-- Deliveries become one outbox for status changes and incidents. An incident
-- delivery carries a snapshot copied at enqueue time, so a message still
-- describes the moment even if the incident moves on before the sender drains
-- it. The same columns on a status delivery hold the open incident shown as
-- context on a status notification.
alter table alert_deliveries
    add column kind text not null default 'status',
    add column incident_id bigint references incidents (id) on delete set null,
    add column incident_source_id text,
    add column incident_title text,
    add column incident_status text,
    add column incident_impact text,
    add column incident_url text,
    add column incident_started_at timestamptz,
    add column incident_resolved_at timestamptz;

alter table alert_deliveries
    add constraint alert_deliveries_kind_check
    check (kind in ('status', 'incident_opened', 'incident_resolved', 'incident_updated'));

drop index if exists alert_deliveries_pending_target_idx;

-- One pending status delivery per channel and watched thing, exactly as before,
-- and one pending delivery per channel, incident and incident event kind. An
-- incident row never conflicts with a status row or another incident's row.
create unique index alert_deliveries_pending_status_idx
    on alert_deliveries (channel_id, service_id, coalesce(component_id, 0))
    where sent_at is null and kind = 'status';

create unique index alert_deliveries_pending_incident_idx
    on alert_deliveries (channel_id, incident_id, kind)
    where sent_at is null and incident_id is not null;

create index alert_deliveries_incident_idx
    on alert_deliveries (service_id, incident_id, kind)
    where sent_at is null and incident_id is not null;

-- In-site notices can say which kind of alert event wrote them and carry the
-- incident line a status card or incident card shows.
alter table notifications
    add column event_kind text,
    add column incident_title text,
    add column incident_status text,
    add column incident_impact text,
    add column incident_url text;
