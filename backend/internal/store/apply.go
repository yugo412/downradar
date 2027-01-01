package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"downradar.info/backend/internal/adapters"
)

// alertSettleWindow is how long a new status has to last before its alert is
// sent. A vendor that flips back and forth within it gets one message for the
// state it finally settles in, not one per poll.
const alertSettleWindow = 5 * time.Minute

// FromFirstCheck marks a delivery written when a monitor's first completed
// check found it not ok. It is not a stored health value; the notifier draws it
// as the first check rather than as a previous status.
const FromFirstCheck = "first_check"

// incidentUpdateSettleWindow is longer than the status window: incident updates
// can arrive as a rapid sequence of status or impact moves, and one message
// after they settle is more useful than each step.
const incidentUpdateSettleWindow = 15 * time.Minute

// resolvedIncidentStatuses are the provider and adapter words that mean an
// incident is over even when the source did not fill in resolved_at. Status is
// normalised to lower case with spaces and hyphens turned into underscores
// before matching.
var resolvedIncidentStatuses = []string{
	"resolved", "completed", "finished", "canceled", "cancelled",
	"postmortem", "closed", "done", "fixed",
}

func incidentStatusKey(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	status = strings.ReplaceAll(status, " ", "_")
	status = strings.ReplaceAll(status, "-", "_")
	return status
}

// incidentResolved reports whether an incident is over, by timestamp or by a
// terminal status token.
func incidentResolved(status string, resolvedAt *time.Time) bool {
	if resolvedAt != nil {
		return true
	}
	key := incidentStatusKey(status)
	for _, token := range resolvedIncidentStatuses {
		if key == token {
			return true
		}
	}
	return false
}

func (s *Store) ApplyReport(ctx context.Context, serviceID int64, rep adapters.Report) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("apply: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var kind string
	var includeFiltered bool
	err = tx.QueryRow(ctx, `select kind, cardinality(include_components) > 0 from services where id = $1`, serviceID).Scan(&kind, &includeFiltered)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("apply: read service kind: %w", err)
	}
	if kind != ServiceKindStatusPage {
		return false, ErrNotMonitor
	}

	changedAt := rep.FetchedAt
	if changedAt.IsZero() {
		changedAt = time.Now().UTC()
	}

	if err := s.guardPageIdentity(ctx, tx, serviceID, rep.PageID); err != nil {
		return false, err
	}
	if err := s.storeRawPayload(ctx, tx, serviceID, changedAt, rep); err != nil {
		return false, err
	}

	changed := false
	seen := make([]string, 0, len(rep.Components))
	unknownStatuses := make([]string, 0)

	for _, c := range rep.Components {
		if c.SourceID == "" {
			continue
		}
		seen = append(seen, c.SourceID)

		var compID int64
		err := tx.QueryRow(ctx, `
			insert into components (service_id, source_id, name, group_name, position, active, updated_at)
			values ($1, $2, $3, $4, $5, true, now())
			on conflict (service_id, source_id) do update set
				name       = excluded.name,
				group_name = excluded.group_name,
				position   = excluded.position,
				active     = true,
				updated_at = now()
			returning id`,
			serviceID, c.SourceID, c.Name, nullify(c.Group), c.Position,
		).Scan(&compID)
		if err != nil {
			return false, fmt.Errorf("apply: upsert component %s: %w", c.SourceID, err)
		}

		if c.Status == adapters.HealthUnknown {
			unknownStatuses = append(unknownStatuses, c.Name)
		}

		// A source that stamps each component itself is more precise than the
		// fetch time, so its time wins when it has one.
		componentChangedAt := c.ChangedAt
		if componentChangedAt.IsZero() {
			componentChangedAt = changedAt
		}
		sourceChangedAt := c.ChangedAt
		if sourceChangedAt.IsZero() {
			sourceChangedAt = rep.SourceUpdatedAt
		}
		didChange, err := s.applyComponentState(ctx, tx, serviceID, compID, c.Status, componentChangedAt, sourceChangedAt)
		if err != nil {
			return false, err
		}
		changed = changed || didChange
	}

	if len(seen) > 0 || rep.ReplaceComponents {
		if _, err := tx.Exec(ctx, `
			update components set active = false, updated_at = now()
			where service_id = $1 and active and source_id <> all($2)`, serviceID, seen,
		); err != nil {
			return false, fmt.Errorf("apply: deactivate removed components: %w", err)
		}
	}

	status, source, derived := adapters.EvaluateOverall(rep.Kind, includeFiltered, rep.Global, rep.Components, rep.Incidents)
	state := serviceStateUpdate{
		status:   status,
		source:   source,
		derived:  derived,
		reported: rep.Global,
	}
	if source == adapters.StatusSourceDerived {
		state.reported = ""
		state.sourceUpdatedAt = nil
		state.legacyCorrection = true
	} else {
		state.reported = status
		state.sourceUpdatedAt = nullTime(rep.SourceUpdatedAt)
	}
	didChange, err := s.applyServiceState(ctx, tx, serviceID, state, changedAt, rep.SourceUpdatedAt)
	if err != nil {
		return false, err
	}
	changed = changed || didChange

	for _, inc := range rep.Incidents {
		if inc.SourceID == "" {
			continue
		}

		// Read what was there before the upsert, both to tell which kind of
		// incident event this is and to see whether anything actually moved.
		var prior struct {
			ID         int64
			Name       string
			Status     string
			Impact     string
			ResolvedAt *time.Time
			URL        string
		}
		hadPrior := true
		err := tx.QueryRow(ctx, `
			select id, name, status, coalesce(impact, ''), resolved_at, coalesce(url, '')
			from incidents
			where service_id = $1 and source_id = $2`, serviceID, inc.SourceID,
		).Scan(&prior.ID, &prior.Name, &prior.Status, &prior.Impact, &prior.ResolvedAt, &prior.URL)
		if errors.Is(err, pgx.ErrNoRows) {
			hadPrior = false
		} else if err != nil {
			return false, fmt.Errorf("apply: read incident %s: %w", inc.SourceID, err)
		}
		priorResolved := hadPrior && incidentResolved(prior.Status, prior.ResolvedAt)
		newResolved := incidentResolved(inc.Status, inc.ResolvedAt)

		// The row the page shows is only rewritten when something about the
		// incident actually moved. A poll that brings back the same incident
		// returns no row, which is how the poller knows the incident list does
		// not need re-reading.
		var incidentID int64
		err = tx.QueryRow(ctx, `
			insert into incidents (service_id, source_id, name, status, impact,
			                       started_at, resolved_at, url, updated_at)
			values ($1, $2, $3, $4, $5, $6, $7, $8, now())
			on conflict (service_id, source_id) do update set
				name        = excluded.name,
				status      = excluded.status,
				impact      = excluded.impact,
				resolved_at = excluded.resolved_at,
				url         = excluded.url,
				updated_at  = now()
			where (incidents.name, incidents.status, incidents.impact,
			       incidents.resolved_at, incidents.url)
			      is distinct from
			      (excluded.name, excluded.status, excluded.impact,
			       excluded.resolved_at, excluded.url)
			returning id`,
			serviceID, inc.SourceID, inc.Name, inc.Status, nullify(inc.Impact),
			nullTime(inc.StartedAt), inc.ResolvedAt, nullify(inc.URL),
		).Scan(&incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("apply: upsert incident %s: %w", inc.SourceID, err)
		}
		changed = true

		eventKind := ""
		switch {
		case !hadPrior:
			if !newResolved {
				eventKind = EventIncidentOpened
			}
		case !priorResolved && newResolved:
			eventKind = EventIncidentResolved
		case priorResolved && !newResolved:
			eventKind = EventIncidentOpened
		case !priorResolved && !newResolved:
			eventKind = EventIncidentUpdated
		}
		if eventKind == "" {
			continue
		}

		resolvedSnapshot := inc.ResolvedAt
		if eventKind == EventIncidentResolved && resolvedSnapshot == nil {
			resolvedSnapshot = &changedAt
		}
		if err := s.enqueueIncidentAlerts(ctx, tx, serviceID, incidentID, eventKind, inc, resolvedSnapshot, changedAt); err != nil {
			return false, err
		}
	}

	// Attach the open incident of this moment to any status delivery that is
	// still waiting, so a status change and the incident opened in the same poll
	// reach the reader together and the context is never an older incident.
	if err := s.attachIncidentContext(ctx, tx, serviceID); err != nil {
		return false, err
	}

	if _, err := tx.Exec(ctx,
		`update services set last_polled_at = now(), next_poll_at = null, poll_refusals = 0
		 where id = $1`, serviceID,
	); err != nil {
		return false, fmt.Errorf("apply: update last_polled_at: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		insert into poll_runs (service_id, ok, http_status, components_found, unknown_statuses, duration_ms, created_at)
		values ($1, true, $2, $3, $4, $5, $6)`,
		serviceID, rep.HTTPStatus, len(rep.Components), unknownStatuses, rep.DurationMS, changedAt,
	); err != nil {
		return false, fmt.Errorf("apply: insert poll_run: %w", err)
	}

	if err := s.rollupAfterPoll(ctx, tx, serviceID, changedAt); err != nil {
		return false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("apply: commit: %w", err)
	}
	return changed, nil
}

func (s *Store) applyComponentState(
	ctx context.Context, tx pgx.Tx, serviceID, compID int64,
	status adapters.Health, changedAt, sourceChangedAt time.Time,
) (bool, error) {
	var prev string
	err := tx.QueryRow(ctx,
		`select status from component_state where component_id = $1`, compID,
	).Scan(&prev)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := tx.Exec(ctx, `
			insert into component_state (component_id, status, changed_at)
			values ($1, $2, $3)`, compID, string(status), changedAt); err != nil {
			return false, fmt.Errorf("apply: insert component_state: %w", err)
		}
		return true, s.insertEvent(ctx, tx, serviceID, &compID, "", status, changedAt, sourceChangedAt)

	case err != nil:
		return false, fmt.Errorf("apply: read component_state: %w", err)

	case prev == string(status):
		return false, nil

	default:
		if _, err := tx.Exec(ctx, `
			update component_state set status = $2, changed_at = $3, updated_at = now()
			where component_id = $1`, compID, string(status), changedAt); err != nil {
			return false, fmt.Errorf("apply: update component_state: %w", err)
		}
		if err := s.enqueueComponentAlerts(ctx, tx, serviceID, compID, prev, string(status), changedAt); err != nil {
			return false, err
		}
		return true, s.insertEvent(ctx, tx, serviceID, &compID, prev, status, changedAt, sourceChangedAt)
	}
}

type serviceStateUpdate struct {
	status          adapters.Health
	source          adapters.StatusSource
	reported        adapters.Health
	derived         adapters.Health
	sourceUpdatedAt *time.Time
	// legacyCorrection is set for a derived status-page verdict so the first
	// poll after the source column arrives can lower an old worst-of-components
	// state without waking subscribers. Monitors keep alerting normally.
	legacyCorrection bool
}

func (s *Store) applyServiceState(
	ctx context.Context, tx pgx.Tx, serviceID int64,
	state serviceStateUpdate, changedAt, sourceChangedAt time.Time,
) (bool, error) {
	// A pin is a highlight for a problem. The poll that finds the service
	// operational again takes it down, in the same transaction as the state.
	// Only the move into ok clears it: a service somebody pinned while it was
	// already fine keeps its pin until they take it down by hand.
	clearPin := func() error {
		if _, err := tx.Exec(ctx, `
			update services set pinned_at = null, updated_at = now()
			where id = $1 and pinned_at is not null`, serviceID); err != nil {
			return fmt.Errorf("apply: clear the pin: %w", err)
		}
		return nil
	}

	reported := nullify(string(state.reported))
	sourceUpdatedAt := state.sourceUpdatedAt

	var prev, prevSource string
	err := tx.QueryRow(ctx,
		`select status, coalesce(status_source, '') from service_state where service_id = $1`, serviceID,
	).Scan(&prev, &prevSource)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := tx.Exec(ctx, `
			insert into service_state (service_id, status, changed_at, status_source, reported_status, derived_status, source_updated_at)
			values ($1, $2, $3, $4, $5, $6, $7)`,
			serviceID, string(state.status), changedAt, string(state.source), reported, string(state.derived), sourceUpdatedAt); err != nil {
			return false, fmt.Errorf("apply: insert service_state: %w", err)
		}
		if state.status == adapters.HealthOK {
			if err := clearPin(); err != nil {
				return false, err
			}
		}
		return true, s.insertEvent(ctx, tx, serviceID, nil, "", state.status, changedAt, sourceChangedAt)

	case err != nil:
		return false, fmt.Errorf("apply: read service_state: %w", err)

	case prev == string(state.status):
		if _, err := tx.Exec(ctx, `
			update service_state
			set status_source = $2, reported_status = $3, derived_status = $4,
			    source_updated_at = $5, updated_at = now()
			where service_id = $1
			  and (status_source, reported_status, derived_status, source_updated_at)
			      is distinct from ($2, $3, $4, $5)`,
			serviceID, string(state.source), reported, string(state.derived), sourceUpdatedAt); err != nil {
			return false, fmt.Errorf("apply: update service state metadata: %w", err)
		}
		return false, nil

	default:
		if _, err := tx.Exec(ctx, `
			update service_state
			set status = $2, changed_at = $3, status_source = $4,
			    reported_status = $5, derived_status = $6, source_updated_at = $7,
			    updated_at = now()
			where service_id = $1`,
			serviceID, string(state.status), changedAt, string(state.source), reported, string(state.derived), sourceUpdatedAt); err != nil {
			return false, fmt.Errorf("apply: update service_state: %w", err)
		}
		if state.status == adapters.HealthOK {
			if err := clearPin(); err != nil {
				return false, err
			}
		}
		// A legacy row had no source recorded. The first poll that moves it to
		// a derived verdict can only lower it (the old worst-of-components was
		// at least as severe), which is a correction rather than an event
		// subscribers should be woken for.
		legacyCorrection := prevSource == "" && state.legacyCorrection &&
			adapters.Health(prev).Severity() > state.status.Severity()
		if !legacyCorrection {
			if err := s.enqueueAlerts(ctx, tx, serviceID, prev, string(state.status), changedAt); err != nil {
				return false, err
			}
		}
		return true, s.insertEvent(ctx, tx, serviceID, nil, prev, state.status, changedAt, sourceChangedAt)
	}
}

// enqueueAlerts writes one delivery per live channel when the vendor's status
// changes. The row is not due until alertSettleWindow has passed; a second change
// before then updates it in place, so a burst becomes one message. Picked-target
// ways (email, chat, Slack, Discord, Teams) get one only for the whole vendor; a webhook
// gets one for any change. It shares the transaction, so a crash cannot lose an
// alert and a retry cannot write it twice.
//
// A subscription that watches one component of the vendor is left out of the
// messages about the vendor: what it asked about is that component, so the change
// it waits for is the component's own, which enqueueComponentAlerts writes.
//
// The first state a service is ever seen in is not a change: nobody is told that
// a vendor they subscribed to was, as far as we knew, already up. Only a move
// from one status to another is worth a message.
func (s *Store) enqueueAlerts(ctx context.Context, tx pgx.Tx, serviceID int64, from, to string, changedAt time.Time) error {
	if _, err := tx.Exec(ctx, `
		insert into alert_deliveries
			(channel_id, service_id, component_id, from_status, to_status, changed_at, deliver_after)
		select c.id, a.service_id, null, $2, $3, $4, $5
		from alert_subscriptions a
		join alert_channels c on c.subscription_id = a.id
		where a.service_id = $1
		  and c.unsubscribed_at is null and c.paused_at is null
		  and 'status' = any(a.event_kinds)
		  and (
			c.kind = 'webhook'
			or exists (
				select 1 from alert_targets t
				where t.subscription_id = a.id and t.service_id = $1 and t.component_id is null)
		  )
		on conflict (channel_id, service_id, coalesce(component_id, 0)) where sent_at is null and kind = 'status'
		do update set
			to_status     = excluded.to_status,
			changed_at    = excluded.changed_at,
			deliver_after = excluded.deliver_after,
			attempts      = 0,
			error         = null,
			incident_id = null,
			incident_source_id = null,
			incident_title = null,
			incident_status = null,
			incident_impact = null,
			incident_url = null,
			incident_started_at = null,
			incident_resolved_at = null`,
		serviceID, from, to, changedAt, changedAt.Add(alertSettleWindow)); err != nil {
		return fmt.Errorf("apply: enqueue alerts: %w", err)
	}

	// A burst that ends where it started has no change left to announce, and a
	// monitor's first-check notice that recovered before settling is dropped too.
	if _, err := tx.Exec(ctx, `
		delete from alert_deliveries
		where service_id = $1 and component_id is null and kind = 'status'
		  and sent_at is null
		  and (from_status = to_status
		       or (from_status = $2 and to_status = 'ok'))`, serviceID, FromFirstCheck); err != nil {
		return fmt.Errorf("apply: drop settled alerts: %w", err)
	}
	return nil
}

// enqueueComponentAlerts does the same for one component: picked-target ways get
// a delivery when it is one they watch, and a webhook gets one for any component.
// Its settle window works the same way. A component's first state is the baseline,
// not a change.
func (s *Store) enqueueComponentAlerts(ctx context.Context, tx pgx.Tx, serviceID, componentID int64, from, to string, changedAt time.Time) error {
	if _, err := tx.Exec(ctx, `
		insert into alert_deliveries
			(channel_id, service_id, component_id, from_status, to_status, changed_at, deliver_after)
		select c.id, a.service_id, $2, $3, $4, $5, $6
		from alert_subscriptions a
		join alert_channels c on c.subscription_id = a.id
		where a.service_id = $1
		  and c.unsubscribed_at is null and c.paused_at is null
		  and 'status' = any(a.event_kinds)
		  and (
			c.kind = 'webhook'
			or exists (
				select 1 from alert_targets t
				where t.subscription_id = a.id and t.component_id = $2)
		  )
		on conflict (channel_id, service_id, coalesce(component_id, 0)) where sent_at is null and kind = 'status'
		do update set
			to_status     = excluded.to_status,
			changed_at    = excluded.changed_at,
			deliver_after = excluded.deliver_after,
			attempts      = 0,
			error         = null,
			incident_id = null,
			incident_source_id = null,
			incident_title = null,
			incident_status = null,
			incident_impact = null,
			incident_url = null,
			incident_started_at = null,
			incident_resolved_at = null`,
		serviceID, componentID, from, to, changedAt, changedAt.Add(alertSettleWindow)); err != nil {
		return fmt.Errorf("apply: enqueue component alerts: %w", err)
	}

	// A component that ends where it started has no change left to announce, and
	// a first-check notice that recovered before settling is dropped too.
	if _, err := tx.Exec(ctx, `
		delete from alert_deliveries
		where service_id = $1 and component_id = $2 and kind = 'status'
		  and sent_at is null
		  and (from_status = to_status
		       or (from_status = $3 and to_status = 'ok'))`, serviceID, componentID, FromFirstCheck); err != nil {
		return fmt.Errorf("apply: drop settled component alerts: %w", err)
	}
	return nil
}

// enqueueIncidentAlerts writes one delivery per live channel of every alert on
// the vendor that chose this incident event. Incidents are vendor-level in the
// MVP, so component-only subscriptions with incident events still receive them.
// The snapshot is copied here so the message describes the incident as it was
// when the poll saw it. Updates coalesce on the same pending row with a longer
// settle window, and a resolved event supersedes any pending update.
func (s *Store) enqueueIncidentAlerts(
	ctx context.Context, tx pgx.Tx, serviceID, incidentID int64,
	eventKind string, inc adapters.Incident, resolvedSnapshot *time.Time, changedAt time.Time,
) error {
	window := alertSettleWindow
	if eventKind == EventIncidentUpdated {
		window = incidentUpdateSettleWindow
	}

	if eventKind == EventIncidentResolved {
		if _, err := tx.Exec(ctx, `
			delete from alert_deliveries d
			using alert_channels c, alert_subscriptions a
			where d.channel_id = c.id and c.subscription_id = a.id
			  and d.service_id = $1 and d.incident_id = $2
			  and d.kind = 'incident_updated' and d.sent_at is null
			  and a.service_id = $1
			  and $3 = any(a.event_kinds)
			  and c.unsubscribed_at is null and c.paused_at is null`,
			serviceID, incidentID, EventIncidentResolved); err != nil {
			return fmt.Errorf("apply: drop superseded incident updates: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `
		insert into alert_deliveries
			(channel_id, service_id, component_id, kind, incident_id, incident_source_id,
			 incident_title, incident_status, incident_impact, incident_url,
			 incident_started_at, incident_resolved_at,
			 from_status, to_status, changed_at, deliver_after)
		select c.id, a.service_id, null, $2, $3, $4, $5, $6, $7, $8, $9, $10, '', '', $11, $12
		from alert_subscriptions a
		join alert_channels c on c.subscription_id = a.id
		where a.service_id = $1
		  and c.unsubscribed_at is null and c.paused_at is null
		  and $2 = any(a.event_kinds)
		on conflict (channel_id, incident_id, kind) where sent_at is null and incident_id is not null
		do update set
			incident_source_id = excluded.incident_source_id,
			incident_title = excluded.incident_title,
			incident_status = excluded.incident_status,
			incident_impact = excluded.incident_impact,
			incident_url = excluded.incident_url,
			incident_started_at = excluded.incident_started_at,
			incident_resolved_at = excluded.incident_resolved_at,
			changed_at = excluded.changed_at,
			deliver_after = excluded.deliver_after,
			attempts = 0,
			error = null`,
		serviceID, eventKind, incidentID, inc.SourceID, inc.Name, inc.Status,
		nullify(inc.Impact), nullify(inc.URL), nullTime(inc.StartedAt), resolvedSnapshot,
		changedAt, changedAt.Add(window)); err != nil {
		return fmt.Errorf("apply: enqueue incident alerts: %w", err)
	}
	return nil
}

// attachIncidentContext copies the newest open incident onto every pending
// status delivery of the vendor. A status alert with no open incident keeps no
// context, which is why enqueue resets the context columns before this runs.
func (s *Store) attachIncidentContext(ctx context.Context, tx pgx.Tx, serviceID int64) error {
	var incidentID int64
	var sourceID, title, status, impact, url string
	var startedAt, resolvedAt *time.Time
	err := tx.QueryRow(ctx, `
		select id, source_id, name, status, coalesce(impact, ''), coalesce(url, ''),
		       started_at, resolved_at
		from incidents
		where service_id = $1
		  and resolved_at is null
		  and not (lower(replace(replace(status, ' ', '_'), '-', '_')) = any($2::text[]))
		order by started_at desc nulls last, id desc
		limit 1`, serviceID, resolvedIncidentStatuses,
	).Scan(&incidentID, &sourceID, &title, &status, &impact, &url, &startedAt, &resolvedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("apply: read open incident for status context: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		update alert_deliveries
		set incident_id = $2,
		    incident_source_id = $3,
		    incident_title = $4,
		    incident_status = $5,
		    incident_impact = $6,
		    incident_url = $7,
		    incident_started_at = $8,
		    incident_resolved_at = $9
		where service_id = $1 and kind = 'status' and sent_at is null`,
		serviceID, incidentID, sourceID, title, status, nullify(impact), nullify(url),
		startedAt, resolvedAt); err != nil {
		return fmt.Errorf("apply: attach incident context: %w", err)
	}
	return nil
}

func (s *Store) insertEvent(
	ctx context.Context, tx pgx.Tx, serviceID int64, compID *int64,
	prev string, status adapters.Health, changedAt, sourceChangedAt time.Time,
) error {
	// The first state a target is ever seen in has nothing before it, and that is
	// written as a null rather than as an empty status.
	var previous any
	if prev != "" {
		previous = prev
	}

	_, err := tx.Exec(ctx, `
		insert into status_events (service_id, component_id, previous_status, status, changed_at, source_changed_at)
		values ($1, $2, $3, $4, $5, $6)`,
		serviceID, compID, previous, string(status), changedAt, nullTime(sourceChangedAt))
	if err != nil {
		return fmt.Errorf("apply: insert status_event: %w", err)
	}
	return nil
}

// PollFailure is one failed fetch as the vendor's schedule sees it. NextPollAt
// and Refusals are only set when the page refused to answer, so a plain failure
// clears any wait that an earlier refusal left behind: the page did answer.
type PollFailure struct {
	HTTPStatus int
	Error      string
	DurationMS int
	NextPollAt *time.Time
	Refusals   int
}

// RecordFailure writes one failed fetch down. The answer says whether this is
// the first failure after a successful poll, which is the moment staff need to
// hear about: a page that keeps failing is one event, not one per attempt.
func (s *Store) RecordFailure(ctx context.Context, serviceID int64, f PollFailure) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// No earlier fetch counts as a working page, so the first failure of a new
	// row is worth a notice.
	var wasOK bool
	err = tx.QueryRow(ctx, `
		select coalesce((
			select r.ok from poll_runs r
			where r.service_id = $1
			order by r.created_at desc, r.id desc
			limit 1), true)`, serviceID).Scan(&wasOK)
	if err != nil {
		return false, fmt.Errorf("apply: read the previous poll: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		insert into poll_runs (service_id, ok, http_status, error, duration_ms)
		values ($1, false, $2, $3, $4)`,
		serviceID, nullInt(f.HTTPStatus), f.Error, f.DurationMS,
	); err != nil {
		return false, fmt.Errorf("apply: record failure: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		update services set last_polled_at = now(), next_poll_at = $2, poll_refusals = $3
		where id = $1`, serviceID, f.NextPollAt, f.Refusals,
	); err != nil {
		return false, fmt.Errorf("apply: update last_polled_at: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("apply: record failure commit: %w", err)
	}
	return wasOK, nil
}
