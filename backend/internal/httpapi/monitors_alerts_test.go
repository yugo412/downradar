package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

func monitorPendingFor(ctx context.Context, t *testing.T, st *store.Store, serviceID int64) []store.PendingAlert {
	t.Helper()
	pending, err := st.PendingAlerts(ctx, 10, 1000)
	if err != nil {
		t.Fatalf("PendingAlerts: %v", err)
	}
	var out []store.PendingAlert
	for _, p := range pending {
		if p.ServiceID == serviceID {
			out = append(out, p)
		}
	}
	return out
}

func applyMonitorChecks(
	ctx context.Context, t *testing.T, st *store.Store, serviceID int64, at time.Time,
	results []store.MonitorCheckResult,
) {
	t.Helper()
	if _, err := st.ApplyMonitorResults(ctx, serviceID, at, results); err != nil {
		t.Fatalf("ApplyMonitorResults: %v", err)
	}
}

// Any visitor can subscribe to a public monitor, and the shared apply path
// queues the transition once for the monitor's whole service state.
func TestPublicMonitorAlertQueuesDeliveryOnce(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	owner := testUser(t, st, auth.RoleSubscriber)
	ownerCookie := sessionFor(t, st, owner)

	created := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-alert-public-monitor",
		"visibility":"public",
		"createAlert":false,
		"components":[
			{"name":"Home","url":"https://alert-public-home.example.com/"},
			{"name":"API","url":"https://alert-public-api.example.com/health"}
		]
	}`)
	ids, err := st.ComponentIDs(ctx, created.ID, []string{"c1", "c2"})
	if err != nil {
		t.Fatalf("ComponentIDs: %v", err)
	}

	rec := call(t, router, http.MethodPost, "/api/v1/vendors/"+created.Slug+"/alerts",
		`{"email":"guest-monitor@example.com","wholeService":true}`, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("guest public monitor subscribe = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	applyMonitorChecks(ctx, t, st, created.ID, base, []store.MonitorCheckResult{
		{ComponentID: ids[0], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
		{ComponentID: ids[1], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	})
	if got := monitorPendingFor(ctx, t, st, created.ID); len(got) != 0 {
		t.Fatalf("first sighting queued alerts: %+v", got)
	}

	applyMonitorChecks(ctx, t, st, created.ID, base.Add(time.Minute), []store.MonitorCheckResult{
		{ComponentID: ids[0], Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
		{ComponentID: ids[1], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	})
	pending := monitorPendingFor(ctx, t, st, created.ID)
	if len(pending) != 1 {
		t.Fatalf("transition queued %d deliveries, want 1: %+v", len(pending), pending)
	}
	if pending[0].VendorVisibility != store.VisibilityPublic || pending[0].VendorKind != store.ServiceKindMonitor {
		t.Errorf("pending = visibility %q kind %q, want public monitor",
			pending[0].VendorVisibility, pending[0].VendorKind)
	}

	// The same state again is not a second change.
	applyMonitorChecks(ctx, t, st, created.ID, base.Add(2*time.Minute), []store.MonitorCheckResult{
		{ComponentID: ids[0], Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
		{ComponentID: ids[1], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	})
	if got := monitorPendingFor(ctx, t, st, created.ID); len(got) != 1 {
		t.Errorf("unchanged poll queued %d deliveries, want still 1", len(got))
	}
}

// A private monitor's alert routes are only for its owner (or staff). The owner
// can read, save, pause and remove one, and a component transition queues one
// delivery carrying the private monitor's link metadata.
func TestPrivateMonitorAlertsAreOwnerScoped(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	owner := testUser(t, st, auth.RoleSubscriber)
	other := testUser(t, st, auth.RoleSubscriber)
	ownerCookie := sessionFor(t, st, owner)
	otherCookie := sessionFor(t, st, other)

	created := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-alert-private-monitor",
		"visibility":"private",
		"createAlert":false,
		"components":[
			{"name":"Home","url":"https://alert-private-home.example.com/"},
			{"name":"API","url":"https://alert-private-api.example.com/health"}
		]
	}`)
	ids, err := st.ComponentIDs(ctx, created.ID, []string{"c1", "c2"})
	if err != nil {
		t.Fatalf("ComponentIDs: %v", err)
	}
	slug := created.Slug

	// A non-owner cannot learn that the private monitor exists, on any alert route.
	denied := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/vendors/" + slug + "/alerts", ""},
		{http.MethodPost, "/api/v1/vendors/" + slug + "/alerts", `{"email":"other@example.com","wholeService":true}`},
		{http.MethodPost, "/api/v1/vendors/" + slug + "/alerts/pause", `{"kind":"email","paused":true}`},
		{http.MethodDelete, "/api/v1/vendors/" + slug + "/alerts", ""},
	}
	for _, check := range denied {
		rec := call(t, router, check.method, check.path, check.body, otherCookie)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as non-owner = %d, want 404 or 403: %s",
				check.method, check.path, rec.Code, rec.Body.String())
		}
	}

	// The owner sees the empty alert state on their private monitor.
	state := readBell(t, router, slug, ownerCookie)
	if state.Subscribed {
		t.Fatal("private monitor starts subscribed without opt-in")
	}

	// The owner saves an alert for one component.
	rec := call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts",
		`{"email":"owner-monitor@example.com","wholeService":false,"components":["c1"]}`, ownerCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("owner private monitor subscribe = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	state = readBell(t, router, slug, ownerCookie)
	if !state.Subscribed || state.Email != "owner-monitor@example.com" || state.WholeService {
		t.Errorf("saved private monitor state = %+v", state)
	}
	if len(state.Components) != 1 || state.Components[0] != "c1" {
		t.Errorf("saved components = %v, want [c1]", state.Components)
	}

	// A check transition queues one component delivery with private-monitor metadata.
	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	applyMonitorChecks(ctx, t, st, created.ID, base, []store.MonitorCheckResult{
		{ComponentID: ids[0], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
		{ComponentID: ids[1], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	})
	applyMonitorChecks(ctx, t, st, created.ID, base.Add(time.Minute), []store.MonitorCheckResult{
		{ComponentID: ids[0], Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
		{ComponentID: ids[1], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	})
	pending := monitorPendingFor(ctx, t, st, created.ID)
	if len(pending) != 1 {
		t.Fatalf("private monitor transition queued %d deliveries, want 1: %+v", len(pending), pending)
	}
	if pending[0].VendorVisibility != store.VisibilityPrivate || pending[0].VendorKind != store.ServiceKindMonitor {
		t.Errorf("pending = visibility %q kind %q, want private monitor",
			pending[0].VendorVisibility, pending[0].VendorKind)
	}
	if pending[0].ComponentName != "Home" {
		t.Errorf("pending component = %q, want Home", pending[0].ComponentName)
	}

	// The private link (/services/{slug}) is readable by the owner but not publicly.
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug+"/status", "", ownerCookie); rec.Code != http.StatusOK {
		t.Errorf("owner private monitor page data = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("public private monitor page data = %d, want 404", rec.Code)
	}

	// Pause one way and see it reflected, then remove the alert.
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts/pause",
		`{"kind":"email","paused":true}`, ownerCookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("owner pausing private monitor alert = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	state = readBell(t, router, slug, ownerCookie)
	if !state.EmailPaused {
		t.Errorf("email way did not pause: %+v", state)
	}
	rec = call(t, router, http.MethodDelete, "/api/v1/vendors/"+slug+"/alerts", "", ownerCookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("owner removing private monitor alert = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	state = readBell(t, router, slug, ownerCookie)
	if state.Subscribed {
		t.Error("private monitor alert is still subscribed after removal")
	}

	// The account's alert list shows the now-ended subscription and its link metadata.
	rec = call(t, router, http.MethodGet, "/api/v1/auth/alerts", "", ownerCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("account alerts = %d: %s", rec.Code, rec.Body.String())
	}
	var mine struct {
		Alerts []struct {
			ID               int64  `json:"id"`
			VendorSlug       string `json:"vendorSlug"`
			VendorVisibility string `json:"vendorVisibility"`
			VendorKind       string `json:"vendorKind"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mine); err != nil {
		t.Fatalf("decode account alerts: %v", err)
	}
	if len(mine.Alerts) != 1 || mine.Alerts[0].VendorSlug != slug ||
		mine.Alerts[0].VendorVisibility != store.VisibilityPrivate ||
		mine.Alerts[0].VendorKind != store.ServiceKindMonitor {
		t.Errorf("account alerts = %+v", mine.Alerts)
	}

	// The limit counts private monitors too.
	if err := st.SetUserLimits(ctx, owner.ID, map[string]int{store.LimitAlert: 1}); err != nil {
		t.Fatalf("SetUserLimits: %v", err)
	}
	if rec := call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts",
		`{"email":"owner-monitor@example.com","wholeService":true}`, ownerCookie); rec.Code != http.StatusCreated {
		t.Fatalf("owner re-subscribe after limit = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	second := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-alert-private-limit-second",
		"visibility":"private",
		"components":[{"name":"Home","url":"https://alert-private-second.example.com/"}]
	}`)
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+second.Slug+"/alerts",
		`{"email":"owner-monitor@example.com","wholeService":true}`, ownerCookie)
	if rec.Code != http.StatusConflict {
		t.Errorf("second monitor alert over limit = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}
