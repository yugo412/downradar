package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/store"
)

func incidentAlertVendor(
	t *testing.T, st *store.Store, userID *int64, change store.AlertChange, events []string,
) (int64, string, string) {
	t.Helper()
	ctx := context.Background()
	slug := fmt.Sprintf("Zz Incident Vendor %d", time.Now().UnixNano())
	created, err := st.CreateService(ctx, store.NewService{
		Name:                  slug,
		URL:                   "https://status.example.com",
		Profile:               "statuspage-v2",
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	slug = created
	t.Cleanup(func() {
		_ = st.UnsubscribeAlert(context.Background(), "token-"+slug)
		if _, err := st.DeleteService(context.Background(), slug); err != nil {
			t.Errorf("DeleteService: %v", err)
		}
	})
	id, name, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	change.Targets = store.WholeVendor
	change.EventKinds = events
	if change.Email != nil {
		change.EmailToken = "token-" + slug
	}
	if change.Webhook != nil {
		change.WebhookToken = "token-" + slug
	}
	if err := st.SubscribeAlert(ctx, id, userID, change); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, incidentReport(adapters.HealthOK, nil)); err != nil {
		t.Fatalf("baseline poll: %v", err)
	}
	return id, slug, name
}

func incidentReport(status adapters.Health, incident *adapters.Incident) adapters.Report {
	rep := adapters.Report{
		Global:    status,
		FetchedAt: time.Now().UTC().Add(-time.Hour),
		Components: []adapters.ComponentStatus{
			{SourceID: "c1", Name: "API", Position: 1, Status: adapters.HealthOK},
		},
	}
	if incident != nil {
		rep.Incidents = []adapters.Incident{*incident}
	}
	return rep
}

func incidentFixture(status, impact string) adapters.Incident {
	return adapters.Incident{
		SourceID:  "inc-1",
		Name:      "Elevated API errors",
		Status:    status,
		Impact:    impact,
		StartedAt: time.Now().UTC().Add(-time.Hour).Truncate(time.Second),
		URL:       "https://status.example.com/incidents/inc-1",
	}
}

func allAlertEvents() []string {
	return []string{
		store.EventStatus, store.EventIncidentOpened,
		store.EventIncidentResolved, store.EventIncidentUpdated,
	}
}

func TestIncidentEmailAndNotificationCopyAcrossEvents(t *testing.T) {
	st := testStore(t)
	user := noticeSubscriber(t, st)
	email := "incident-copy@example.com"
	opened := incidentFixture("investigating", "major")
	id, slug, name := incidentAlertVendor(t, st, &user.ID, store.AlertChange{
		Email: &email,
	}, allAlertEvents())
	t.Cleanup(func() { removeNotification(t, fmt.Sprintf("%s opened an incident", name)) })
	sender := &fakeSender{}
	n := New(st, sender, "https://downradar.info", time.Second, quietLogger())

	if _, err := st.ApplyReport(context.Background(), id, incidentReport(adapters.HealthOK, &opened)); err != nil {
		t.Fatalf("opened poll: %v", err)
	}
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain opened: %v", err)
	}
	sent := sender.sent()
	if len(sent) != 1 {
		t.Fatalf("opened emails = %d, want 1", len(sent))
	}
	if sent[0].subject != name+" opened an incident: Elevated API errors" {
		t.Errorf("opened subject = %q", sent[0].subject)
	}
	for _, want := range []string{
		"An incident was reported on " + name,
		"Elevated API errors",
		"Investigating",
		"Major",
		"https://status.example.com/incidents/inc-1",
		"/alerts/unsubscribe?token=",
	} {
		if !strings.Contains(sent[0].body, want) {
			t.Errorf("opened email missing %q:\n%s", want, sent[0].body)
		}
	}
	feed, err := st.Notifications(context.Background(), user.ID, 10)
	if err != nil {
		t.Fatalf("Notifications: %v", err)
	}
	var openedNotice *store.NotificationView
	for i := range feed {
		if feed[i].EventKind == store.EventIncidentOpened && feed[i].ServiceSlug == slug {
			openedNotice = &feed[i]
		}
	}
	if openedNotice == nil {
		t.Fatalf("no opened notice in feed %+v", feed)
	}
	if openedNotice.Title != name+" opened an incident" {
		t.Errorf("opened notice title = %q", openedNotice.Title)
	}
	if openedNotice.Body != "Investigating: Elevated API errors. Impact: Major." {
		t.Errorf("opened notice body = %q", openedNotice.Body)
	}
	if openedNotice.IncidentTitle != "Elevated API errors" || openedNotice.IncidentStatus != "investigating" ||
		openedNotice.IncidentImpact != "major" || openedNotice.IncidentURL != opened.URL {
		t.Errorf("opened notice incident fields = %+v", openedNotice)
	}
	t.Cleanup(func() { removeNotification(t, name+" incident update") })

	updated := opened
	updated.Status = "identified"
	if _, err := st.ApplyReport(context.Background(), id, incidentReport(adapters.HealthOK, &updated)); err != nil {
		t.Fatalf("update poll: %v", err)
	}
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain update: %v", err)
	}
	sent = sender.sent()
	if len(sent) != 2 {
		t.Fatalf("emails after update = %d, want 2", len(sent))
	}
	if sent[1].subject != name+" incident update: Elevated API errors is now Identified" {
		t.Errorf("update subject = %q", sent[1].subject)
	}
	if !strings.Contains(sent[1].body, "is now Identified") {
		t.Errorf("update email body:\n%s", sent[1].body)
	}
	feed, _ = st.Notifications(context.Background(), user.ID, 10)
	var updateNotice *store.NotificationView
	for i := range feed {
		if feed[i].EventKind == store.EventIncidentUpdated && feed[i].ServiceSlug == slug {
			updateNotice = &feed[i]
		}
	}
	if updateNotice == nil || updateNotice.Title != name+" incident update" ||
		updateNotice.Body != "Elevated API errors is now Identified. Impact: Major." {
		t.Errorf("update notice = %+v", updateNotice)
	}
	t.Cleanup(func() { removeNotification(t, name+" resolved an incident") })

	resolvedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	resolved := updated
	resolved.Status = "resolved"
	resolved.ResolvedAt = &resolvedAt
	if _, err := st.ApplyReport(context.Background(), id, incidentReport(adapters.HealthOK, &resolved)); err != nil {
		t.Fatalf("resolved poll: %v", err)
	}
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain resolved: %v", err)
	}
	sent = sender.sent()
	if len(sent) != 3 {
		t.Fatalf("emails after resolve = %d, want 3", len(sent))
	}
	if sent[2].subject != name+" resolved an incident: Elevated API errors" {
		t.Errorf("resolved subject = %q", sent[2].subject)
	}
	for _, want := range []string{"An incident was resolved on " + name, "Resolved", "Major"} {
		if !strings.Contains(sent[2].body, want) {
			t.Errorf("resolved email missing %q:\n%s", want, sent[2].body)
		}
	}
	feed, _ = st.Notifications(context.Background(), user.ID, 10)
	var resolvedNotice *store.NotificationView
	for i := range feed {
		if feed[i].EventKind == store.EventIncidentResolved && feed[i].ServiceSlug == slug {
			resolvedNotice = &feed[i]
		}
	}
	if resolvedNotice == nil || resolvedNotice.Title != name+" resolved an incident" ||
		resolvedNotice.Body != "Resolved: Elevated API errors. Impact was Major." {
		t.Errorf("resolved notice = %+v", resolvedNotice)
	}
}

func TestStatusEmailAndNoticeCarryOpenIncidentContext(t *testing.T) {
	st := testStore(t)
	user := noticeSubscriber(t, st)
	email := "status-context@example.com"
	id, _, name := incidentAlertVendor(t, st, &user.ID, store.AlertChange{
		Email: &email,
	}, []string{store.EventStatus})
	opened := incidentFixture("investigating", "major")
	if _, err := st.ApplyReport(context.Background(), id, incidentReport(adapters.HealthMajor, &opened)); err != nil {
		t.Fatalf("changed poll: %v", err)
	}
	sender := &fakeSender{}
	n := New(st, sender, "https://downradar.info/", time.Second, quietLogger())
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
	sent := sender.sent()
	if len(sent) != 1 {
		t.Fatalf("status-only emails = %d, want 1", len(sent))
	}
	if sent[0].subject != name+" is now Major outage" {
		t.Errorf("status subject = %q", sent[0].subject)
	}
	for _, want := range []string{
		"Active incident",
		"Elevated API errors",
		"Investigating",
		"Impact: Major",
		"https://status.example.com/incidents/inc-1",
		"View incident",
	} {
		if !strings.Contains(sent[0].body, want) {
			t.Errorf("status email missing %q:\n%s", want, sent[0].body)
		}
	}
	if strings.Count(sent[0].body, "Impact: Major") != 1 {
		t.Errorf("status email repeats impact:\n%s", sent[0].body)
	}
	if strings.Contains(sent[0].body, "opened an incident") {
		t.Errorf("status-only subscription got incident email copy:\n%s", sent[0].body)
	}

	feed, err := st.Notifications(context.Background(), user.ID, 10)
	if err != nil {
		t.Fatalf("Notifications: %v", err)
	}
	if len(feed) != 1 {
		t.Fatalf("feed = %d notices, want one status notice", len(feed))
	}
	item := feed[0]
	if item.EventKind != store.EventStatus || item.IncidentTitle != "Elevated API errors" ||
		item.IncidentStatus != "investigating" || item.IncidentImpact != "major" ||
		item.IncidentURL != opened.URL {
		t.Errorf("status notice incident fields = %+v", item)
	}
	if item.Title != name+" is now Major outage" || !strings.Contains(item.Body, "Operational") {
		t.Errorf("status notice copy = %q / %q", item.Title, item.Body)
	}
}

func TestIncidentWebhookPayloadAndStatusBackwardCompatibility(t *testing.T) {
	st := testStore(t)
	server, calls := newReceiver(t, http.StatusNoContent)
	id, slug, _ := incidentAlertVendor(t, st, nil, store.AlertChange{
		Webhook: &store.AlertWebhook{URL: server.URL + "/hook", Method: http.MethodPost},
	}, allAlertEvents())
	opened := incidentFixture("investigating", "major")
	if _, err := st.ApplyReport(context.Background(), id, incidentReport(adapters.HealthMajor, &opened)); err != nil {
		t.Fatalf("changed poll: %v", err)
	}
	n := New(st, &fakeSender{}, "https://downradar.info", time.Second, quietLogger())
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if calls.count() != 2 {
		t.Fatalf("webhook calls = %d, want status and incident opened", calls.count())
	}

	var statusPayload, incidentPayload struct {
		Event   string `json:"event"`
		Service struct {
			Name   string `json:"name"`
			Slug   string `json:"slug"`
			URL    string `json:"url"`
			Status string `json:"status"`
		} `json:"service"`
		Changed struct {
			Component string `json:"component"`
			From      string `json:"from"`
			To        string `json:"to"`
			At        string `json:"at"`
			Text      string `json:"text"`
		} `json:"changed"`
		Components []map[string]any `json:"components"`
		Incident   *struct {
			ID         int64  `json:"id"`
			Title      string `json:"title"`
			Status     string `json:"status"`
			Impact     string `json:"impact"`
			StartedAt  string `json:"startedAt"`
			ResolvedAt string `json:"resolvedAt"`
			URL        string `json:"url"`
		} `json:"incident"`
	}
	for _, call := range calls.calls {
		target := &statusPayload
		var probe struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal([]byte(call.body), &probe); err != nil {
			t.Fatalf("decode webhook body: %v", err)
		}
		if probe.Event == store.EventIncidentOpened {
			target = &incidentPayload
		}
		if err := json.Unmarshal([]byte(call.body), target); err != nil {
			t.Fatalf("decode webhook payload: %v", err)
		}
	}

	if statusPayload.Event != store.EventStatus {
		t.Errorf("status event = %q", statusPayload.Event)
	}
	if statusPayload.Service.Slug != slug || statusPayload.Service.URL != "https://downradar.info/"+slug ||
		statusPayload.Service.Status != "major" {
		t.Errorf("status service = %+v", statusPayload.Service)
	}
	if statusPayload.Changed.From != "ok" || statusPayload.Changed.To != "major" ||
		!strings.Contains(statusPayload.Changed.Text, "Major outage") {
		t.Errorf("status changed = %+v", statusPayload.Changed)
	}
	if len(statusPayload.Components) != 1 {
		t.Errorf("status components = %+v", statusPayload.Components)
	}
	if statusPayload.Incident == nil || statusPayload.Incident.Title != "Elevated API errors" {
		t.Errorf("status incident context = %+v", statusPayload.Incident)
	}

	if incidentPayload.Event != store.EventIncidentOpened {
		t.Errorf("incident event = %q", incidentPayload.Event)
	}
	if incidentPayload.Service.Slug != slug || incidentPayload.Service.URL != "https://downradar.info/"+slug {
		t.Errorf("incident service = %+v", incidentPayload.Service)
	}
	if incidentPayload.Incident == nil {
		t.Fatal("incident payload has no incident object")
	}
	if incidentPayload.Incident.Title != "Elevated API errors" || incidentPayload.Incident.Status != "investigating" ||
		incidentPayload.Incident.Impact != "major" || incidentPayload.Incident.URL != opened.URL ||
		incidentPayload.Incident.StartedAt == "" || incidentPayload.Incident.ID == 0 {
		t.Errorf("incident object = %+v", incidentPayload.Incident)
	}
	if !strings.Contains(incidentPayload.Changed.Text, "opened an incident") {
		t.Errorf("incident changed.text = %q", incidentPayload.Changed.Text)
	}
	if len(incidentPayload.Components) != 1 {
		t.Errorf("incident components = %+v", incidentPayload.Components)
	}

	// A status-only webhook receives no incident call.
	statusOnlyServer, statusOnlyCalls := newReceiver(t, http.StatusNoContent)
	statusOnlyID, _, _ := incidentAlertVendor(t, st, nil, store.AlertChange{
		Webhook: &store.AlertWebhook{URL: statusOnlyServer.URL + "/hook", Method: http.MethodPost},
	}, []string{store.EventStatus})
	if _, err := st.ApplyReport(context.Background(), statusOnlyID, incidentReport(adapters.HealthOK, &opened)); err != nil {
		t.Fatalf("status-only incident poll: %v", err)
	}
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain status-only: %v", err)
	}
	if statusOnlyCalls.count() != 0 {
		t.Errorf("status-only webhook got %d incident calls, want 0", statusOnlyCalls.count())
	}
}

func TestIncidentPushAndChatCopy(t *testing.T) {
	n := New(nil, &fakeSender{}, "https://downradar.info", time.Second, quietLogger())
	alert := store.PendingAlert{
		ChannelID: 1, ServiceID: 2, SubscriptionID: 3,
		VendorName: "Acme Cloud", VendorSlug: "acme-cloud", VendorKind: store.ServiceKindStatusPage,
		EventKind: store.EventIncidentOpened,
		Token:     "tok",
		ChangedAt: time.Date(2026, 1, 31, 9, 30, 0, 0, time.UTC),
		Incident: &store.AlertIncident{
			ID: 7, SourceID: "inc-1", Title: "Elevated API errors",
			Status: "investigating", Impact: "major", URL: "https://status.example.com/inc/1",
		},
	}
	push := n.pushMessage(alert, false)
	if push.Title != "Acme Cloud opened an incident" ||
		push.Body != "Investigating: Elevated API errors. Impact: Major." {
		t.Errorf("push copy = %q / %q", push.Title, push.Body)
	}
	if push.Event != store.EventIncidentOpened || push.Tag != "acme-cloud:incident:inc-1" ||
		push.URL != "https://status.example.com/inc/1" || push.Incident == nil ||
		push.Incident.Title != "Elevated API errors" {
		t.Errorf("push payload = %+v / incident %+v", push, push.Incident)
	}

	telegram, err := n.telegramText(alert, false)
	if err != nil {
		t.Fatalf("telegramText: %v", err)
	}
	slack, err := n.slackMessage(alert, false)
	if err != nil {
		t.Fatalf("slackMessage: %v", err)
	}
	discord := n.discordMessage(alert, false)
	teams := n.teamsMessage(alert, false)
	lark := n.larkMessage(alert, false)
	ntfy := n.ntfyMessage(alert, false)

	check := func(label, text string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s copy missing %q:\n%s", label, want, text)
			}
		}
	}
	check("telegram", telegram, "Acme Cloud opened an incident: Elevated API errors", "Investigating", "Impact: Major", "https://status.example.com/inc/1")
	check("slack", slack.Text, "Acme Cloud opened an incident")
	if len(slack.Blocks) == 0 {
		t.Error("slack incident has no blocks")
	}
	slackJSON, _ := json.Marshal(slack)
	check("slack", string(slackJSON), "View incident", "https://status.example.com/inc/1", "Stop these alerts")
	discordJSON, _ := json.Marshal(discord)
	check("discord", string(discordJSON), "Acme Cloud opened an incident", "Investigating", "Elevated API errors", "View incident")
	teamsJSON, _ := json.Marshal(teams)
	check("teams", string(teamsJSON), "Acme Cloud opened an incident", "Investigating", "Elevated API errors", "View incident")
	larkJSON, _ := json.Marshal(lark)
	check("lark", string(larkJSON), "Acme Cloud opened an incident", "Investigating", "Elevated API errors", "View incident")
	check("ntfy", ntfy.Title, "Acme Cloud opened an incident")
	check("ntfy", ntfy.Body, "Investigating: Elevated API errors. Impact: Major.")
}

func TestIncidentWebhookHeadersUseIncidentPlaceholders(t *testing.T) {
	n := New(nil, &fakeSender{}, "https://downradar.info", time.Second, quietLogger())
	alert := store.PendingAlert{
		VendorName: "Acme Cloud", VendorSlug: "acme-cloud", VendorVisibility: store.VisibilityPublic,
		EventKind: store.EventIncidentResolved,
		ChangedAt: time.Date(2026, 1, 31, 9, 30, 0, 0, time.UTC),
		Incident: &store.AlertIncident{
			Title: "Elevated API errors", Status: "resolved", Impact: "major",
			URL: "https://status.example.com/inc/1",
		},
	}
	data := n.webhookData(alert)
	headers, err := renderHeaders([]store.AlertField{
		{Name: "X-Event", Value: "{{event}}"},
		{Name: "X-Incident", Value: "{{incident}}"},
		{Name: "X-Status", Value: "{{incident_status}}"},
		{Name: "X-Impact", Value: "{{incident_impact}}"},
		{Name: "X-Link", Value: "{{url}}"},
	}, data)
	if err != nil {
		t.Fatalf("renderHeaders: %v", err)
	}
	got := map[string]string{}
	for _, h := range headers {
		got[h.Name] = h.Value
	}
	if got["X-Event"] != store.EventIncidentResolved || got["X-Incident"] != "Elevated API errors" ||
		got["X-Status"] != "Resolved" || got["X-Impact"] != "Major" ||
		got["X-Link"] != "https://status.example.com/inc/1" {
		t.Errorf("incident headers = %v", got)
	}
}
