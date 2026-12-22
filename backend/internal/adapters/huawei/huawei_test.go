package huawei

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return body
}

type testServer struct {
	*httptest.Server
	hits map[string]*atomic.Int32
}

func newTestServer(t *testing.T, services, current, past []byte) (*testServer, *Huawei) {
	t.Helper()
	hits := map[string]*atomic.Int32{
		"/intl/v1/shd/services":       {},
		"/intl/v1/shd/current-events": {},
		"/intl/v1/shd/past-events":    {},
	}
	ts := &testServer{hits: hits}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counter, ok := hits[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		counter.Add(1)
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/intl/v1/shd/services":
			_, _ = w.Write(services)
		case "/intl/v1/shd/current-events":
			_, _ = w.Write(current)
		case "/intl/v1/shd/past-events":
			_, _ = w.Write(past)
		}
	}))
	t.Cleanup(ts.Close)
	adapter := &Huawei{
		client:     ts.Client(),
		eventTTL:   time.Minute,
		catalogTTL: 10 * time.Minute,
		now:        time.Now,
		cache:      map[string]cachedResponse{},
	}
	return ts, adapter
}

func TestHuaweiFetchRegionFromEndpoint(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "current_events.json"),
		fixture(t, "past_events.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      ts.URL + "/intl",
		Endpoint: "ap-southeast-3",
		Kind:     KindHuawei,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.PageID != "status.service.huaweicloud.com/ap-southeast-3" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 7 {
		t.Fatalf("components = %d, want 7", len(rep.Components))
	}
	byName := map[string]adapters.ComponentStatus{}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %s position = %d, want %d", c.Name, c.Position, i+1)
		}
		if strings.TrimSpace(c.Name) != c.Name || strings.TrimSpace(c.Group) != c.Group {
			t.Errorf("component has outer spaces: %+v", c)
		}
		if c.Name == "Storage Disaster Recovery Service" {
			t.Errorf("offline service should be excluded: %+v", c)
		}
		byName[c.Name] = c
	}
	ecs := byName["Elastic Cloud Server"]
	if ecs.Group != "Compute" || ecs.Status != adapters.HealthMajor {
		t.Errorf("ecs = %+v", ecs)
	}
	iam := byName["Identity and Access Management"]
	if iam.Group != "Security" || iam.Status != adapters.HealthMajor {
		t.Errorf("iam = %+v", iam)
	}
	elb := byName["Elastic Load Balance"]
	if elb.Group != "Networking" || elb.Status != adapters.HealthDegraded {
		t.Errorf("elb = %+v", elb)
	}
	if eip := byName["Elastic IP"]; eip.Status != adapters.HealthOK {
		t.Errorf("eip = %+v, want ok", eip)
	}
	if das := byName["Data Admin Service"]; das.Group != "Database" || das.Status != adapters.HealthOK {
		t.Errorf("das = %+v", das)
	}
	if c := byName["Cloud Container Instance"]; c.Group != "Compute" {
		t.Errorf("cci = %+v", c)
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want two active events for the region", rep.Incidents)
	}
	byID := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		byID[inc.SourceID] = inc
	}
	major, ok := byID["huawei:13"]
	if !ok {
		t.Fatalf("incident 13 missing: %+v", rep.Incidents)
	}
	if major.Status != "investigating" || major.Impact != "major" {
		t.Errorf("major incident = %+v", major)
	}
	if want := time.Date(2026, 7, 25, 19, 5, 0, 0, time.UTC); !major.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", major.StartedAt, want)
	}
	if major.ResolvedAt != nil {
		t.Errorf("ResolvedAt = %v, want nil for an active event", major.ResolvedAt)
	}
	if major.URL != incidentPage {
		t.Errorf("URL = %q", major.URL)
	}
	warning, ok := byID["huawei:14"]
	if !ok {
		t.Fatalf("incident 14 missing: %+v", rep.Incidents)
	}
	if warning.Status != "monitoring" || warning.Impact != "degraded" {
		t.Errorf("warning incident = %+v", warning)
	}
	if _, leaked := byID["huawei:15"]; leaked {
		t.Error("another region's active event leaked into Singapore")
	}

	if got := ts.hits["/intl/v1/shd/services"].Load(); got != 1 {
		t.Errorf("services hits = %d, want 1", got)
	}
}

func TestHuaweiJakartaResolvedAndActiveEvents(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "current_events.json"),
		fixture(t, "past_events.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl", Endpoint: "ap-southeast-4"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 4 {
		t.Fatalf("components = %d, want 4", len(rep.Components))
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	statuses := map[string]adapters.Health{}
	for _, c := range rep.Components {
		statuses[c.Name] = c.Status
	}
	if statuses["Identity and Access Management"] != adapters.HealthMajor ||
		statuses["Elastic Cloud Server"] != adapters.HealthMajor ||
		statuses["Elastic Load Balance"] != adapters.HealthOK {
		t.Errorf("statuses = %v", statuses)
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want one active and one resolved", rep.Incidents)
	}
	byID := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		byID[inc.SourceID] = inc
	}
	active, ok := byID["huawei:15"]
	if !ok || active.Status != "investigating" || active.Impact != "major" {
		t.Errorf("active incident = %+v", active)
	}
	resolved, ok := byID["huawei:13"]
	if !ok {
		t.Fatalf("resolved incident missing: %+v", rep.Incidents)
	}
	if resolved.Status != "resolved" || resolved.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if want := time.Date(2026, 7, 27, 0, 4, 52, 0, time.UTC); resolved.ResolvedAt == nil || !resolved.ResolvedAt.Equal(want) {
		t.Errorf("ResolvedAt = %v, want %v", resolved.ResolvedAt, want)
	}
}

func TestHuaweiRegionSelectionAndErrors(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "current_events.json"),
		fixture(t, "past_events.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl?region=ap-southeast-4"})
	if err != nil {
		t.Fatalf("Fetch from URL region: %v", err)
	}
	if len(rep.Components) != 4 {
		t.Errorf("components = %d, want 4", len(rep.Components))
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL:      ts.URL + "/intl?region=ap-southeast-3",
		Endpoint: "ap-southeast-4",
	})
	if err != nil {
		t.Fatalf("Fetch from endpoint: %v", err)
	}
	if rep.PageID != "status.service.huaweicloud.com/ap-southeast-4" {
		t.Errorf("PageID = %q, want endpoint to win over URL", rep.PageID)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl"})
	if err == nil || !strings.Contains(err.Error(), "names no region") {
		t.Errorf("error = %v, want a clear missing-region error", err)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl", Endpoint: "xx-nowhere-1"})
	if err == nil || !strings.Contains(err.Error(), "not in the status catalog") {
		t.Errorf("error = %v, want unknown region", err)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl", Endpoint: "xx-empty-1"})
	if err == nil || !strings.Contains(err.Error(), "lists no services") {
		t.Errorf("error = %v, want empty region", err)
	}
}

func TestHuaweiHonoursIncludeAndGlobal(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "current_events.json"),
		fixture(t, "past_events.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      ts.URL + "/intl",
		Endpoint: "ap-southeast-3",
		Include:  []string{"Elastic Load Balance"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Elastic Load Balance" {
		t.Fatalf("components = %+v, want only ELB", rep.Components)
	}
	if rep.Components[0].Position != 3 {
		t.Errorf("Position = %d, want its catalog position 3", rep.Components[0].Position)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the whole region's worst", rep.Global)
	}
}

func TestHuaweiSharedCacheAndExpiry(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "current_events.json"),
		fixture(t, "past_events.json"),
	)

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	adapter.now = func() time.Time { return now }

	var wg sync.WaitGroup
	for _, region := range []string{"ap-southeast-3", "ap-southeast-4", "ap-southeast-3"} {
		region := region
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl", Endpoint: region}); err != nil {
				t.Errorf("Fetch %s: %v", region, err)
			}
		}()
	}
	wg.Wait()

	for _, path := range []string{"/intl/v1/shd/services", "/intl/v1/shd/current-events", "/intl/v1/shd/past-events"} {
		if got := ts.hits[path].Load(); got != 1 {
			t.Errorf("%s fetched %d times, want 1 shared download", path, got)
		}
	}

	// A fetch after the event TTL refreshes events but keeps the catalog.
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl", Endpoint: "ap-southeast-3"}); err != nil {
		t.Fatalf("Fetch after event TTL: %v", err)
	}
	if got := ts.hits["/intl/v1/shd/current-events"].Load(); got != 2 {
		t.Errorf("current-events hits = %d, want 2 after event TTL", got)
	}
	if got := ts.hits["/intl/v1/shd/services"].Load(); got != 1 {
		t.Errorf("services hits = %d, want 1 inside catalog TTL", got)
	}

	// After the catalog TTL both are fetched again.
	now = now.Add(11 * time.Minute)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl", Endpoint: "ap-southeast-3"}); err != nil {
		t.Fatalf("Fetch after catalog TTL: %v", err)
	}
	if got := ts.hits["/intl/v1/shd/services"].Load(); got != 2 {
		t.Errorf("services hits = %d, want 2 after catalog TTL", got)
	}
}

func TestHuaweiFailures(t *testing.T) {
	cases := []struct {
		name   string
		path   string
		status int
		body   string
		want   string
	}{
		{"services non-200", "/intl/v1/shd/services", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"services non-json", "/intl/v1/shd/services", http.StatusOK, "<html>not json</html>", "decode services catalog"},
		{"current non-200", "/intl/v1/shd/current-events", http.StatusServiceUnavailable, "busy", "HTTP 503"},
		{"current non-json", "/intl/v1/shd/current-events", http.StatusOK, "{}", "decode current events"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/intl/v1/shd/services":
					if tc.path == "/intl/v1/shd/services" {
						w.WriteHeader(tc.status)
						_, _ = w.Write([]byte(tc.body))
						return
					}
					_, _ = w.Write(fixture(t, "services.json"))
				case "/intl/v1/shd/current-events":
					if tc.path == "/intl/v1/shd/current-events" {
						w.WriteHeader(tc.status)
						_, _ = w.Write([]byte(tc.body))
						return
					}
					_, _ = w.Write([]byte("[]"))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			rep, err := NewHuawei(srv.Client()).Fetch(context.Background(), adapters.Target{
				URL:      srv.URL + "/intl",
				Endpoint: "ap-southeast-3",
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
			if tc.status != http.StatusOK && rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}
}

func TestHuaweiPastEventsFailureKeepsComponents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/intl/v1/shd/services":
			_, _ = w.Write(fixture(t, "services.json"))
		case "/intl/v1/shd/current-events":
			_, _ = w.Write([]byte("[]"))
		default:
			http.Error(w, "no history", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)

	rep, err := NewHuawei(srv.Client()).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/intl",
		Endpoint: "ap-southeast-3",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none when history fails", rep.Incidents)
	}
	if len(rep.Components) != 7 || rep.Global != adapters.HealthOK {
		t.Errorf("components were lost with the history: %d / %q", len(rep.Components), rep.Global)
	}
}

func TestHuaweiGlobalEventWithoutRegions(t *testing.T) {
	current := []byte(`[{"event_id":99,"event_level":2,"desc_en":"Global console issue","event_occur_time":"2026-12-20T08:00:00Z","event_ext_infos":[]}]`)
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		current,
		[]byte(`[]`),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/intl", Endpoint: "ap-southeast-4"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].SourceID != "huawei:99" {
		t.Fatalf("incidents = %+v, want the global event", rep.Incidents)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok because no regional service is impacted", rep.Global)
	}
}

func TestHuaweiEventHelpers(t *testing.T) {
	cases := map[int]adapters.Health{
		0:  adapters.HealthUnknown,
		1:  adapters.HealthDegraded,
		2:  adapters.HealthMajor,
		9:  adapters.HealthUnknown,
		-1: adapters.HealthUnknown,
	}
	for level, want := range cases {
		if got := healthForLevel(level); got != want {
			t.Errorf("healthForLevel(%d) = %q, want %q", level, got, want)
		}
	}
	if impactForLevel(1) != "degraded" || impactForLevel(2) != "major" || impactForLevel(3) != "" {
		t.Error("unexpected impact mapping")
	}

	if got := parseTime("2026-07-25T19:05:00Z"); !got.Equal(time.Date(2026, 7, 25, 19, 5, 0, 0, time.UTC)) {
		t.Errorf("parseTime = %v", got)
	}
	if got := parseTime(""); !got.IsZero() {
		t.Errorf("parseTime(empty) = %v", got)
	}

	var ev event
	if err := json.Unmarshal([]byte(`{"event_id":13,"event_level":2}`), &ev); err != nil {
		t.Fatalf("unmarshal numeric id: %v", err)
	}
	if string(ev.EventID) != "13" {
		t.Errorf("EventID = %q, want 13", ev.EventID)
	}
	if err := json.Unmarshal([]byte(`{"event_id":"14"}`), &ev); err != nil {
		t.Fatalf("unmarshal string id: %v", err)
	}
	if string(ev.EventID) != "14" {
		t.Errorf("EventID = %q, want 14", ev.EventID)
	}

	if _, ok := incidentOf(event{EventLevel: 2, DescEn: "x"}, "ap-southeast-3", "active"); ok {
		t.Error("incident without id should be skipped")
	}
	inc, ok := incidentOf(event{EventID: "7", EventLevel: 2, DescEn: "Fallback", HasReport: true}, "ap-southeast-3", "active")
	if !ok || inc.URL != incidentPage+"#/event-reporting/7" {
		t.Errorf("incident with report = %+v, %v", inc, ok)
	}
	if serviceGroup("UNKNOWN") != "Other" {
		t.Error("unknown service group should fall back to Other")
	}
}
