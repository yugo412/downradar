package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

type statusHistoryAnswer struct {
	Slug       string                         `json:"slug"`
	Days       int                            `json:"days"`
	Timezone   string                         `json:"timezone"`
	Today      string                         `json:"today"`
	Service    store.StatusHistorySeries      `json:"service"`
	Components []store.StatusHistoryComponent `json:"components"`
}

func statusHistoryReport(at time.Time, global, web, api adapters.Health) adapters.Report {
	return adapters.Report{
		Global:    global,
		FetchedAt: at,
		Components: []adapters.ComponentStatus{
			{SourceID: "web", Name: "Web", Position: 1, Status: web},
			{SourceID: "api", Name: "API", Position: 2, Status: api},
		},
	}
}

func findHistoryDay(t *testing.T, days []store.StatusHistoryDay, date string) store.StatusHistoryDay {
	t.Helper()
	for _, day := range days {
		if day.Date == date {
			return day
		}
	}
	t.Fatalf("day %s not found in history", date)
	return store.StatusHistoryDay{}
}

// The endpoint returns UTC days for the service overall and each component,
// with tracked segments, coverage, cache headers and complete/today flags.
func TestStatusHistoryServesSegmentsAndCoverage(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)
	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}

	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := today.AddDate(0, 0, -3)
	dayStart := day
	// Polls every 10 minutes cover the day while healthy/degraded. The vendor
	// service default interval is 300s, so the tolerance is 10 minutes.
	for i := 0; i < 144; i++ {
		at := dayStart.Add(time.Duration(i) * 10 * time.Minute)
		status := adapters.HealthOK
		apiStatus := adapters.HealthOK
		global := adapters.HealthOK
		if i >= 60 && i < 72 {
			status = adapters.HealthDegraded
			apiStatus = adapters.HealthMajor
			global = adapters.HealthDegraded
		}
		if _, err := st.ApplyReport(ctx, id, statusHistoryReport(at, global, status, apiStatus)); err != nil {
			t.Fatalf("ApplyReport %d: %v", i, err)
		}
	}

	// A current-day poll gives today a row with a partial bar.
	if _, err := st.ApplyReport(ctx, id, statusHistoryReport(now, adapters.HealthOK, adapters.HealthOK, adapters.HealthOK)); err != nil {
		t.Fatalf("today report: %v", err)
	}
	if _, err := st.CloseStatusRollups(ctx, time.Now().UTC().Add(10*time.Minute)); err != nil {
		t.Fatalf("CloseStatusRollups: %v", err)
	}

	path := "/api/v1/vendors/" + slug + "/status-history"
	rec := call(t, router, http.MethodGet, path, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status history = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=300" {
		t.Errorf("public Cache-Control = %q", got)
	}
	var answer statusHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if answer.Slug != slug || answer.Days != 30 || answer.Timezone != "UTC" {
		t.Errorf("metadata = %s/%d/%s, want slug, 30 days, UTC", answer.Slug, answer.Days, answer.Timezone)
	}
	if answer.Today != today.Format("2006-01-02") {
		t.Errorf("today = %q, want %s", answer.Today, today.Format("2006-01-02"))
	}
	if len(answer.Service.Days) != 30 {
		t.Fatalf("service days = %d, want 30", len(answer.Service.Days))
	}
	if len(answer.Components) != 2 {
		t.Fatalf("components = %d, want 2", len(answer.Components))
	}
	if answer.Service.Coverage.TotalDays != 30 || answer.Service.Coverage.TrackedDays == 0 {
		t.Errorf("coverage = %+v, want tracked days in 30", answer.Service.Coverage)
	}
	if answer.Service.Coverage.FirstTracked == "" {
		t.Error("firstTracked is empty")
	}

	serviceDay := findHistoryDay(t, answer.Service.Days, day.Format("2006-01-02"))
	if serviceDay.Seconds.OK != 79200 || serviceDay.Seconds.Degraded != 3600 ||
		serviceDay.Seconds.Major != 3600 || serviceDay.TrackedSeconds != 86400 ||
		!serviceDay.Complete || serviceDay.Worst != "major" || !serviceDay.ComponentWeighted {
		t.Errorf("service day = %+v, want component-weighted 22h ok, 1h degraded, 1h major", serviceDay)
	}
	if serviceDay.ComponentCounts["degraded"] != 1 || serviceDay.ComponentCounts["major"] != 1 ||
		serviceDay.ComponentCounts["ok"] != 0 {
		t.Errorf("service day component counts = %+v, want one degraded and one major", serviceDay.ComponentCounts)
	}
	var web, api *store.StatusHistoryComponent
	for i := range answer.Components {
		switch answer.Components[i].SourceID {
		case "web":
			web = &answer.Components[i]
		case "api":
			api = &answer.Components[i]
		}
	}
	if web == nil || api == nil {
		t.Fatalf("missing components: %+v", answer.Components)
	}
	webDay := findHistoryDay(t, web.Days, day.Format("2006-01-02"))
	if webDay.Seconds.Degraded != 7200 || webDay.Worst != "degraded" {
		t.Errorf("web day = %+v, want same degraded period", webDay)
	}
	apiDay := findHistoryDay(t, api.Days, day.Format("2006-01-02"))
	if apiDay.Seconds.Major != 7200 || apiDay.Worst != "major" {
		t.Errorf("api day = %+v, want major over the same period", apiDay)
	}

	todayDay := findHistoryDay(t, answer.Service.Days, today.Format("2006-01-02"))
	if todayDay.Complete {
		t.Error("today is marked complete")
	}
	if todayDay.DaySeconds != 86400 || todayDay.TrackedSeconds > 86400 {
		t.Errorf("today daySeconds/tracked = %d/%d", todayDay.DaySeconds, todayDay.TrackedSeconds)
	}
	sum := todayDay.Seconds.OK + todayDay.Seconds.Degraded + todayDay.Seconds.Partial +
		todayDay.Seconds.Major + todayDay.Seconds.Maintenance + todayDay.Seconds.Unknown
	if sum != todayDay.TrackedSeconds {
		t.Errorf("today status seconds sum = %d, tracked = %d", sum, todayDay.TrackedSeconds)
	}
}

func TestStatusHistoryDaysAndEndDateValidation(t *testing.T) {
	st, router := testRouter(t)
	slug := alertVendor(t, st)
	path := "/api/v1/vendors/" + slug + "/status-history"

	rec := call(t, router, http.MethodGet, path+"?days=999", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("clamped days = %d: %s", rec.Code, rec.Body.String())
	}
	var answer statusHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if answer.Days != 60 || len(answer.Service.Days) != 60 {
		t.Errorf("clamped days = %d/%d, want 60", answer.Days, len(answer.Service.Days))
	}

	end := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	rec = call(t, router, http.MethodGet, path+"?days=7&end="+end, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("end date = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if answer.Days != 7 || len(answer.Service.Days) != 7 {
		t.Fatalf("days with end = %d/%d, want 7", answer.Days, len(answer.Service.Days))
	}
	if got := answer.Service.Days[6].Date; got != end {
		t.Errorf("last day = %q, want end %q", got, end)
	}
	if !answer.Service.Days[6].Complete {
		t.Error("a past end date day is not complete")
	}

	for _, bad := range []string{path + "?days=nope", path + "?end=2026-13-40"} {
		rec := call(t, router, http.MethodGet, bad, "", "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", bad, rec.Code)
		}
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/vendors/missing-service/status-history", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing service = %d, want 404", rec.Code)
	}
}

// Private services answer only their owner and staff and never carry a public
// cache header; hidden components are left out for the public.
func TestStatusHistoryRespectsVisibilityAndHiddenComponents(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)
	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, statusHistoryReport(time.Now().UTC(), adapters.HealthOK, adapters.HealthOK, adapters.HealthOK)); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	if err := st.SetComponentHidden(ctx, slug, "api", true); err != nil {
		t.Fatalf("SetComponentHidden: %v", err)
	}

	path := "/api/v1/vendors/" + slug + "/status-history"
	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)

	rec := call(t, router, http.MethodGet, path, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public = %d: %s", rec.Code, rec.Body.String())
	}
	var answer statusHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(answer.Components) != 1 || answer.Components[0].SourceID != "web" {
		t.Errorf("public components = %+v, want only web", answer.Components)
	}
	staffRec := call(t, router, http.MethodGet, path, "", cookie)
	if staffRec.Code != http.StatusOK {
		t.Fatalf("staff = %d: %s", staffRec.Code, staffRec.Body.String())
	}
	answer = statusHistoryAnswer{}
	if err := json.Unmarshal(staffRec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode staff: %v", err)
	}
	if len(answer.Components) != 2 {
		t.Errorf("staff components = %d, want hidden too", len(answer.Components))
	}

	private := "private"
	if err := st.UpdateService(ctx, slug, store.ServicePatch{Visibility: &private}); err != nil {
		t.Fatalf("UpdateService: %v", err)
	}
	if rec := call(t, router, http.MethodGet, path, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("public read of private = %d, want 404", rec.Code)
	}
	staffRec = call(t, router, http.MethodGet, path, "", cookie)
	if staffRec.Code != http.StatusOK {
		t.Fatalf("staff read of private = %d: %s", staffRec.Code, staffRec.Body.String())
	}
	if got := staffRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("private Cache-Control = %q, want no-store", got)
	}
}

// A day without a rollup row falls back to the legacy worst-state day with
// approximate set, instead of leaving a hole; once a rollup exists it wins.
func TestStatusHistoryFallsBackToLegacyWorstState(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)
	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := today.AddDate(0, 0, -10)
	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: day.Add(12 * time.Hour),
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	path := "/api/v1/vendors/" + slug + "/status-history?days=14"
	rec := call(t, router, http.MethodGet, path, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("history = %d: %s", rec.Code, rec.Body.String())
	}
	var answer statusHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	fallback := findHistoryDay(t, answer.Service.Days, today.AddDate(0, 0, -5).Format("2006-01-02"))
	if !fallback.Approximate || fallback.Worst != "ok" || fallback.TrackedSeconds != 0 {
		t.Errorf("fallback day = %+v, want approximate ok with zero tracked", fallback)
	}
	empty := findHistoryDay(t, answer.Service.Days, today.AddDate(0, 0, -13).Format("2006-01-02"))
	if empty.Worst != "" || empty.Approximate || empty.TrackedSeconds != 0 {
		t.Errorf("day before first event = %+v, want empty", empty)
	}

	if err := st.BackfillStatusRollups(ctx, 60, time.Now().UTC()); err != nil {
		t.Fatalf("BackfillStatusRollups: %v", err)
	}
	rec = call(t, router, http.MethodGet, path, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("history after backfill = %d: %s", rec.Code, rec.Body.String())
	}
	answer = statusHistoryAnswer{}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode after backfill: %v", err)
	}
	empty = findHistoryDay(t, answer.Service.Days, today.AddDate(0, 0, -13).Format("2006-01-02"))
	if empty.Worst != "" || empty.TrackedSeconds != 0 || empty.Approximate {
		t.Errorf("backfilled day before first event = %+v, want zero and not legacy", empty)
	}
}

// The sourceIds filter returns only the requested component series while the
// service series still describes every visible component. Both spellings work,
// duplicates and unknown ids are ignored, an empty filter asks for no component
// bars, hidden components need staff, and only anonymous public reads stay
// cacheable.
func TestStatusHistorySourceIDsFilter(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	slug := alertVendor(t, st)
	id, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		at := now.Add(-time.Duration(i) * 10 * time.Minute)
		status := adapters.HealthOK
		apiStatus := adapters.HealthDegraded
		if i == 0 {
			status = adapters.HealthDegraded
			apiStatus = adapters.HealthMajor
		}
		if _, err := st.ApplyReport(ctx, id, statusHistoryReport(at, status, status, apiStatus)); err != nil {
			t.Fatalf("ApplyReport %d: %v", i, err)
		}
	}
	if _, err := st.CloseStatusRollups(ctx, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("CloseStatusRollups: %v", err)
	}

	path := "/api/v1/vendors/" + slug + "/status-history"
	rec := call(t, router, http.MethodGet, path+"?days=30", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unfiltered = %d: %s", rec.Code, rec.Body.String())
	}
	var all statusHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatalf("decode unfiltered: %v", err)
	}
	if len(all.Components) != 2 {
		t.Fatalf("unfiltered components = %d, want 2", len(all.Components))
	}

	rec = call(t, router, http.MethodGet, path+"?days=30&sourceIds=api", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=300" {
		t.Errorf("filtered public Cache-Control = %q", got)
	}
	var filtered statusHistoryAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode filtered: %v", err)
	}
	if len(filtered.Components) != 1 || filtered.Components[0].SourceID != "api" {
		t.Fatalf("filtered components = %+v, want only api", filtered.Components)
	}
	if !reflect.DeepEqual(filtered.Service.Days, all.Service.Days) || filtered.Service.Coverage != all.Service.Coverage {
		t.Errorf("filtered service series changed: %+v vs %+v", filtered.Service, all.Service)
	}

	rec = call(t, router, http.MethodGet, path+"?days=30&sourceIds=web&source_ids=api,web,missing", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("mixed spellings = %d: %s", rec.Code, rec.Body.String())
	}
	filtered = statusHistoryAnswer{}
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode mixed: %v", err)
	}
	if len(filtered.Components) != 2 || filtered.Components[0].SourceID != "web" || filtered.Components[1].SourceID != "api" {
		t.Errorf("mixed components = %+v, want web then api", filtered.Components)
	}

	rec = call(t, router, http.MethodGet, path+"?days=30&sourceIds=", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty filter = %d: %s", rec.Code, rec.Body.String())
	}
	filtered = statusHistoryAnswer{}
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode empty filter: %v", err)
	}
	if len(filtered.Components) != 0 || len(filtered.Service.Days) != 30 {
		t.Errorf("empty filter = %d components, %d service days", len(filtered.Components), len(filtered.Service.Days))
	}

	if err := st.SetComponentHidden(ctx, slug, "api", true); err != nil {
		t.Fatalf("SetComponentHidden: %v", err)
	}
	rec = call(t, router, http.MethodGet, path+"?days=30&sourceIds=web,api", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("hidden public = %d: %s", rec.Code, rec.Body.String())
	}
	filtered = statusHistoryAnswer{}
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode hidden public: %v", err)
	}
	if len(filtered.Components) != 1 || filtered.Components[0].SourceID != "web" {
		t.Errorf("public hidden components = %+v, want only web", filtered.Components)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=300" {
		t.Errorf("public cache with hidden filter = %q", got)
	}

	staff := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, staff)
	rec = call(t, router, http.MethodGet, path+"?days=30&sourceIds=web,api", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("hidden staff = %d: %s", rec.Code, rec.Body.String())
	}
	filtered = statusHistoryAnswer{}
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode hidden staff: %v", err)
	}
	if len(filtered.Components) != 2 {
		t.Errorf("staff hidden filter = %+v, want web and api", filtered.Components)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("staff filtered Cache-Control = %q, want no-store", got)
	}
}
