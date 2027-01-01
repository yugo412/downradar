package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

func createMonitorWithAlertRequest(
	t *testing.T, st *store.Store, router http.Handler, cookie, body string,
) (store.AdminService, store.MonitorAlertResult) {
	t.Helper()
	rec := call(t, router, http.MethodPost, "/api/v1/monitors", body, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create monitor = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Service store.AdminService       `json:"service"`
		Alert   store.MonitorAlertResult `json:"alert"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created monitor: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), created.Service.Slug) })
	return created.Service, created.Alert
}

type accountAlertList struct {
	Alerts []struct {
		ID           int64    `json:"id"`
		VendorSlug   string   `json:"vendorSlug"`
		VendorKind   string   `json:"vendorKind"`
		Email        string   `json:"email"`
		State        string   `json:"state"`
		Channels     []string `json:"channels"`
		WholeService bool     `json:"wholeService"`
		EventKinds   []string `json:"eventKinds"`
	} `json:"alerts"`
	Limit *int `json:"limit"`
	Used  int  `json:"used"`
}

func readAccountAlerts(t *testing.T, router http.Handler, cookie string) accountAlertList {
	t.Helper()
	rec := call(t, router, http.MethodGet, "/api/v1/auth/alerts", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("account alerts = %d: %s", rec.Code, rec.Body.String())
	}
	var out accountAlertList
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode account alerts: %v", err)
	}
	return out
}

// Creating a monitor without createAlert gets the creator an active whole
// monitor email alert on their account address, and the alert works through the
// existing alerts API.
func TestCreateMonitorDefaultsToActiveOwnerEmailAlert(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	other := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)
	otherCookie := sessionFor(t, st, other)

	service, alert := createMonitorWithAlertRequest(t, st, router, cookie, `{
		"name":"zz-default-alert-monitor",
		"visibility":"public",
		"components":[{"name":"Home","url":"https://default-alert-http.example.com/"}]
	}`)
	slug := service.Slug

	if !alert.Created || alert.Reason != "" {
		t.Fatalf("alert summary = %+v, want created with no reason", alert)
	}
	if alert.Channel != store.ChannelEmail || alert.Email != owner.Email || alert.Paused {
		t.Errorf("alert summary = %+v, want active email to %s", alert, owner.Email)
	}
	if alert.ManagePath != "/alerts/"+slug {
		t.Errorf("managePath = %q, want /alerts/%s", alert.ManagePath, slug)
	}
	if alert.Limit != nil {
		t.Errorf("alert limit = %v, want nil on created alert", *alert.Limit)
	}
	if service.Alert == nil || service.Alert.State != store.AlertActive ||
		len(service.Alert.Channels) != 1 || service.Alert.Channels[0] != store.ChannelEmail ||
		!service.Alert.WholeService {
		t.Errorf("service alert = %+v, want active whole email alert", service.Alert)
	}

	mine := readAccountAlerts(t, router, cookie)
	if len(mine.Alerts) != 1 {
		t.Fatalf("account alerts = %d, want 1: %+v", len(mine.Alerts), mine.Alerts)
	}
	row := mine.Alerts[0]
	if row.VendorSlug != slug || row.VendorKind != store.ServiceKindMonitor ||
		row.Email != owner.Email || row.State != store.AlertActive ||
		!row.WholeService || len(row.Channels) != 1 || row.Channels[0] != store.ChannelEmail {
		t.Errorf("account alert row = %+v", row)
	}
	if len(row.EventKinds) != 1 || row.EventKinds[0] != store.EventStatus {
		t.Errorf("eventKinds = %v, want monitor status changes only", row.EventKinds)
	}

	bell := readBell(t, router, slug, cookie)
	if !bell.Subscribed || bell.Email != owner.Email || bell.Paused || !bell.WholeService {
		t.Errorf("owner bell = %+v, want subscribed whole monitor to owner email", bell)
	}

	// The alert summary appears on the management list and detail, and follows
	// pause/delete through the existing account alerts API.
	listRec := call(t, router, http.MethodGet, "/api/v1/services", "", cookie)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list services = %d: %s", listRec.Code, listRec.Body.String())
	}
	var list struct {
		Services []store.AdminService `json:"services"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	var listed *store.AdminService
	for i := range list.Services {
		if list.Services[i].Slug == slug {
			listed = &list.Services[i]
			break
		}
	}
	if listed == nil || listed.Alert == nil || listed.Alert.State != store.AlertActive {
		t.Errorf("listed monitor alert = %+v, want active", listed)
	}

	rec := call(t, router, http.MethodPatch, fmt.Sprintf("/api/v1/auth/alerts/%d", row.ID),
		`{"state":"paused"}`, cookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("pause alert = %d: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodGet, "/api/v1/services/"+slug, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail after pause = %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Service store.AdminService `json:"service"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Service.Alert == nil || detail.Service.Alert.State != store.AlertPaused ||
		len(detail.Service.Alert.Channels) != 1 || detail.Service.Alert.Channels[0] != store.ChannelEmail {
		t.Errorf("detail alert after pause = %+v, want paused email", detail.Service.Alert)
	}

	rec = call(t, router, http.MethodDelete, fmt.Sprintf("/api/v1/auth/alerts/%d", row.ID), "", cookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete alert = %d: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodGet, "/api/v1/services/"+slug, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail after delete = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail after delete: %v", err)
	}
	if detail.Service.Alert == nil || detail.Service.Alert.State != "none" {
		t.Errorf("detail alert after delete = %+v, want none", detail.Service.Alert)
	}

	// Editing the monitor does not recreate or touch an alert the owner removed.
	rec = call(t, router, http.MethodPatch, "/api/v1/monitors/"+slug, `{"name":"zz-default-alert-edited"}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit monitor = %d: %s", rec.Code, rec.Body.String())
	}
	if got := readAccountAlerts(t, router, cookie); len(got.Alerts) != 0 {
		t.Errorf("editing recreated alert rows: %+v", got.Alerts)
	}

	// The owner's address is never part of another visitor's public answer.
	if rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", ""); rec.Code != http.StatusOK ||
		strings.Contains(rec.Body.String(), owner.Email) {
		t.Errorf("public monitor detail = %d and exposed owner email? %v", rec.Code, strings.Contains(rec.Body.String(), owner.Email))
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug, "", otherCookie); rec.Code != http.StatusNotFound {
		t.Errorf("other subscriber reading management monitor = %d, want 404", rec.Code)
	}
}

func TestCreateMonitorHonoursCreateAlertFalse(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)

	service, alert := createMonitorWithAlertRequest(t, st, router, cookie, `{
		"name":"zz-opt-out-alert-monitor",
		"visibility":"private",
		"createAlert":false,
		"components":[{"name":"Home","url":"https://opt-out-alert.example.com/"}]
	}`)
	if alert.Created || alert.Reason != store.MonitorAlertDisabled {
		t.Errorf("alert summary = %+v, want created=false reason=disabled", alert)
	}
	if alert.Channel != "" || alert.Email != "" || alert.Limit != nil {
		t.Errorf("alert summary = %+v, want no channel, email or limit", alert)
	}
	if service.Alert == nil || service.Alert.State != "none" || len(service.Alert.Channels) != 0 {
		t.Errorf("service alert = %+v, want none", service.Alert)
	}
	if mine := readAccountAlerts(t, router, cookie); len(mine.Alerts) != 0 {
		t.Errorf("account alerts = %+v, want none", mine.Alerts)
	}
	bell := readBell(t, router, service.Slug, cookie)
	if bell.Subscribed {
		t.Errorf("bell subscribed despite createAlert false: %+v", bell)
	}
}

func TestCreateMonitorAlertLimitSkipsAlertGracefully(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)
	if err := st.SetUserLimits(context.Background(), owner.ID, map[string]int{store.LimitAlert: 1}); err != nil {
		t.Fatalf("SetUserLimits: %v", err)
	}

	first, firstAlert := createMonitorWithAlertRequest(t, st, router, cookie, `{
		"name":"zz-alert-limit-first",
		"components":[{"name":"Home","url":"https://alert-limit-one.example.com/"}]
	}`)
	if !firstAlert.Created {
		t.Fatalf("first alert = %+v, want created", firstAlert)
	}

	second, secondAlert := createMonitorWithAlertRequest(t, st, router, cookie, `{
		"name":"zz-alert-limit-second",
		"components":[{"name":"Home","url":"https://alert-limit-two.example.com/"}]
	}`)
	if secondAlert.Created || secondAlert.Reason != store.MonitorAlertLimit {
		t.Errorf("second alert = %+v, want created=false reason=alert_limit", secondAlert)
	}
	if secondAlert.Limit == nil || *secondAlert.Limit != 1 {
		t.Errorf("second alert limit = %v, want 1", secondAlert.Limit)
	}
	if second.Alert == nil || second.Alert.State != "none" {
		t.Errorf("second monitor alert = %+v, want none", second.Alert)
	}

	detail := call(t, router, http.MethodGet, "/api/v1/services/"+second.Slug, "", cookie)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"slug":"`+second.Slug+`"`) {
		t.Errorf("limit-skipped monitor not created/readable: %d %s", detail.Code, detail.Body.String())
	}
	mine := readAccountAlerts(t, router, cookie)
	if len(mine.Alerts) != 1 || mine.Alerts[0].VendorSlug != first.Slug {
		t.Errorf("account alerts after quota skip = %+v, want only first monitor", mine.Alerts)
	}
	if mine.Used != 1 {
		t.Errorf("used = %d, want 1 and never over limit", mine.Used)
	}

	// Staff are not capped on alerts.
	staff := testUser(t, st, auth.RoleAdmin)
	staffCookie := sessionFor(t, st, staff)
	if err := st.SetUserLimits(context.Background(), staff.ID, map[string]int{store.LimitAlert: 0}); err != nil {
		t.Fatalf("SetUserLimits staff: %v", err)
	}
	staffService, staffAlert := createMonitorWithAlertRequest(t, st, router, staffCookie, `{
		"name":"zz-alert-limit-staff",
		"components":[{"name":"Home","url":"https://alert-limit-staff.example.com/"}]
	}`)
	_ = staffService
	if !staffAlert.Created || staffAlert.Email != staff.Email {
		t.Errorf("staff alert = %+v, want created email", staffAlert)
	}
}

func TestDeletingAMonitorRemovesItFromAccountAlerts(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)

	service, alert := createMonitorWithAlertRequest(t, st, router, cookie, `{
		"name":"zz-delete-alert-http",
		"visibility":"public",
		"components":[{"name":"Home","url":"https://delete-alert-http.example.com/"}]
	}`)
	if !alert.Created {
		t.Fatalf("alert = %+v, want created", alert)
	}
	if got := readAccountAlerts(t, router, cookie); len(got.Alerts) != 1 {
		t.Fatalf("account alerts before delete = %d, want 1", len(got.Alerts))
	}
	rec := call(t, router, http.MethodDelete, "/api/v1/monitors/"+service.Slug, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete monitor = %d: %s", rec.Code, rec.Body.String())
	}
	if got := readAccountAlerts(t, router, cookie); len(got.Alerts) != 0 {
		t.Errorf("account alerts after delete = %+v, want none", got.Alerts)
	}
}

// The first completed check being down queues the default alert after the
// settle window, with the dedicated first-check wording on the feed row.
func TestMonitorFirstCheckDownQueuesDefaultAlertThroughHTTP(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)

	service, alert := createMonitorWithAlertRequest(t, st, router, cookie, `{
		"name":"zz-first-check-http",
		"visibility":"public",
		"components":[{"name":"Home","url":"https://first-check-http.example.com/"}]
	}`)
	if !alert.Created {
		t.Fatalf("default alert = %+v, want created", alert)
	}
	ids, err := st.ComponentIDs(ctx, service.ID, []string{"c1"})
	if err != nil {
		t.Fatalf("ComponentIDs: %v", err)
	}
	at := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	if _, err := st.ApplyMonitorResults(ctx, service.ID, at, []store.MonitorCheckResult{
		{ComponentID: ids[0], Status: adapters.HealthMajor, OK: false, Error: "request failed"},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults: %v", err)
	}
	pending := monitorPendingFor(ctx, t, st, service.ID)
	if len(pending) != 1 {
		t.Fatalf("pending deliveries = %d, want 1: %+v", len(pending), pending)
	}
	if pending[0].FromStatus != store.FromFirstCheck || pending[0].ToStatus != string(adapters.HealthMajor) {
		t.Errorf("first-check delivery = %s -> %s, want %s -> major",
			pending[0].FromStatus, pending[0].ToStatus, store.FromFirstCheck)
	}
	if pending[0].Email != owner.Email {
		t.Errorf("delivery email = %q, want %q", pending[0].Email, owner.Email)
	}
}
