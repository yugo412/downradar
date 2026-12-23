package wpengine

import (
	"context"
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

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, statuses, incident string) (*httptest.Server, *WPEngine) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case statusPath:
			_, _ = w.Write([]byte(statuses))
		case incidentPath + "987730":
			_, _ = w.Write([]byte(incident))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewWPEngine(srv.Client())
}

func TestWPEngineFetchRealFixture(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "statuses.json"), fixture(t, "incident.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug:     "wp-engine",
		URL:      srv.URL,
		Endpoint: "north-america",
		Kind:     KindWPEngine,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if rep.PageID != "wpenginestatus.com/19145" {
		t.Errorf("PageID = %q, want the North America service id", rep.PageID)
	}
	if rep.HTTPStatus != http.StatusOK || len(rep.Raw) == 0 {
		t.Errorf("HTTPStatus = %d raw = %d bytes", rep.HTTPStatus, len(rep.Raw))
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want the region's component list to replace earlier rows")
	}
	if len(rep.Components) != 1 {
		t.Fatalf("components = %+v, want the one region row", rep.Components)
	}
	c := rep.Components[0]
	if c.SourceID != "19145" || c.Name != "North America" || c.Group != "WP Platform" || c.Position != 1 {
		t.Errorf("component = %+v", c)
	}
	if c.Status != adapters.HealthOK {
		t.Errorf("component status = %q, want ok", c.Status)
	}

	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want the one active incident", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.SourceID != "987730" {
		t.Errorf("incident source = %q, want 987730", inc.SourceID)
	}
	if inc.Name != "PHP security releases (17 December 2026): no customer action required" {
		t.Errorf("incident name = %q", inc.Name)
	}
	if inc.Status != "monitoring" {
		t.Errorf("incident status = %q, want monitoring from the latest update", inc.Status)
	}
	if inc.Impact != "" {
		t.Errorf("incident impact = %q, want none while every service is operating normally", inc.Impact)
	}
	if want := time.Date(2026, 12, 17, 16, 10, 0, 0, time.UTC); !inc.StartedAt.Equal(want) {
		t.Errorf("incident started = %v, want %v", inc.StartedAt, want)
	}
	if inc.ResolvedAt != nil {
		t.Errorf("incident resolved = %v, want nil", inc.ResolvedAt)
	}
	if inc.URL != srv.URL+"/incidents/987730" {
		t.Errorf("incident url = %q", inc.URL)
	}
	if want := time.Date(2026, 12, 18, 6, 38, 12, 0, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %v, want the latest update time %v", rep.SourceUpdatedAt, want)
	}
}

func TestWPEngineServiceSelection(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "statuses.json"), fixture(t, "incident.json"))

	cases := []struct {
		endpoint string
		pageID   string
		name     string
	}{
		{"19145", "wpenginestatus.com/19145", "North America"},
		{"north-america", "wpenginestatus.com/19145", "North America"},
		{"North America", "wpenginestatus.com/19145", "North America"},
		{"19146", "wpenginestatus.com/19146", "Europe"},
		{"EUROPE", "wpenginestatus.com/19146", "Europe"},
		{"europe", "wpenginestatus.com/19146", "Europe"},
		{"19160", "wpenginestatus.com/19160", "Asia / Pacific"},
		{"asia-pacific", "wpenginestatus.com/19160", "Asia / Pacific"},
	}
	for _, tc := range cases {
		t.Run(tc.endpoint, func(t *testing.T) {
			rep, err := adapter.Fetch(context.Background(), adapters.Target{
				URL: srv.URL, Endpoint: tc.endpoint,
			})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.PageID != tc.pageID {
				t.Errorf("PageID = %q, want %q", rep.PageID, tc.pageID)
			}
			if len(rep.Components) != 1 || rep.Components[0].Name != tc.name {
				t.Errorf("components = %+v, want %s", rep.Components, tc.name)
			}
		})
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL}); err == nil || !strings.Contains(err.Error(), "names no service") {
		t.Errorf("error = %v, want a clear missing-service error", err)
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "zzz"}); err == nil || !strings.Contains(err.Error(), "not in the status document") {
		t.Errorf("error = %v, want unknown service", err)
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "MCP Service"}); err == nil || !strings.Contains(err.Error(), "not in the status document") {
		t.Errorf("error = %v, want a service without status rows to be unknown", err)
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "not-a-url", Endpoint: "europe"}); err == nil || !strings.Contains(err.Error(), "scheme") {
		t.Errorf("error = %v, want invalid url", err)
	}
}

func TestWPEngineStatusMapping(t *testing.T) {
	cases := []struct {
		code int
		want adapters.Health
	}{
		{1, adapters.HealthOK},
		{2, adapters.HealthDegraded},
		{3, adapters.HealthMajor},
		{4, adapters.HealthUnknown},
		{0, adapters.HealthUnknown},
	}
	for _, tc := range cases {
		if got := healthOf(tc.code); got != tc.want {
			t.Errorf("healthOf(%d) = %q, want %q", tc.code, got, tc.want)
		}
	}
}

func TestWPEngineServiceStatusAndGroup(t *testing.T) {
	statuses := `{"groups":[{"group_id":5975,"group_name":"WP Platform","services":[
		{"service_id":19146,"service_name":"Europe","status":2,"incident_ids":[]}
	]}],"counters":{"all_up":false}}`
	srv, adapter := serve(t, statuses, "{}")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "europe"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
	if len(rep.Components) != 1 || rep.Components[0].Status != adapters.HealthDegraded {
		t.Errorf("components = %+v, want the degraded Europe row", rep.Components)
	}
	if rep.Components[0].Group != "WP Platform" {
		t.Errorf("group = %q, want WP Platform", rep.Components[0].Group)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none", rep.Incidents)
	}
}

func TestWPEngineIncludeFilter(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "statuses.json"), fixture(t, "incident.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL, Endpoint: "europe", Include: []string{"europe"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 {
		t.Errorf("components = %+v, want the included Europe component", rep.Components)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL, Endpoint: "europe", Include: []string{"north-america"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 0 {
		t.Errorf("components = %+v, want none after filtering", rep.Components)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok even when the component is filtered out", rep.Global)
	}
}

func TestWPEngineIncidentStatusAndImpact(t *testing.T) {
	statuses := `{"groups":[{"group_id":5975,"group_name":"WP Platform","services":[
		{"service_id":19145,"service_name":"North America","status":3,"incident_ids":[42,43,44,45]}
	]}]}`

	incident42 := `{"id":42,"title":"Outage","timestamp_start":1797000000,"timestamp_end":0,"updates":[
		{"id":1,"timestamp":1797000500,"type":0,"services":[{"service_id":19145,"status":3}]},
		{"id":2,"timestamp":1797001000,"type":1,"services":[{"service_id":19145,"status":3}]}
	],"flags":{"deleted":true}}`
	incident43 := `{"id":43,"title":"Performance","timestamp_start":1797000000,"timestamp_end":0,"updates":[
		{"id":4,"timestamp":1797000500,"type":0,"services":[{"service_id":19145,"status":2}]},
		{"id":3,"timestamp":1797001000,"type":2,"services":[{"service_id":19145,"status":2}]}
	]}`
	incident44 := `{"id":44,"title":"Restored","timestamp_start":1797000000,"timestamp_end":1797002000,"updates":[
		{"id":5,"timestamp":1797001000,"type":2,"services":[{"service_id":19145,"status":3}]}
	]}`
	incident45 := `{"id":45,"title":"No updates","timestamp_start":1797000000,"timestamp_end":0,"updates":[]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case statusPath:
			_, _ = w.Write([]byte(statuses))
		case incidentPath + "42":
			_, _ = w.Write([]byte(incident42))
		case incidentPath + "43":
			_, _ = w.Write([]byte(incident43))
		case incidentPath + "44":
			_, _ = w.Write([]byte(incident44))
		case incidentPath + "45":
			_, _ = w.Write([]byte(incident45))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	adapter := NewWPEngine(srv.Client())

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "19145"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if len(rep.Incidents) != 3 {
		t.Fatalf("incidents = %+v, want three (deleted skipped)", rep.Incidents)
	}
	byID := map[string]adapters.Incident{}
	for _, item := range rep.Incidents {
		byID[item.SourceID] = item
	}
	if _, ok := byID["42"]; ok {
		t.Error("deleted incident 42 was reported")
	}

	perf := byID["43"]
	if perf.Status != "monitoring" || perf.Impact != "degraded" {
		t.Errorf("incident 43 status/impact = %q/%q, want monitoring/degraded from the latest update", perf.Status, perf.Impact)
	}
	if perf.ResolvedAt != nil {
		t.Errorf("incident 43 resolved = %v, want nil", perf.ResolvedAt)
	}

	restored := byID["44"]
	if restored.Status != "resolved" || restored.Impact != "major" {
		t.Errorf("incident 44 status/impact = %q/%q, want resolved/major", restored.Status, restored.Impact)
	}
	if restored.ResolvedAt == nil || !restored.ResolvedAt.Equal(time.Unix(1797002000, 0).UTC()) {
		t.Errorf("incident 44 resolved = %v, want timestamp_end", restored.ResolvedAt)
	}

	empty := byID["45"]
	if empty.Status != "investigating" || empty.Impact != "" {
		t.Errorf("incident 45 status/impact = %q/%q, want investigating with no impact", empty.Status, empty.Impact)
	}
}

func TestWPEngineIncidentFailureDoesNotFailFetch(t *testing.T) {
	statuses := `{"groups":[{"group_id":5975,"group_name":"WP Platform","services":[
		{"service_id":19145,"service_name":"North America","status":1,"incident_ids":[777]}
	]}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == statusPath {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(statuses))
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)

	rep, err := NewWPEngine(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "19145"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK || len(rep.Components) != 1 {
		t.Errorf("report = %+v, want the status kept when the incident read fails", rep)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none", rep.Incidents)
	}
}

func TestWPEngineErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"403 cloudflare", http.StatusForbidden, "<html>Just a moment...</html>", "HTTP 403"},
		{"503", http.StatusServiceUnavailable, "upstream", "HTTP 503"},
		{"non-json", http.StatusOK, "<html>not json</html>", "decode"},
		{"no groups", http.StatusOK, `{"groups":[]}`, "lists no groups"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			rep, err := NewWPEngine(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "19145"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}
}

func TestWPEngineRetryAfterIsPreserved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("upstream"))
	}))
	t.Cleanup(srv.Close)

	rep, err := NewWPEngine(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "19145"})
	if err == nil {
		t.Fatal("Fetch returned no error for a 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}

func TestWPEngineCacheSharesDocumentAcrossServices(t *testing.T) {
	var statusHits, incidentHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case statusPath:
			statusHits.Add(1)
			time.Sleep(20 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(fixture(t, "statuses.json")))
		case incidentPath + "987730":
			incidentHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(fixture(t, "incident.json")))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	adapter := newWPEngine(srv.Client(), 60*time.Second, func() time.Time { return now })

	var wg sync.WaitGroup
	for _, endpoint := range []string{"north-america", "europe", "asia-pacific"} {
		endpoint := endpoint
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: endpoint}); err != nil {
				t.Errorf("Fetch %s: %v", endpoint, err)
			}
		}()
	}
	wg.Wait()
	if got := statusHits.Load(); got != 1 {
		t.Errorf("status fetched %d times, want 1 shared download", got)
	}
	if got := incidentHits.Load(); got != 1 {
		t.Errorf("incident fetched %d times, want 1 shared download", got)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "europe"}); err != nil {
		t.Fatalf("Fetch inside ttl: %v", err)
	}
	if got := statusHits.Load(); got != 1 {
		t.Errorf("status fetched %d times inside ttl, want 1", got)
	}

	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "europe"}); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := statusHits.Load(); got != 2 {
		t.Errorf("status fetched %d times after ttl expiry, want 2", got)
	}
	if got := incidentHits.Load(); got != 2 {
		t.Errorf("incident fetched %d times after ttl expiry, want 2", got)
	}
}

func TestWPEngineFailuresAreNotCached(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != statusPath {
			http.NotFound(w, r)
			return
		}
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html>Just a moment...</html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fixture(t, "statuses.json")))
	}))
	t.Cleanup(srv.Close)
	adapter := NewWPEngine(srv.Client())

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "europe"}); err == nil {
		t.Fatal("Fetch accepted a 403 challenge")
	}
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "europe"})
	if err != nil {
		t.Fatalf("Fetch after transient 403: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("hits = %d, want 2", got)
	}
}
