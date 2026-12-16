package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

func createMonitorRequest(t *testing.T, st *store.Store, router http.Handler, cookie, body string) store.AdminService {
	t.Helper()
	rec := call(t, router, http.MethodPost, "/api/v1/monitors", body, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create monitor = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Service store.AdminService `json:"service"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created monitor: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), created.Service.Slug) })
	return created.Service
}

func monitorInList(list []store.DueMonitor, slug string) *store.DueMonitor {
	for i := range list {
		if list[i].Slug == slug {
			return &list[i]
		}
	}
	return nil
}

func TestCreateMonitorReturnsDashboardShapeAndSchedulesFirstCheck(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)

	name := fmt.Sprintf("zz-http-monitor-%d", time.Now().UnixNano())
	body := fmt.Sprintf(`{
		"name": %q,
		"visibility": "public",
		"pollIntervalSeconds": 600,
		"components": [
			{"name": "Home", "url": "https://home.example.com/"},
			{"name": "API", "url": "https://api.example.com/health", "timeoutMs": 5000}
		]
	}`, name)
	created := createMonitorRequest(t, st, router, cookie, body)

	if created.Kind != store.ServiceKindMonitor {
		t.Errorf("kind = %q, want monitor", created.Kind)
	}
	if created.Name != name || created.Visibility != store.VisibilityPublic {
		t.Errorf("name/visibility = %q/%q", created.Name, created.Visibility)
	}
	if created.PollIntervalSeconds != 600 {
		t.Errorf("pollIntervalSeconds = %d, want 600", created.PollIntervalSeconds)
	}
	if created.URL != "https://home.example.com/" {
		t.Errorf("url = %q, want the first component's url", created.URL)
	}
	if created.OwnerID == nil || *created.OwnerID != owner.ID {
		t.Errorf("ownerId = %v, want %d", created.OwnerID, owner.ID)
	}
	if created.Status != string(store.StatusPublished) || !created.Active || created.Paused {
		t.Errorf("status/active/paused = %s/%v/%v, want published/true/false",
			created.Status, created.Active, created.Paused)
	}
	if len(created.MonitorComponents) != 2 {
		t.Fatalf("monitorComponents = %+v, want two", created.MonitorComponents)
	}
	first, second := created.MonitorComponents[0], created.MonitorComponents[1]
	if first.SourceID != "c1" || first.Name != "Home" || first.URL != "https://home.example.com/" ||
		first.Kind != store.CheckKindHTTP || first.TimeoutMS != store.DefaultMonitorCheckTimeoutMS {
		t.Errorf("first component = %+v", first)
	}
	if second.SourceID != "c2" || second.Name != "API" || second.URL != "https://api.example.com/health" ||
		second.TimeoutMS != 5000 {
		t.Errorf("second component = %+v", second)
	}

	if created.NextPollAt == nil {
		t.Error("nextPollAt is nil, want the scheduled first check")
	}

	// The created monitor is scheduled for a first check on the next runner pass.
	due, err := st.DueMonitors(ctx, time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	dueMonitor := monitorInList(due, created.Slug)
	if dueMonitor == nil {
		t.Fatalf("created monitor %s is not due for its first check", created.Slug)
	}
	if len(dueMonitor.Components) != 2 {
		t.Errorf("due components = %d, want 2", len(dueMonitor.Components))
	}

	// The owner's dashboard list exposes the kind and monitor config.
	listRec := call(t, router, http.MethodGet, "/api/v1/services", "", cookie)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list services = %d, want 200: %s", listRec.Code, listRec.Body.String())
	}
	var list struct {
		Services []store.AdminService `json:"services"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	var listed *store.AdminService
	for i := range list.Services {
		if list.Services[i].Slug == created.Slug {
			listed = &list.Services[i]
		}
	}
	if listed == nil {
		t.Fatalf("created monitor %s is not in its owner's list", created.Slug)
	}
	if listed.Kind != store.ServiceKindMonitor || listed.PollIntervalSeconds != 600 ||
		len(listed.MonitorComponents) != 2 || listed.MonitorComponents[0].URL != "https://home.example.com/" {
		t.Errorf("listed monitor = %+v", listed)
	}

	detailRec := call(t, router, http.MethodGet, "/api/v1/services/"+created.Slug, "", cookie)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("get service = %d, want 200: %s", detailRec.Code, detailRec.Body.String())
	}
	var detail struct {
		Service store.AdminService `json:"service"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Service.Kind != store.ServiceKindMonitor || len(detail.Service.MonitorComponents) != 2 {
		t.Errorf("service detail = %+v", detail.Service)
	}
}

func TestMonitorCreateValidatesInputAndEnforcesLimits(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)

	badRequests := []struct {
		name string
		body string
	}{
		{"missing name", `{"components":[{"name":"A","url":"https://a.example.com/"}]}`},
		{"bad visibility", `{"name":"zz-bad-vis","visibility":"friends","components":[{"name":"A","url":"https://a.example.com/"}]}`},
		{"bad interval", `{"name":"zz-bad-int","pollIntervalSeconds":120,"components":[{"name":"A","url":"https://a.example.com/"}]}`},
		{"no components", `{"name":"zz-no-comp"}`},
		{"component without url", `{"name":"zz-no-url","components":[{"name":"A"}]}`},
		{"bad url scheme", `{"name":"zz-ftp","components":[{"name":"A","url":"ftp://a.example.com/"}]}`},
		{"private url", `{"name":"zz-private-url","components":[{"name":"A","url":"http://127.0.0.1/"}]}`},
		{"overlong url", `{"name":"zz-long-url","components":[{"name":"A","url":"https://a.example.com/` + strings.Repeat("a", 3000) + `"}]}`},
	}
	for _, tc := range badRequests {
		t.Run(tc.name, func(t *testing.T) {
			rec := call(t, router, http.MethodPost, "/api/v1/monitors", tc.body, cookie)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			var answer struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if answer.Error == "" || answer.Error[0] < 'a' || answer.Error[0] > 'z' {
				t.Errorf("error = %q, want a lower-case user-facing message", answer.Error)
			}
		})
	}

	// Duplicate URLs inside one monitor are refused.
	rec := call(t, router, http.MethodPost, "/api/v1/monitors", `{
		"name":"zz-duplicate-target",
		"components":[{"name":"A","url":"https://same.example.com/"},{"name":"B","url":"https://same.example.com/"}]
	}`, cookie)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate target = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// A name that would land on a reserved path still gets a usable slug.
	reserved := createMonitorRequest(t, st, router, cookie, `{
		"name":"Monitors",
		"components":[{"name":"Home","url":"https://about-monitor.example.com/"}]
	}`)
	if reserved.Slug == "monitors" || reserved.Slug == "" {
		t.Errorf("slug = %q, want a non-reserved generated slug", reserved.Slug)
	}

	if err := st.SetUserLimits(ctx, owner.ID, map[string]int{
		store.LimitMonitor:          2,
		store.LimitMonitorComponent: 2,
	}); err != nil {
		t.Fatalf("SetUserLimits: %v", err)
	}
	first := createMonitorRequest(t, st, router, cookie, `{
		"name":"zz-limit-first",
		"components":[{"name":"A","url":"https://limit-a.example.com/"},{"name":"B","url":"https://limit-b.example.com/"}]
	}`)
	// The reserved monitor already takes one of the two slots.
	rec = call(t, router, http.MethodPost, "/api/v1/monitors", `{
		"name":"zz-limit-over",
		"components":[{"name":"A","url":"https://limit-c.example.com/"}]
	}`, cookie)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "monitor limit") {
		t.Fatalf("over monitor limit = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	rec = call(t, router, http.MethodPost, "/api/v1/monitors/"+first.Slug+"/components",
		`{"name":"C","url":"https://limit-c.example.com/"}`, cookie)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "component limit") {
		t.Fatalf("over component limit = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// Staff are not held to the account limits.
	staff := testUser(t, st, auth.RoleAdmin)
	if err := st.SetUserLimits(ctx, staff.ID, map[string]int{
		store.LimitMonitor:          0,
		store.LimitMonitorComponent: 0,
	}); err != nil {
		t.Fatalf("SetUserLimits staff: %v", err)
	}
	staffCookie := sessionFor(t, st, staff)
	created := createMonitorRequest(t, st, router, staffCookie, `{
		"name":"zz-staff-limit",
		"components":[
			{"name":"A","url":"https://staff-a.example.com/"},
			{"name":"B","url":"https://staff-b.example.com/"},
			{"name":"C","url":"https://staff-c.example.com/"}
		]
	}`)
	if len(created.MonitorComponents) != 3 {
		t.Errorf("staff monitor components = %d, want 3", len(created.MonitorComponents))
	}
}

func TestMonitorUpdateAndComponentChanges(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)

	created := createMonitorRequest(t, st, router, cookie, `{
		"name":"zz-edit-monitor",
		"visibility":"private",
		"pollIntervalSeconds":300,
		"components":[
			{"name":"Home","url":"https://edit-home.example.com/"},
			{"name":"API","url":"https://edit-api.example.com/health"}
		]
	}`)
	slug := created.Slug
	other := testUser(t, st, auth.RoleSubscriber)

	// The owner changes monitor fields. Status-page fields in the same body are
	// ignored, not stored, and the address, kind and owner are not the owner's
	// to change.
	rec := call(t, router, http.MethodPatch, "/api/v1/monitors/"+slug, fmt.Sprintf(`{
		"name":"zz-edit-monitor-renamed",
		"visibility":"public",
		"pollIntervalSeconds":900,
		"profile":"statuspage-v2",
		"endpoint":"/api/v2/summary.json",
		"status":"rejected",
		"active":false,
		"category":"tools",
		"slug":"zz-hijacked-monitor",
		"kind":"status_page",
		"ownerId":%d
	}`, other.ID), cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("update monitor = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Service store.AdminService `json:"service"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated: %v", err)
	}
	if updated.Service.Name != "zz-edit-monitor-renamed" || updated.Service.Visibility != store.VisibilityPublic ||
		updated.Service.PollIntervalSeconds != 900 {
		t.Errorf("updated fields = %+v", updated.Service)
	}
	if updated.Service.Profile != "" || updated.Service.Endpoint != "" ||
		updated.Service.Status != string(store.StatusPublished) || !updated.Service.Active ||
		updated.Service.Category != "" {
		t.Errorf("status-page fields changed on a monitor: %+v", updated.Service)
	}
	if updated.Service.Slug != slug || updated.Service.Kind != store.ServiceKindMonitor ||
		updated.Service.OwnerID == nil || *updated.Service.OwnerID != owner.ID {
		t.Errorf("address, kind or owner changed on a monitor: %+v", updated.Service)
	}

	// The existing services PATCH can pause and resume a monitor for its owner,
	// and ignores status-page fields there too. The address, kind and owner stay
	// as they were, including a slug that would land on a reserved path.
	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+slug, fmt.Sprintf(`{
		"paused":true,"profile":"statuspage-v2","status":"rejected","active":false,
		"slug":"about","kind":"status_page","ownerId":%d
	}`, other.ID), cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("pause via services = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode paused: %v", err)
	}
	if !updated.Service.Paused || !updated.Service.Active ||
		updated.Service.Profile != "" || updated.Service.Status != string(store.StatusPublished) {
		t.Errorf("paused monitor = %+v", updated.Service)
	}
	if updated.Service.Slug != slug || updated.Service.Kind != store.ServiceKindMonitor ||
		updated.Service.OwnerID == nil || *updated.Service.OwnerID != owner.ID {
		t.Errorf("address, kind or owner changed through the services route: %+v", updated.Service)
	}
	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+slug, `{"paused":false}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("resume via services = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode resumed: %v", err)
	}
	if updated.Service.Paused {
		t.Error("monitor is still paused after resume")
	}

	// A subscriber cannot use the services route to remove, reject or stage a
	// monitor; only monitor fields are read there and the rest is ignored.
	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+slug, `{
		"active":false,"profile":"statuspage-v2","status":"rejected","endpoint":"/x"
	}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status-page fields only on a monitor = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	rowAfter, err := st.AdminGetService(context.Background(), slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if !rowAfter.Active || rowAfter.Status != string(store.StatusPublished) ||
		rowAfter.Profile != "" || rowAfter.Endpoint != "" {
		t.Errorf("monitor changed through ignored status-page fields: %+v", rowAfter)
	}

	// Add a component.
	rec = call(t, router, http.MethodPost, "/api/v1/monitors/"+slug+"/components",
		`{"name":"Docs","url":"https://edit-docs.example.com/","timeoutMs":4000}`, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add component = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var added struct {
		SourceID string             `json:"sourceId"`
		Service  store.AdminService `json:"service"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &added); err != nil {
		t.Fatalf("decode added: %v", err)
	}
	if added.SourceID != "c3" || len(added.Service.MonitorComponents) != 3 {
		t.Errorf("added component = %+v", added)
	}

	// Duplicate target and invalid URL are refused on add and update.
	rec = call(t, router, http.MethodPost, "/api/v1/monitors/"+slug+"/components",
		`{"name":"Again","url":"https://edit-home.example.com/"}`, cookie)
	if rec.Code != http.StatusConflict {
		t.Errorf("duplicate add = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodPatch, "/api/v1/monitors/"+slug+"/components/c1",
		`{"name":"Home","url":"http://169.254.169.254/"}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad update url = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// Edit an existing component.
	rec = call(t, router, http.MethodPatch, "/api/v1/monitors/"+slug+"/components/c1",
		`{"name":"Homepage","url":"https://edit-home.example.com/new","timeoutMs":5000}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("update component = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode component update: %v", err)
	}
	if got := updated.Service.MonitorComponents[0]; got.Name != "Homepage" ||
		got.URL != "https://edit-home.example.com/new" || got.TimeoutMS != 5000 {
		t.Errorf("updated component = %+v", got)
	}

	// Remove c2, then c3; the last one cannot go.
	rec = call(t, router, http.MethodDelete, "/api/v1/monitors/"+slug+"/components/c2", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove component = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodDelete, "/api/v1/monitors/"+slug+"/components/c3", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove added component = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodDelete, "/api/v1/monitors/"+slug+"/components/c1", "", cookie)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "at least one component") {
		t.Fatalf("remove last component = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// Delete the monitor: it is deactivated, not purged.
	rec = call(t, router, http.MethodDelete, "/api/v1/monitors/"+slug, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete monitor = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	row, err := st.AdminGetService(context.Background(), slug)
	if err != nil {
		t.Fatalf("AdminGetService after delete: %v", err)
	}
	if row.Active {
		t.Error("deleted monitor is still active")
	}
	if rec := call(t, router, http.MethodPatch, "/api/v1/monitors/does-not-exist", `{"name":"missing"}`, cookie); rec.Code != http.StatusNotFound {
		t.Errorf("update missing monitor = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestPrivateMonitorIsInvisibleToOthers(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	other := testUser(t, st, auth.RoleSubscriber)
	ownerCookie := sessionFor(t, st, owner)
	otherCookie := sessionFor(t, st, other)

	created := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-private-monitor",
		"visibility":"private",
		"components":[{"name":"Home","url":"https://private-monitor.example.com/"}]
	}`)
	slug := created.Slug

	// Not in the other subscriber's list.
	rec := call(t, router, http.MethodGet, "/api/v1/services", "", otherCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("list as other = %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Services []store.AdminService `json:"services"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(list.Services) != 0 {
		t.Errorf("other subscriber list = %+v, want empty", list.Services)
	}

	checks := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/services/" + slug, ""},
		{http.MethodGet, "/api/v1/services/" + slug + "/status", ""},
		{http.MethodGet, "/api/v1/vendors/" + slug, ""},
		{http.MethodPatch, "/api/v1/monitors/" + slug, `{"name":"hijacked"}`},
		{http.MethodPatch, "/api/v1/services/" + slug, `{"paused":true}`},
		{http.MethodDelete, "/api/v1/monitors/" + slug, ""},
		{http.MethodDelete, "/api/v1/services/" + slug, ""},
		{http.MethodPost, "/api/v1/monitors/" + slug + "/components", `{"name":"X","url":"https://x.example.com/"}`},
		{http.MethodPatch, "/api/v1/monitors/" + slug + "/components/c1", `{"name":"X","url":"https://x.example.com/"}`},
		{http.MethodDelete, "/api/v1/monitors/" + slug + "/components/c1", ""},
	}
	for _, check := range checks {
		rec := call(t, router, check.method, check.path, check.body, otherCookie)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s as non-owner = %d, want 404: %s", check.method, check.path, rec.Code, rec.Body.String())
		}
	}

	// A public monitor is readable on the public vendor route, while its
	// management shape stays with the owner and staff.
	public := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-public-monitor",
		"visibility":"public",
		"components":[{"name":"Home","url":"https://public-monitor.example.com/"}]
	}`)
	if rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+public.Slug, "", ""); rec.Code != http.StatusOK {
		t.Errorf("public monitor vendor read = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+public.Slug, "", otherCookie); rec.Code != http.StatusNotFound {
		t.Errorf("other subscriber reading management row = %d, want 404", rec.Code)
	}
	if rec := call(t, router, http.MethodPatch, "/api/v1/monitors/"+public.Slug, `{"name":"hijacked"}`, otherCookie); rec.Code != http.StatusNotFound {
		t.Errorf("other subscriber editing public monitor = %d, want 404", rec.Code)
	}

	// Staff can see and edit a monitor, and remove it through either route.
	moderator := testUser(t, st, auth.RoleModerator)
	modCookie := sessionFor(t, st, moderator)
	if rec := call(t, router, http.MethodPatch, "/api/v1/monitors/"+public.Slug,
		`{"visibility":"private"}`, modCookie); rec.Code != http.StatusOK {
		t.Errorf("moderator editing monitor = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+public.Slug+"/components",
		`{"sourceId":"c1","hidden":true}`, modCookie); rec.Code != http.StatusOK {
		t.Errorf("moderator hiding monitor component = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+public.Slug,
		`{"active":false}`, modCookie); rec.Code != http.StatusOK {
		t.Errorf("moderator removing monitor via services = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+public.Slug,
		`{"active":true}`, modCookie); rec.Code != http.StatusOK {
		t.Errorf("moderator restoring monitor via services = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+public.Slug,
		`{"paused":true}`, modCookie); rec.Code != http.StatusOK {
		t.Errorf("moderator pausing monitor = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodDelete, "/api/v1/services/"+public.Slug, "", modCookie); rec.Code != http.StatusOK {
		t.Errorf("moderator deleting monitor = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// Only an admin pins a monitor, and only while it is public: a private row has
// no board to sit on.
func TestOnlyAPublicMonitorCanBePinned(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)
	public := createMonitorRequest(t, st, router, cookie, `{
		"name":"zz-pin-public-monitor",
		"visibility":"public",
		"components":[{"name":"Home","url":"https://pin-public.example.com/"}]
	}`)
	private := createMonitorRequest(t, st, router, cookie, `{
		"name":"zz-pin-private-monitor",
		"visibility":"private",
		"components":[{"name":"Home","url":"https://pin-private.example.com/"}]
	}`)

	subscriber := testUser(t, st, auth.RoleSubscriber)
	subscriberCookie := sessionFor(t, st, subscriber)
	moderator := testUser(t, st, auth.RoleModerator)
	modCookie := sessionFor(t, st, moderator)
	admin := testUser(t, st, auth.RoleAdmin)
	adminCookie := sessionFor(t, st, admin)

	for _, attempt := range []struct {
		name   string
		cookie string
	}{
		{name: "subscriber", cookie: subscriberCookie},
		{name: "moderator", cookie: modCookie},
	} {
		if rec := call(t, router, http.MethodPost, "/api/v1/services/"+public.Slug+"/pin",
			`{"pinned":true}`, attempt.cookie); rec.Code != http.StatusForbidden {
			t.Errorf("%s pinning a monitor = %d, want 403", attempt.name, rec.Code)
		}
	}

	if rec := call(t, router, http.MethodPost, "/api/v1/services/"+private.Slug+"/pin",
		`{"pinned":true}`, adminCookie); rec.Code != http.StatusConflict {
		t.Errorf("pinning a private monitor = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodPost, "/api/v1/services/"+public.Slug+"/pin",
		`{"pinned":true}`, adminCookie); rec.Code != http.StatusOK {
		t.Fatalf("pinning a public monitor = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec := call(t, router, http.MethodGet, "/api/v1/vendors", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("vendors = %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Vendors []struct {
			Slug   string `json:"slug"`
			Kind   string `json:"kind"`
			Pinned bool   `json:"pinned"`
		} `json:"vendors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode vendors: %v", err)
	}
	found := false
	for _, v := range list.Vendors {
		if v.Slug == public.Slug {
			found = v.Pinned && v.Kind == store.ServiceKindMonitor
		}
	}
	if !found {
		t.Errorf("the public list does not show %s as a pinned monitor", public.Slug)
	}
}

func TestMonitorPauseResumeAndDeleteStopScheduling(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)

	created := createMonitorRequest(t, st, router, cookie, `{
		"name":"zz-pause-http",
		"components":[{"name":"Home","url":"https://pause-http.example.com/"}]
	}`)
	slug := created.Slug

	rec := call(t, router, http.MethodPatch, "/api/v1/monitors/"+slug, `{"paused":true}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("pause = %d: %s", rec.Code, rec.Body.String())
	}
	due, err := st.DueMonitors(ctx, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	if monitorInList(due, slug) != nil {
		t.Error("paused monitor is still due")
	}

	rec = call(t, router, http.MethodPatch, "/api/v1/monitors/"+slug, `{"paused":false}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("resume = %d: %s", rec.Code, rec.Body.String())
	}
	due, err = st.DueMonitors(ctx, time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors after resume: %v", err)
	}
	if monitorInList(due, slug) == nil {
		t.Error("resumed monitor is not due immediately")
	}

	rec = call(t, router, http.MethodDelete, "/api/v1/services/"+slug, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete via services = %d: %s", rec.Code, rec.Body.String())
	}
	due, err = st.DueMonitors(ctx, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("DueMonitors after delete: %v", err)
	}
	if monitorInList(due, slug) != nil {
		t.Error("deleted monitor is still due")
	}
}

func TestMonitorRoutesNeedASession(t *testing.T) {
	_, router := testRouter(t)
	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/monitors"},
		{http.MethodPatch, "/api/v1/monitors/some-slug"},
		{http.MethodDelete, "/api/v1/monitors/some-slug"},
		{http.MethodPost, "/api/v1/monitors/some-slug/components"},
		{http.MethodPatch, "/api/v1/monitors/some-slug/components/c1"},
		{http.MethodDelete, "/api/v1/monitors/some-slug/components/c1"},
	}
	for _, route := range routes {
		rec := call(t, router, route.method, route.path, "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without session = %d, want 401", route.method, route.path, rec.Code)
		}
	}
}
