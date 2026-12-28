package uptimekuma

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

type stub struct {
	page            string
	beats           string
	history         string
	historyNotFound bool
}

func (s stub) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q, want application/json", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/status-page/public":
			_, _ = fmt.Fprint(w, s.page)
		case "/api/status-page/heartbeat/public":
			_, _ = fmt.Fprint(w, s.beats)
		case "/api/status-page/public/incident-history":
			if s.historyNotFound {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, s.history)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fetch(t *testing.T, srv *httptest.Server, target string, include ...string) adapters.Report {
	t.Helper()
	rep, err := NewUptimeKuma(srv.Client()).Fetch(context.Background(), adapters.Target{
		Slug: "blender", URL: target, Include: include,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return rep
}

func TestFetchBlender(t *testing.T) {
	srv := stub{
		page:    fixture(t, "status_page.json"),
		beats:   fixture(t, "heartbeat.json"),
		history: fixture(t, "incident_history.json"),
	}.serve(t)

	target := srv.URL + "/status/public"
	rep := fetch(t, srv, target)

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 24 {
		t.Fatalf("components = %d, want 24", len(rep.Components))
	}
	first := rep.Components[0]
	if first.SourceID != "130" || first.Name != "Blender website" {
		t.Errorf("first component = %+v", first)
	}
	if first.Group != "Website and User Accounts" {
		t.Errorf("first group = %q, want the page group without its trailing newline", first.Group)
	}
	if first.Position != 1 || rep.Components[23].Position != 24 {
		t.Errorf("positions = %d..%d, want 1..24", first.Position, rep.Components[23].Position)
	}
	for _, c := range rep.Components {
		if c.Status != adapters.HealthOK {
			t.Errorf("%s: status = %q, want ok", c.Name, c.Status)
		}
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want the page's whole monitor list to replace the old one")
	}

	if rep.PageID != strings.TrimPrefix(srv.URL, "http://")+"/public" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if want := time.Date(2026, 12, 28, 6, 16, 56, 573_000_000, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %s, want %s", rep.SourceUpdatedAt, want)
	}
	if rep.FetchedAt.IsZero() || len(rep.Raw) == 0 {
		t.Error("FetchedAt or Raw is empty")
	}

	if len(rep.Incidents) != 3 {
		t.Fatalf("incidents = %d, want the three in the history fixture", len(rep.Incidents))
	}
	incident := rep.Incidents[0]
	if incident.SourceID != "incident-32" || incident.Name != "Downtime Blender Builder and Buildbuildbot" {
		t.Errorf("incident = %+v", incident)
	}
	if incident.Status != "resolved" || incident.Impact != "degraded" {
		t.Errorf("incident status/impact = %q/%q, want resolved/degraded", incident.Status, incident.Impact)
	}
	if want := time.Date(2026, 12, 16, 8, 27, 15, 0, time.UTC); !incident.StartedAt.Equal(want) {
		t.Errorf("incident started = %s, want %s", incident.StartedAt, want)
	}
	if incident.ResolvedAt == nil {
		t.Fatal("resolved incident has no end")
	}
	if want := time.Date(2026, 12, 19, 0, 11, 58, 0, time.UTC); !incident.ResolvedAt.Equal(want) {
		t.Errorf("incident resolved = %s, want %s", incident.ResolvedAt, want)
	}
	if incident.URL != target {
		t.Errorf("incident url = %q, want the page", incident.URL)
	}
}

func TestMapsHeartbeatStates(t *testing.T) {
	srv := stub{
		page:  pageJSON(5, "Services"),
		beats: heartbeatJSON(1, 0, 2, 3, 9),
	}.serve(t)

	rep := fetch(t, srv, srv.URL+"/status/public")

	want := []adapters.Health{
		adapters.HealthOK,
		adapters.HealthMajor,
		adapters.HealthDegraded,
		adapters.HealthMaintenance,
		adapters.HealthUnknown,
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for i, health := range want {
		if rep.Components[i].Status != health {
			t.Errorf("component %d status = %q, want %q", i, rep.Components[i].Status, health)
		}
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial for a mix of up and down", rep.Global)
	}
}

func TestOverallStatus(t *testing.T) {
	cases := []struct {
		name     string
		statuses []int
		want     adapters.Health
	}{
		{"all up", []int{1, 1, 1}, adapters.HealthOK},
		{"up and down", []int{1, 0}, adapters.HealthPartial},
		{"all down", []int{0, 0}, adapters.HealthMajor},
		{"maintenance only", []int{3, 3}, adapters.HealthMaintenance},
		{"pending only", []int{2, 2}, adapters.HealthDegraded},
		{"unknown only", []int{9}, adapters.HealthUnknown},
		{"maintenance and upkeep", []int{3, 1}, adapters.HealthMaintenance},
		{"outage beats maintenance", []int{0, 3}, adapters.HealthMajor},
		{"up and unknown", []int{1, 9}, adapters.HealthOK},
		{"down and unknown", []int{0, 9}, adapters.HealthMajor},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := stub{
				page:  pageJSON(len(tc.statuses), "Services"),
				beats: heartbeatJSON(tc.statuses...),
			}.serve(t)
			rep := fetch(t, srv, srv.URL+"/status/public")
			if rep.Global != tc.want {
				t.Errorf("Global = %q, want %q", rep.Global, tc.want)
			}
		})
	}
}

func TestMonitorWithoutHeartbeatIsUnknown(t *testing.T) {
	srv := stub{
		page:  pageJSON(2, "Services"),
		beats: `{"heartbeatList":{"1":[{"status":1,"time":"2026-12-28 06:00:00.000"}]}}`,
	}.serve(t)

	rep := fetch(t, srv, srv.URL+"/status/public")
	if len(rep.Components) != 2 {
		t.Fatalf("components = %d, want 2", len(rep.Components))
	}
	if rep.Components[0].Status != adapters.HealthOK {
		t.Errorf("first status = %q, want ok", rep.Components[0].Status)
	}
	if rep.Components[1].Status != adapters.HealthUnknown {
		t.Errorf("second status = %q, want unknown", rep.Components[1].Status)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok while one monitor is up", rep.Global)
	}
}

func TestIncludeFiltersMonitors(t *testing.T) {
	srv := stub{
		page:  pageJSON(3, "Services"),
		beats: heartbeatJSON(1, 1, 1),
	}.serve(t)

	rep := fetch(t, srv, srv.URL+"/status/public", " monitor 2 ")

	if len(rep.Components) != 1 {
		t.Fatalf("components = %d, want only the one asked for", len(rep.Components))
	}
	if rep.Components[0].Name != "Monitor 2" {
		t.Errorf("component = %+v", rep.Components[0])
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want the page overall", rep.Global)
	}
}

func TestOlderPageWithOneIncident(t *testing.T) {
	page := `{
		"config":{"slug":"public","title":"Old Kuma"},
		"incident":{"id":7,"style":"danger","title":"Database was down","active":true,"createdDate":"2026-12-01 10:00:00","lastUpdatedDate":"2026-12-01 10:05:00"},
		"publicGroupList":[{"id":1,"name":"Services","weight":1,"monitorList":[{"id":1,"name":"API","sendUrl":1,"type":"http"}]}],
		"maintenanceList":[]
	}`
	srv := stub{page: page, beats: heartbeatJSON(1), historyNotFound: true}.serve(t)

	rep := fetch(t, srv, srv.URL+"/status/public")

	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %d, want the single active incident", len(rep.Incidents))
	}
	incident := rep.Incidents[0]
	if incident.SourceID != "incident-7" || incident.Name != "Database was down" {
		t.Errorf("incident = %+v", incident)
	}
	if incident.Status != "investigating" || incident.Impact != "major" || incident.ResolvedAt != nil {
		t.Errorf("incident = %+v, want investigating, major and unresolved", incident)
	}
	if want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC); !incident.StartedAt.Equal(want) {
		t.Errorf("incident started = %s, want %s", incident.StartedAt, want)
	}
}

func TestActiveIncidentWinsOverHistoryCopy(t *testing.T) {
	page := `{
		"config":{"slug":"public"},
		"incidents":[{"id":5,"style":"warning","title":"Still going","active":true,"createdDate":"2026-12-20 10:00:00"}],
		"publicGroupList":[{"id":1,"name":"Services","weight":1,"monitorList":[{"id":1,"name":"API","type":"http"}]}],
		"maintenanceList":[{"id":3,"title":"Planned database work","status":"under-maintenance","timeslotList":[{"startDate":"2026-12-28T10:00:00Z","endDate":"2026-12-28T12:00:00Z"}]}]
	}`
	history := `{"ok":true,"incidents":[{"id":5,"style":"warning","title":"Still going","active":false,"createdDate":"2026-12-20 10:00:00","lastUpdatedDate":"2026-12-20 11:00:00"}]}`
	srv := stub{page: page, beats: heartbeatJSON(1), history: history}.serve(t)

	rep := fetch(t, srv, srv.URL+"/status/public")

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %d, want the incident and the maintenance", len(rep.Incidents))
	}
	incident := rep.Incidents[0]
	if incident.SourceID != "incident-5" || incident.Status != "investigating" || incident.ResolvedAt != nil {
		t.Errorf("incident = %+v, want the active copy still investigating", incident)
	}
	maintenance := rep.Incidents[1]
	if maintenance.SourceID != "maintenance-3" || maintenance.Status != "in_progress" {
		t.Errorf("maintenance = %+v", maintenance)
	}
	if maintenance.Impact != "maintenance" || maintenance.ResolvedAt != nil {
		t.Errorf("maintenance impact/resolved = %q/%v", maintenance.Impact, maintenance.ResolvedAt)
	}
	if want := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC); !maintenance.StartedAt.Equal(want) {
		t.Errorf("maintenance started = %s, want %s", maintenance.StartedAt, want)
	}
}

func TestIncidentHistoryFailureKeepsThePoll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status-page/public":
			_, _ = fmt.Fprint(w, pageJSON(1, "Services"))
		case "/api/status-page/heartbeat/public":
			_, _ = fmt.Fprint(w, heartbeatJSON(1))
		case "/api/status-page/public/incident-history":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rep := fetch(t, srv, srv.URL+"/status/public")
	if rep.Global != adapters.HealthOK || len(rep.Components) != 1 {
		t.Errorf("report = %+v, want the page data despite the history failure", rep)
	}
}

func TestRefusesAnotherPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"hello":"world"}`)
	}))
	defer srv.Close()

	_, err := NewUptimeKuma(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/public"})
	if err == nil {
		t.Fatal("Fetch accepted a document that is not an Uptime Kuma status page")
	}
	if !strings.Contains(err.Error(), "not an Uptime Kuma") {
		t.Errorf("error = %q", err.Error())
	}
}

func TestRefusesAPageWithNoMonitors(t *testing.T) {
	srv := stub{
		page:  `{"config":{"slug":"public"},"publicGroupList":[],"maintenanceList":[]}`,
		beats: `{"heartbeatList":{}}`,
	}.serve(t)

	_, err := NewUptimeKuma(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/public"})
	if err == nil {
		t.Fatal("Fetch accepted a page with no monitors")
	}
	if !strings.Contains(err.Error(), "no monitors") {
		t.Errorf("error = %q", err.Error())
	}
}

func TestHTTPErrorAndRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	rep, err := NewUptimeKuma(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/public"})
	if err == nil {
		t.Fatal("Fetch accepted a 429")
	}
	if rep.HTTPStatus != http.StatusTooManyRequests {
		t.Errorf("HTTPStatus = %d, want 429", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}

func TestHeartbeatErrorAndRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status-page/public":
			_, _ = fmt.Fprint(w, pageJSON(1, "Services"))
		default:
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	rep, err := NewUptimeKuma(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/public"})
	if err == nil {
		t.Fatal("Fetch accepted a page whose heartbeats failed")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 30*time.Second {
		t.Errorf("RetryAfter = %v, want 30s", rep.RetryAfter)
	}
}

func TestSourceFromPageURL(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		apiURL       string
		heartbeatURL string
		historyURL   string
		pageID       string
		wantErr      bool
	}{
		{
			name:         "slug page",
			raw:          "https://status.blender.org/status/public",
			apiURL:       "https://status.blender.org/api/status-page/public",
			heartbeatURL: "https://status.blender.org/api/status-page/heartbeat/public",
			historyURL:   "https://status.blender.org/api/status-page/public/incident-history",
			pageID:       "status.blender.org/public",
		},
		{
			name:         "trailing slash",
			raw:          "https://status.blender.org/status/public/",
			apiURL:       "https://status.blender.org/api/status-page/public",
			heartbeatURL: "https://status.blender.org/api/status-page/heartbeat/public",
			historyURL:   "https://status.blender.org/api/status-page/public/incident-history",
			pageID:       "status.blender.org/public",
		},
		{
			name:         "default page",
			raw:          "https://status.example.com/status",
			apiURL:       "https://status.example.com/api/status-page/default",
			heartbeatURL: "https://status.example.com/api/status-page/heartbeat/default",
			historyURL:   "https://status.example.com/api/status-page/default/incident-history",
			pageID:       "status.example.com/default",
		},
		{
			name:         "old default page",
			raw:          "https://status.example.com/status-page",
			apiURL:       "https://status.example.com/api/status-page/default",
			heartbeatURL: "https://status.example.com/api/status-page/heartbeat/default",
			historyURL:   "https://status.example.com/api/status-page/default/incident-history",
			pageID:       "status.example.com/default",
		},
		{
			name:         "root",
			raw:          "https://status.example.com",
			apiURL:       "https://status.example.com/api/status-page/default",
			heartbeatURL: "https://status.example.com/api/status-page/heartbeat/default",
			historyURL:   "https://status.example.com/api/status-page/default/incident-history",
			pageID:       "status.example.com/default",
		},
		{
			name:         "mounted under a path",
			raw:          "https://example.com/kuma/status/Public",
			apiURL:       "https://example.com/kuma/api/status-page/public",
			heartbeatURL: "https://example.com/kuma/api/status-page/heartbeat/public",
			historyURL:   "https://example.com/kuma/api/status-page/public/incident-history",
			pageID:       "example.com/kuma/public",
		},
		{"too many segments", "https://example.com/status/public/extra", "", "", "", "", true},
		{"not a status url", "https://example.com/foo", "", "", "", "", true},
		{"no scheme", "status.example.com/status/public", "", "", "", "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, err := uptimeKumaSource(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("uptimeKumaSource(%q) accepted the url", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("uptimeKumaSource(%q): %v", tc.raw, err)
			}
			if source.apiURL != tc.apiURL || source.heartbeatURL != tc.heartbeatURL ||
				source.historyURL != tc.historyURL || source.pageID != tc.pageID {
				t.Errorf("source = %+v", source)
			}
		})
	}
}

func pageJSON(monitors int, groupName string) string {
	list := make([]map[string]any, 0, monitors)
	for i := 1; i <= monitors; i++ {
		list = append(list, map[string]any{
			"id": i, "name": fmt.Sprintf("Monitor %d", i), "sendUrl": 1, "type": "http",
		})
	}
	page := map[string]any{
		"config": map[string]any{"slug": "public", "title": "Test page"},
		"publicGroupList": []map[string]any{
			{"id": 1, "name": groupName, "weight": 1, "monitorList": list},
		},
		"incidents":       []any{},
		"maintenanceList": []any{},
	}
	body, _ := json.Marshal(page)
	return string(body)
}

func heartbeatJSON(statuses ...int) string {
	list := make(map[string][]map[string]any, len(statuses))
	for i, status := range statuses {
		list[fmt.Sprintf("%d", i+1)] = []map[string]any{
			{"status": status, "time": "2026-12-28 06:00:00.000", "msg": "", "ping": 10},
		}
	}
	body, _ := json.Marshal(map[string]any{"heartbeatList": list})
	return string(body)
}
