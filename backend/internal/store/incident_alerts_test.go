package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func subscriptionEvents(t *testing.T, st *Store, token string) []string {
	t.Helper()
	var events []string
	if err := st.pool.QueryRow(context.Background(), `
		select a.event_kinds
		from alert_channels c
		join alert_subscriptions a on a.id = c.subscription_id
		where c.token = $1`, token).Scan(&events); err != nil {
		t.Fatalf("read event kinds for %s: %v", token, err)
	}
	return events
}

func sameEvents(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestAlertEventKindsDefaultsAndPreservation(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id := alertService(t, st, uniqueName("alert events"))
	token := uniqueName("token-events")
	if err := st.SubscribeAlert(ctx, id, nil, EmailOnly("events@example.com", token, WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}
	if got := subscriptionEvents(t, st, token); !sameEvents(got, DefaultAlertEvents) {
		t.Errorf("new alert events = %v, want the new default %v", got, DefaultAlertEvents)
	}

	// A save that says nothing about events keeps what the alert already has.
	onlyResolved := []string{EventIncidentResolved}
	if err := st.SubscribeAlert(ctx, id, nil, AlertChange{
		Email:      ptrString("events@example.com"),
		EmailToken: uniqueName("token-ignored"),
		Targets:    WholeVendor,
		EventKinds: onlyResolved,
	}); err != nil {
		t.Fatalf("SubscribeAlert explicit events: %v", err)
	}
	if got := subscriptionEvents(t, st, token); !sameEvents(got, onlyResolved) {
		t.Errorf("explicit events = %v, want %v", got, onlyResolved)
	}
	if err := st.SubscribeAlert(ctx, id, nil, EmailOnly("events@example.com", uniqueName("token-ignored"), WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert preserve events: %v", err)
	}
	if got := subscriptionEvents(t, st, token); !sameEvents(got, onlyResolved) {
		t.Errorf("omitted events = %v, want preserved %v", got, onlyResolved)
	}

	// Duplicates and order normalise, but an empty or unknown selection is refused.
	if err := st.SubscribeAlert(ctx, id, nil, AlertChange{
		Email:      ptrString("events@example.com"),
		EmailToken: uniqueName("token-ignored"),
		Targets:    WholeVendor,
		EventKinds: []string{EventIncidentUpdated, EventStatus, EventIncidentUpdated},
	}); err != nil {
		t.Fatalf("SubscribeAlert normalise: %v", err)
	}
	if got := subscriptionEvents(t, st, token); !sameEvents(got, []string{EventStatus, EventIncidentUpdated}) {
		t.Errorf("normalised events = %v, want [status incident_updated]", got)
	}
	if err := st.SubscribeAlert(ctx, id, nil, AlertChange{
		Email:      ptrString("events@example.com"),
		EmailToken: uniqueName("token-ignored"),
		Targets:    WholeVendor,
		EventKinds: []string{},
	}); !errors.Is(err, ErrNoAlertEvents) {
		t.Errorf("empty events error = %v, want ErrNoAlertEvents", err)
	}
	if err := st.SubscribeAlert(ctx, id, nil, AlertChange{
		Email:      ptrString("events@example.com"),
		EmailToken: uniqueName("token-ignored"),
		Targets:    WholeVendor,
		EventKinds: []string{"made_up"},
	}); !errors.Is(err, ErrInvalidAlertEvent) {
		t.Errorf("unknown event error = %v, want ErrInvalidAlertEvent", err)
	}
}

func ptrString(value string) *string { return &value }

type pendingIncidentDelivery struct {
	Kind             string
	ComponentID      int64
	IncidentID       int64
	IncidentSource   string
	IncidentTitle    string
	IncidentStatus   string
	IncidentImpact   string
	IncidentURL      string
	IncidentStarted  *time.Time
	IncidentResolved *time.Time
	DeliverAfter     time.Duration
}

func pendingIncidentDeliveries(t *testing.T, st *Store, serviceID int64, token string) []pendingIncidentDelivery {
	t.Helper()
	rows, err := st.pool.Query(context.Background(), `
		select d.kind, coalesce(d.component_id, 0), coalesce(d.incident_id, 0),
		       coalesce(d.incident_source_id, ''), coalesce(d.incident_title, ''),
		       coalesce(d.incident_status, ''), coalesce(d.incident_impact, ''),
		       coalesce(d.incident_url, ''), d.incident_started_at, d.incident_resolved_at,
		       d.deliver_after - d.changed_at
		from alert_deliveries d
		join alert_channels c on c.id = d.channel_id
		where d.service_id = $1 and c.token = $2 and d.sent_at is null
		order by d.id`, serviceID, token)
	if err != nil {
		t.Fatalf("read pending deliveries: %v", err)
	}
	defer rows.Close()
	var out []pendingIncidentDelivery
	for rows.Next() {
		var d pendingIncidentDelivery
		if err := rows.Scan(&d.Kind, &d.ComponentID, &d.IncidentID, &d.IncidentSource,
			&d.IncidentTitle, &d.IncidentStatus, &d.IncidentImpact, &d.IncidentURL,
			&d.IncidentStarted, &d.IncidentResolved, &d.DeliverAfter); err != nil {
			t.Fatalf("scan pending delivery: %v", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("pending deliveries: %v", err)
	}
	return out
}

func byKind(deliveries []pendingIncidentDelivery) map[string][]pendingIncidentDelivery {
	out := map[string][]pendingIncidentDelivery{}
	for _, d := range deliveries {
		out[d.Kind] = append(out[d.Kind], d)
	}
	return out
}

func TestApplyReportDetectsIncidentEventsAndSnapshots(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id := alertService(t, st, uniqueName("alert incidents"))
	token := uniqueName("token-incidents")
	allEvents := []string{EventStatus, EventIncidentOpened, EventIncidentResolved, EventIncidentUpdated}
	if err := st.SubscribeAlert(ctx, id, nil, AlertChange{
		Email:      ptrString("incidents@example.com"),
		EmailToken: token,
		Targets:    WholeVendor,
		EventKinds: allEvents,
	}); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}

	started := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	report := func(status adapters.Health, incidents ...adapters.Incident) adapters.Report {
		rep := testReport("")
		rep.Global = status
		rep.FetchedAt = time.Now().UTC().Add(-time.Hour)
		rep.Incidents = incidents
		return rep
	}

	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthOK)); err != nil {
		t.Fatalf("baseline poll: %v", err)
	}
	if deliveries := pendingIncidentDeliveries(t, st, id, token); len(deliveries) != 0 {
		t.Fatalf("baseline deliveries = %+v, want none", deliveries)
	}

	opened := adapters.Incident{
		SourceID:  "inc-1",
		Name:      "Elevated API errors",
		Status:    "investigating",
		Impact:    "major",
		StartedAt: started,
		URL:       "https://status.example.com/incidents/inc-1",
	}
	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthMajor, opened)); err != nil {
		t.Fatalf("opened poll: %v", err)
	}
	deliveries := byKind(pendingIncidentDeliveries(t, st, id, token))
	if len(deliveries[EventStatus]) != 1 || len(deliveries[EventIncidentOpened]) != 1 {
		t.Fatalf("after open = %+v, want one status and one incident opened", deliveries)
	}
	if len(deliveries[EventIncidentUpdated]) != 0 || len(deliveries[EventIncidentResolved]) != 0 {
		t.Errorf("unexpected deliveries after open: %+v", deliveries)
	}
	statusRow := deliveries[EventStatus][0]
	if statusRow.IncidentTitle != opened.Name || statusRow.IncidentStatus != opened.Status ||
		statusRow.IncidentImpact != opened.Impact || statusRow.IncidentURL != opened.URL {
		t.Errorf("status context = %+v, want the open incident snapshot", statusRow)
	}
	if statusRow.IncidentID == 0 {
		t.Error("status context has no incident id")
	}
	openedRow := deliveries[EventIncidentOpened][0]
	if openedRow.IncidentTitle != opened.Name || openedRow.IncidentStatus != opened.Status ||
		openedRow.IncidentImpact != opened.Impact || openedRow.IncidentURL != opened.URL ||
		openedRow.IncidentSource != "inc-1" || openedRow.IncidentStarted == nil {
		t.Errorf("opened snapshot = %+v, want the incident fields", openedRow)
	}
	if openedRow.DeliverAfter < 4*time.Minute || openedRow.DeliverAfter > 6*time.Minute {
		t.Errorf("opened wait = %v, want about five minutes", openedRow.DeliverAfter)
	}

	// A status or impact change on the open incident is an update, coalesced on
	// the same pending row with the longer window.
	identified := opened
	identified.Status = "identified"
	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthMajor, identified)); err != nil {
		t.Fatalf("identified poll: %v", err)
	}
	deliveries = byKind(pendingIncidentDeliveries(t, st, id, token))
	if len(deliveries[EventIncidentUpdated]) != 1 {
		t.Fatalf("updates after identified = %d, want 1", len(deliveries[EventIncidentUpdated]))
	}
	updateRow := deliveries[EventIncidentUpdated][0]
	if updateRow.IncidentStatus != "identified" || updateRow.DeliverAfter < 14*time.Minute || updateRow.DeliverAfter > 16*time.Minute {
		t.Errorf("first update = %+v, want identified with the longer window", updateRow)
	}

	minor := identified
	minor.Impact = "minor"
	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthMajor, minor)); err != nil {
		t.Fatalf("minor impact poll: %v", err)
	}
	deliveries = byKind(pendingIncidentDeliveries(t, st, id, token))
	if len(deliveries[EventIncidentUpdated]) != 1 {
		t.Fatalf("updates after impact change = %d, want the same row coalesced", len(deliveries[EventIncidentUpdated]))
	}
	if deliveries[EventIncidentUpdated][0].IncidentImpact != "minor" {
		t.Errorf("coalesced update impact = %q, want minor", deliveries[EventIncidentUpdated][0].IncidentImpact)
	}
	// The status and opened rows are untouched by the incident update.
	if len(deliveries[EventStatus]) != 1 || len(deliveries[EventIncidentOpened]) != 1 {
		t.Errorf("incident update disturbed other deliveries: %+v", deliveries)
	}

	resolvedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	resolved := minor
	resolved.Status = "resolved"
	resolved.ResolvedAt = &resolvedAt
	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthMajor, resolved)); err != nil {
		t.Fatalf("resolved poll: %v", err)
	}
	deliveries = byKind(pendingIncidentDeliveries(t, st, id, token))
	if len(deliveries[EventIncidentUpdated]) != 0 {
		t.Errorf("pending updates after resolve = %d, want resolved to supersede them", len(deliveries[EventIncidentUpdated]))
	}
	if len(deliveries[EventIncidentResolved]) != 1 {
		t.Fatalf("resolved deliveries = %d, want 1", len(deliveries[EventIncidentResolved]))
	}
	resolvedRow := deliveries[EventIncidentResolved][0]
	if resolvedRow.IncidentStatus != "resolved" || resolvedRow.IncidentResolved == nil {
		t.Errorf("resolved snapshot = %+v, want resolved with a time", resolvedRow)
	}

	// Once everything is sent, a later status change with the incident resolved
	// has no open incident to show as context.
	if _, err := st.pool.Exec(ctx, `update alert_deliveries set sent_at = now()
		where service_id = $1 and channel_id in (
			select c.id from alert_channels c where c.token = $2)`, id, token); err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthOK, resolved)); err != nil {
		t.Fatalf("recovery poll: %v", err)
	}
	recovery := byKind(pendingIncidentDeliveries(t, st, id, token))
	if len(recovery[EventStatus]) != 1 {
		t.Fatalf("recovery status rows = %d, want 1", len(recovery[EventStatus]))
	}
	if recovery[EventStatus][0].IncidentTitle != "" || recovery[EventStatus][0].IncidentID != 0 {
		t.Errorf("recovery status context = %+v, want none after resolve", recovery[EventStatus][0])
	}
	if len(recovery[EventIncidentOpened])+len(recovery[EventIncidentResolved])+len(recovery[EventIncidentUpdated]) != 0 {
		t.Errorf("resolved incident produced more events: %+v", recovery)
	}
}

func TestStatusOnlySubscriptionSkipsIncidentEventsButKeepsContext(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id := alertService(t, st, uniqueName("alert status only"))
	token := uniqueName("token-status-only")
	if err := st.SubscribeAlert(ctx, id, nil, AlertChange{
		Email:      ptrString("status@example.com"),
		EmailToken: token,
		Targets:    WholeVendor,
		EventKinds: []string{EventStatus},
	}); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}
	rep := func(status adapters.Health, incidents ...adapters.Incident) adapters.Report {
		r := testReport("")
		r.Global = status
		r.FetchedAt = time.Now().UTC().Add(-time.Hour)
		r.Incidents = incidents
		return r
	}
	if _, err := st.ApplyReport(ctx, id, rep(adapters.HealthOK)); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	incident := adapters.Incident{
		SourceID: "inc-2", Name: "API latency", Status: "investigating", Impact: "minor",
		StartedAt: time.Now().UTC().Add(-time.Minute),
	}
	if _, err := st.ApplyReport(ctx, id, rep(adapters.HealthDegraded, incident)); err != nil {
		t.Fatalf("changed: %v", err)
	}
	deliveries := byKind(pendingIncidentDeliveries(t, st, id, token))
	if len(deliveries[EventIncidentOpened]) != 0 {
		t.Errorf("status-only alert got incident opened: %+v", deliveries)
	}
	if len(deliveries[EventStatus]) != 1 || deliveries[EventStatus][0].IncidentTitle != "API latency" {
		t.Errorf("status alert context = %+v, want the open incident", deliveries)
	}
}

func TestIncidentOnlySubscriptionSkipsStatusChanges(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id := alertService(t, st, uniqueName("alert incident only"))
	token := uniqueName("token-incident-only")
	if err := st.SubscribeAlert(ctx, id, nil, AlertChange{
		Email:      ptrString("incident-only@example.com"),
		EmailToken: token,
		Targets:    WholeVendor,
		EventKinds: []string{EventIncidentOpened},
	}); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}
	rep := func(status adapters.Health, incidents ...adapters.Incident) adapters.Report {
		r := testReport("")
		r.Global = status
		r.FetchedAt = time.Now().UTC().Add(-time.Hour)
		r.Incidents = incidents
		return r
	}
	if _, err := st.ApplyReport(ctx, id, rep(adapters.HealthOK)); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, rep(adapters.HealthMajor)); err != nil {
		t.Fatalf("status change: %v", err)
	}
	if got := pendingIncidentDeliveries(t, st, id, token); len(got) != 0 {
		t.Errorf("incident-only alert got status deliveries: %+v", got)
	}
	incident := adapters.Incident{
		SourceID: "inc-3", Name: "Mail delay", Status: "investigating", Impact: "minor",
		StartedAt: time.Now().UTC().Add(-time.Minute),
	}
	if _, err := st.ApplyReport(ctx, id, rep(adapters.HealthMajor, incident)); err != nil {
		t.Fatalf("incident: %v", err)
	}
	deliveries := byKind(pendingIncidentDeliveries(t, st, id, token))
	if len(deliveries[EventIncidentOpened]) != 1 || len(deliveries[EventStatus]) != 0 {
		t.Errorf("incident-only deliveries = %+v, want only incident opened", deliveries)
	}
}
