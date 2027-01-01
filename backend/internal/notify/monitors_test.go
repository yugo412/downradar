package notify

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/store"
)

func TestMonitorNotificationLinksAndLabels(t *testing.T) {
	n := New(nil, &fakeSender{}, "https://downradar.info/", time.Second, quietLogger())

	if got := n.pageURL("my-site", store.VisibilityPublic); got != "https://downradar.info/my-site" {
		t.Errorf("public page URL = %q", got)
	}
	if got := n.pageURL("my-site", store.VisibilityPrivate); got != "https://downradar.info/services/my-site" {
		t.Errorf("private page URL = %q", got)
	}
	if got := pageLinkLabel(store.ServiceKindMonitor); got != "Open monitor" {
		t.Errorf("monitor link label = %q, want Open monitor", got)
	}
	if got := pageLinkLabel(store.ServiceKindStatusPage); got != "Open status page" {
		t.Errorf("status page link label = %q, want Open status page", got)
	}
	if got := emailActionLabel(store.ServiceKindMonitor); got != "View the monitor" {
		t.Errorf("monitor email action = %q, want View the monitor", got)
	}
	if got := emailActionLabel(store.ServiceKindStatusPage); got != "View the live status" {
		t.Errorf("status page email action = %q, want View the live status", got)
	}
}

// A private monitor alert goes to the signed-in monitor page with monitor wording,
// and the mirrored feed notice keeps the private link metadata.
func TestDrainSendsPrivateMonitorNotification(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	owner := noticeSubscriber(t, st)
	email := fmt.Sprintf("monitor-%d@example.com", time.Now().UnixNano())

	name := fmt.Sprintf("Private Monitor %d", time.Now().UnixNano())
	slug, err := st.CreateMonitor(ctx, store.Viewer{UserID: owner.ID}, store.NewMonitor{
		Name:                name,
		Visibility:          store.VisibilityPrivate,
		PollIntervalSeconds: 300,
		Components: []store.MonitorComponentInput{
			{Name: "Home", URL: "https://private-home.example.com/"},
			{Name: "API", URL: "https://private-api.example.com/health"},
		},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), slug) })

	due, err := st.DueMonitors(ctx, time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	var monitor *store.DueMonitor
	for i := range due {
		if due[i].Slug == slug {
			monitor = &due[i]
			break
		}
	}
	if monitor == nil {
		t.Fatalf("monitor %s not due", slug)
	}
	componentFor := func(sourceID string) int64 {
		for _, c := range monitor.Components {
			if c.SourceID == sourceID {
				return c.ComponentID
			}
		}
		t.Fatalf("monitor has no component %s", sourceID)
		return 0
	}

	if err := st.SubscribeAlert(ctx, monitor.ID, &owner.ID,
		store.EmailOnly(email, "token-"+slug, store.WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}

	// Put both results before now so the settle window has already passed for the
	// notifier's drain call.
	base := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Second)
	if _, err := st.ApplyMonitorResults(ctx, monitor.ID, base, []store.MonitorCheckResult{
		{ComponentID: componentFor("c1"), Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
		{ComponentID: componentFor("c2"), Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	}); err != nil {
		t.Fatalf("baseline ApplyMonitorResults: %v", err)
	}
	if _, err := st.ApplyMonitorResults(ctx, monitor.ID, base.Add(10*time.Minute), []store.MonitorCheckResult{
		{ComponentID: componentFor("c1"), Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
		{ComponentID: componentFor("c2"), Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	}); err != nil {
		t.Fatalf("transition ApplyMonitorResults: %v", err)
	}

	title := fmt.Sprintf("%s is now %s", name, badgeFor("major").Label)
	t.Cleanup(func() { removeNotification(t, title) })

	sender := &fakeSender{}
	n := New(st, sender, "https://downradar.info/", time.Second, quietLogger())
	if err := n.drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}
	sent := sender.sent()
	if len(sent) != 1 {
		t.Fatalf("sent = %d messages, want 1", len(sent))
	}
	if sent[0].to != email {
		t.Errorf("sent to %q, want %q", sent[0].to, email)
	}
	body := sent[0].body
	if !strings.Contains(body, "https://downradar.info/services/"+slug) {
		t.Errorf("private monitor email does not link to /services/%s:\n%s", slug, body)
	}
	if strings.Contains(body, "https://downradar.info/"+slug+"\"") {
		t.Errorf("private monitor email links to the public page:\n%s", body)
	}
	if !strings.Contains(body, "View the monitor") {
		t.Errorf("private monitor email does not use monitor wording:\n%s", body)
	}

	feed, err := st.Notifications(ctx, owner.ID, 10)
	if err != nil {
		t.Fatalf("Notifications: %v", err)
	}
	var item *store.NotificationView
	for i := range feed {
		if feed[i].Title == title {
			item = &feed[i]
			break
		}
	}
	if item == nil {
		t.Fatalf("feed %+v is missing the monitor notice", feed)
	}
	if item.ServiceSlug != slug || item.ServiceVisibility != store.VisibilityPrivate ||
		item.ServiceKind != store.ServiceKindMonitor {
		t.Errorf("feed link metadata = slug %q visibility %q kind %q",
			item.ServiceSlug, item.ServiceVisibility, item.ServiceKind)
	}
}

// A monitor added for a site that is already down tells the owner once on its
// first check, with copy that says it is the first check rather than a move
// from a previous status.
func TestFirstCheckDownEmailSaysFirstCheck(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	owner := noticeSubscriber(t, st)

	name := fmt.Sprintf("First Check Monitor %d", time.Now().UnixNano())
	created, err := st.CreateMonitorWithResult(ctx, store.Viewer{UserID: owner.ID}, store.NewMonitor{
		Name:                name,
		Visibility:          store.VisibilityPrivate,
		PollIntervalSeconds: 300,
		Components:          []store.MonitorComponentInput{{Name: "Home", URL: "https://first-check-email.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	if !created.Alert.Created || created.Alert.Email != owner.Email {
		t.Fatalf("alert = %+v, want created email to %s", created.Alert, owner.Email)
	}
	slug := created.Slug
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), slug) })

	due, err := st.DueMonitors(ctx, time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	var monitor *store.DueMonitor
	for i := range due {
		if due[i].Slug == slug {
			monitor = &due[i]
			break
		}
	}
	if monitor == nil || len(monitor.Components) != 1 {
		t.Fatalf("monitor %s not due with one component: %+v", slug, monitor)
	}

	base := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Second)
	if _, err := st.ApplyMonitorResults(ctx, monitor.ID, base, []store.MonitorCheckResult{
		{ComponentID: monitor.Components[0].ComponentID, Status: adapters.HealthMajor, OK: false, Error: "request failed"},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults: %v", err)
	}

	title := fmt.Sprintf("First check: %s is %s", name, badgeFor("major").Label)
	t.Cleanup(func() { removeNotification(t, title) })

	sender := &fakeSender{}
	n := New(st, sender, "https://downradar.info/", time.Second, quietLogger())
	if err := n.drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}
	sent := sender.sent()
	if len(sent) != 1 {
		t.Fatalf("sent = %d messages, want 1", len(sent))
	}
	if sent[0].to != owner.Email {
		t.Errorf("sent to %q, want %q", sent[0].to, owner.Email)
	}
	if !strings.Contains(sent[0].subject, "First check") {
		t.Errorf("subject = %q, want first check wording", sent[0].subject)
	}
	if !strings.Contains(strings.ToLower(sent[0].body), "first check") {
		t.Errorf("email body does not mention the first check:\n%s", sent[0].body)
	}
	if !strings.Contains(sent[0].body, "View the monitor") {
		t.Errorf("email body does not use monitor wording:\n%s", sent[0].body)
	}

	feed, err := st.Notifications(ctx, owner.ID, 10)
	if err != nil {
		t.Fatalf("Notifications: %v", err)
	}
	found := false
	for _, item := range feed {
		if item.Title == title {
			found = true
			if item.Body != "The monitor's first check found it Major outage." {
				t.Errorf("feed body = %q", item.Body)
			}
		}
	}
	if !found {
		t.Errorf("feed is missing first-check notification %q: %+v", title, feed)
	}
}
