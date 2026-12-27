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

type componentListAnswer struct {
	Components []store.ComponentView `json:"components"`
}

// Staff see the component list with hidden rows included, can take one off the
// public page, and can put it back. Everyone else sees the public page and
// cannot call either endpoint.
func TestStaffHideAComponentFromThePublicPage(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)

	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	report := adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: time.Now().UTC(),
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: adapters.HealthOK},
			{SourceID: "noise", Name: "Visit the page for more information", Position: 2, Status: adapters.HealthOK},
		},
	}
	if _, err := st.ApplyReport(ctx, id, report); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	publicDetail := func() store.VendorDetail {
		t.Helper()
		rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("public vendor = %d: %s", rec.Code, rec.Body.String())
		}
		var detail store.VendorDetail
		if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
			t.Fatalf("decode public vendor: %v", err)
		}
		return detail
	}
	staffList := func(cookie string) componentListAnswer {
		t.Helper()
		rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug+"/components", "", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("staff components = %d: %s", rec.Code, rec.Body.String())
		}
		var answer componentListAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("decode staff components: %v", err)
		}
		return answer
	}

	if got := len(publicDetail().ComponentsList); got != 2 {
		t.Fatalf("public components = %d, want both before hiding", got)
	}

	subscriber := testUser(t, st, auth.RoleSubscriber)
	subscriberCookie := sessionFor(t, st, subscriber)
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug+"/components", "", subscriberCookie); rec.Code != http.StatusForbidden {
		t.Errorf("a subscriber read the staff list = %d, want 403", rec.Code)
	}
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"noise","hidden":true}`, subscriberCookie); rec.Code != http.StatusForbidden {
		t.Errorf("a subscriber hid a component = %d, want 403", rec.Code)
	}

	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)

	if got := len(staffList(cookie).Components); got != 2 {
		t.Fatalf("staff components = %d, want both", got)
	}

	rec := call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"noise","hidden":true}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("hiding a component = %d: %s", rec.Code, rec.Body.String())
	}

	detail := publicDetail()
	if len(detail.ComponentsList) != 1 || detail.ComponentsList[0].SourceID != "web" {
		t.Errorf("public list = %+v, want only web", detail.ComponentsList)
	}

	list := staffList(cookie)
	if len(list.Components) != 2 {
		t.Fatalf("staff components = %d, want the hidden one too", len(list.Components))
	}
	hidden := false
	for _, c := range list.Components {
		if c.SourceID == "noise" && c.Hidden {
			hidden = true
		}
	}
	if !hidden {
		t.Error("the staff list does not mark the hidden component")
	}

	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"missing","hidden":true}`, cookie)
	if rec.Code != http.StatusNotFound {
		t.Errorf("hiding an unknown component = %d, want 404", rec.Code)
	}

	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"noise","hidden":false}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("showing the component again = %d: %s", rec.Code, rec.Body.String())
	}
	if got := len(publicDetail().ComponentsList); got != 2 {
		t.Errorf("public components after showing = %d, want both", got)
	}
}

func TestHidingAComponentRefusesAnEmptyID(t *testing.T) {
	st, router := testRouter(t)
	slug := alertVendor(t, st)
	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)

	rec := call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"hidden":true}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("an empty component id = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestStaffComponentListNeedsAServiceThatExists(t *testing.T) {
	st, router := testRouter(t)
	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)

	rec := call(t, router, http.MethodGet, "/api/v1/services/no-such-service/components", "", cookie)
	if rec.Code != http.StatusNotFound {
		t.Errorf("components of a missing service = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

type componentHistoryAnswer struct {
	SourceID string               `json:"sourceId"`
	Days     []store.ComponentDay `json:"days"`
}

type componentHistoriesAnswer struct {
	Histories []componentHistoryAnswer `json:"histories"`
}

// The history route serves a bar per day for one component, never stores it,
// and keeps a hidden component for staff only.
func TestComponentHistoryServesSixtyDays(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)

	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: time.Now().UTC(),
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: adapters.HealthOK},
		},
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	path := "/api/v1/vendors/" + slug + "/component-history"
	rec := call(t, router, http.MethodGet, path+"?sourceId=web&offset=420", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("history = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	var answer componentHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if len(answer.Days) != 60 {
		t.Fatalf("days = %d, want 60", len(answer.Days))
	}
	wantToday := time.Now().In(time.FixedZone("", 420*60)).Format("2006-01-02")
	last := answer.Days[len(answer.Days)-1]
	if last.Date != wantToday || last.Status != "ok" {
		t.Errorf("today = %s %q, want %s ok", last.Date, last.Status, wantToday)
	}

	if rec := call(t, router, http.MethodGet, path, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("history without a component = %d, want 400", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, path+"?sourceId=missing", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("history of an unknown component = %d, want 404", rec.Code)
	}

	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"web","hidden":true}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("hiding the component = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodGet, path+"?sourceId=web", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("public history of a hidden component = %d, want 404", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, path+"?sourceId=web", "", cookie); rec.Code != http.StatusOK {
		t.Errorf("staff history of a hidden component = %d: %s", rec.Code, rec.Body.String())
	}
}

// The bulk history route serves every visible component in one answer and keeps
// hidden components for staff only.
func TestComponentHistoriesServeEveryVisibleComponent(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)

	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: time.Now().UTC(),
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: adapters.HealthOK},
			{SourceID: "api", Name: "API", Position: 2, Status: adapters.HealthOK},
		},
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	path := "/api/v1/vendors/" + slug + "/component-histories"
	rec := call(t, router, http.MethodGet, path+"?offset=420", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("histories = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	var answer componentHistoriesAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode histories: %v", err)
	}
	if len(answer.Histories) != 2 {
		t.Fatalf("histories = %d, want 2", len(answer.Histories))
	}
	for _, history := range answer.Histories {
		if len(history.Days) != 60 {
			t.Errorf("days of %s = %d, want 60", history.SourceID, len(history.Days))
		}
	}

	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"api","hidden":true}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("hiding the component = %d: %s", rec.Code, rec.Body.String())
	}

	rec = call(t, router, http.MethodGet, path, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public histories = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode public histories: %v", err)
	}
	if len(answer.Histories) != 1 || answer.Histories[0].SourceID != "web" {
		t.Errorf("public histories = %+v, want only web", answer.Histories)
	}

	rec = call(t, router, http.MethodGet, path, "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff histories = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode staff histories: %v", err)
	}
	if len(answer.Histories) != 2 {
		t.Errorf("staff histories = %d, want 2", len(answer.Histories))
	}

	if rec := call(t, router, http.MethodGet, path+"?offset=nope", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad offset = %d, want 400", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, path+"?end=nope", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad end = %d, want 400", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/vendors/missing-service/component-histories", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("histories of a missing service = %d, want 404", rec.Code)
	}
}

// The history route accepts an optional end date for the sixty-day window and
// refuses a malformed one.
func TestComponentHistoryAcceptsEndDate(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)

	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: time.Now().UTC().AddDate(0, 0, -40),
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: adapters.HealthDegraded},
		},
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: time.Now().UTC().AddDate(0, 0, -39),
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: adapters.HealthOK},
		},
	}); err != nil {
		t.Fatalf("ApplyReport second: %v", err)
	}

	loc := time.FixedZone("", 420*60)
	end := time.Now().In(loc).AddDate(0, 0, -30).Format("2006-01-02")
	path := "/api/v1/vendors/" + slug + "/component-history"
	rec := call(t, router, http.MethodGet, path+"?sourceId=web&offset=420&end="+end, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("history with end = %d: %s", rec.Code, rec.Body.String())
	}
	var answer componentHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if len(answer.Days) != 60 || answer.Days[59].Date != end {
		t.Fatalf("window last = %v, want %s", answer.Days[len(answer.Days)-1], end)
	}

	if rec := call(t, router, http.MethodGet, path+"?sourceId=web&end=21-12-2026", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad end date = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// The past-date component status route serves reconstructed statuses for the
// chosen day and respects visibility, hidden components and date validation.
func TestComponentStatusesOnDate(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)

	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	loc := time.FixedZone("", 420*60)
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	incidentDay := today.AddDate(0, 0, -5)
	recoveryDay := today.AddDate(0, 0, -4)

	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Global:    adapters.HealthDegraded,
		FetchedAt: incidentDay.Add(10 * time.Hour),
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: adapters.HealthMajor},
		},
	}); err != nil {
		t.Fatalf("ApplyReport incident: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: recoveryDay.Add(10 * time.Hour),
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: adapters.HealthOK},
		},
	}); err != nil {
		t.Fatalf("ApplyReport recovery: %v", err)
	}

	path := "/api/v1/vendors/" + slug + "/component-statuses"
	date := incidentDay.Format("2006-01-02")
	rec := call(t, router, http.MethodGet, path+"?date="+date+"&offset=420", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("component statuses = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	var answer struct {
		Date       string                `json:"date"`
		Components []store.ComponentView `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode statuses: %v", err)
	}
	if answer.Date != date || len(answer.Components) != 1 || answer.Components[0].Status != "major" {
		t.Fatalf("answer = %+v, want web major on %s", answer, date)
	}

	// A day before any recorded state comes back unknown.
	before := today.AddDate(0, 0, -30).Format("2006-01-02")
	rec = call(t, router, http.MethodGet, path+"?date="+before+"&offset=420", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("component statuses before history = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode statuses before: %v", err)
	}
	if len(answer.Components) != 1 || answer.Components[0].Status != "unknown" {
		t.Errorf("before history = %+v, want unknown", answer.Components)
	}

	if rec := call(t, router, http.MethodGet, path+"?offset=420", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("missing date = %d, want 400", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, path+"?date=bad&offset=420", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad date = %d, want 400", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/vendors/missing-service/component-statuses?date="+date, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing service = %d, want 404", rec.Code)
	}

	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)
	if rec := call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"web","hidden":true}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("hiding the component = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodGet, path+"?date="+date+"&offset=420", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("public statuses after hiding = %d: %s", rec.Code, rec.Body.String())
	} else if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode statuses after hiding: %v", err)
	} else if len(answer.Components) != 0 {
		t.Errorf("public statuses after hiding = %+v, want none", answer.Components)
	}
	if rec := call(t, router, http.MethodGet, path+"?date="+date+"&offset=420", "", cookie); rec.Code != http.StatusOK {
		t.Fatalf("staff statuses after hiding = %d: %s", rec.Code, rec.Body.String())
	} else if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode staff statuses after hiding: %v", err)
	} else if len(answer.Components) != 1 || !answer.Components[0].Hidden {
		t.Errorf("staff statuses after hiding = %+v, want hidden web", answer.Components)
	}
}
