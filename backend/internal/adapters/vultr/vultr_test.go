package vultr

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

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, body string, status int) (*httptest.Server, *Vultr, *atomic.Int32) {
	t.Helper()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != statusPath {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, NewVultr(srv.Client()), &hits
}

func TestVultrFetchesRegionFromRealFixture(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "vultr_status.json"), http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "sgp",
		Kind:     KindVultr,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the ongoing Singapore outage", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.PageID != "status.vultr.com/sgp" {
		t.Errorf("PageID = %q, want status.vultr.com/sgp", rep.PageID)
	}
	if len(rep.Components) != 1 {
		t.Fatalf("components = %+v, want one region component", rep.Components)
	}
	component := rep.Components[0]
	if component.SourceID != "sgp" || component.Name != "Singapore" ||
		component.Group != "Singapore" || component.Position != 1 ||
		component.Status != adapters.HealthMajor {
		t.Errorf("component = %+v", component)
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want the ongoing outage and resolved maintenance", rep.Incidents)
	}
	open, closed := rep.Incidents[0], rep.Incidents[1]
	if open.SourceID != "25b3c548-8cfe-45d7-a6a7-b1371b31baac" || open.Name != "Singapore Network Outage" {
		t.Errorf("open incident = %+v", open)
	}
	if open.Status != "investigating" || open.Impact != "major" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v, want investigating major with no end", open)
	}
	if want := time.Date(2026, 12, 22, 4, 0, 40, 0, time.UTC); !open.StartedAt.Equal(want) {
		t.Errorf("open StartedAt = %v, want %v", open.StartedAt, want)
	}
	if open.URL != "https://status.vultr.com/#SGP" {
		t.Errorf("open URL = %q", open.URL)
	}
	if closed.Status != "resolved" || closed.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v, want resolved with an end", closed)
	}
	if want := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC); closed.ResolvedAt == nil || !closed.ResolvedAt.Equal(want) {
		t.Errorf("resolved at = %v, want %v", closed.ResolvedAt, want)
	}
}

func TestVultrQuietRegionFromRealFixture(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "vultr_status.json"), http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "ams",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Amsterdam" ||
		rep.Components[0].Group != "Netherlands" || rep.Components[0].Status != adapters.HealthOK {
		t.Errorf("components = %+v", rep.Components)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none for Amsterdam", rep.Incidents)
	}
}

func TestVultrResolvedMaintenanceIsHealthy(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "vultr_status.json"), http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "nrt",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok: the only alert is resolved", rep.Global)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want the resolved Tokyo maintenance", rep.Incidents)
	}
	closed := rep.Incidents[0]
	if closed.Status != "resolved" || closed.ResolvedAt == nil {
		t.Fatalf("incident = %+v, want resolved with an end", closed)
	}
	if want := time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC); !closed.ResolvedAt.Equal(want) {
		t.Errorf("ResolvedAt = %v, want %v", closed.ResolvedAt, want)
	}
	if closed.ResolvedAt != nil && closed.ResolvedAt.Before(closed.StartedAt) {
		t.Errorf("ResolvedAt %v is before StartedAt %v", closed.ResolvedAt, closed.StartedAt)
	}
}

func TestVultrRealFixtureCoversAllRegions(t *testing.T) {
	var doc statusDocument
	if err := json.Unmarshal([]byte(fixture(t, "vultr_status.json")), &doc); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if len(doc.Regions) != 33 {
		t.Errorf("regions = %d, want 33", len(doc.Regions))
	}
}

func TestVultrStatusMapping(t *testing.T) {
	body := `{
		"regions": {
			"aaa": {"location":"Alpha","country":"AA","country_name":"Aland","alerts":[
				{"id":"1","subject":"Alpha Network Outage","status":"ongoing","start_date":"2026-12-20T01:00:00+00:00"}
			]},
			"bbb": {"location":"Beta","country":"BB","country_name":"Bland","alerts":[
				{"id":"2","subject":"Beta Scheduled Maintenance","status":"ongoing","start_date":"2026-12-20T02:00:00+00:00"}
			]},
			"ccc": {"location":"Gamma","country":"CC","country_name":"Cland","alerts":[
				{"id":"3","subject":"Gamma performance issue","status":"ongoing","severity":"warning","start_date":"2026-12-20T03:00:00+00:00"}
			]},
			"ddd": {"location":"Delta","country":"DD","country_name":"Dland","alerts":[
				{"id":"4","subject":"Delta incident","status":"ongoing","severity":"critical","start_date":"2026-12-20T04:00:00+00:00"},
				{"id":"5","subject":"Delta degraded performance","status":"ongoing","start_date":"2026-12-20T05:00:00+00:00"}
			]},
			"eee": {"location":"Epsilon","country":"EE","country_name":"Eland","alerts":[
				{"id":"6","subject":"Epsilon outage resolved","status":"resolved","start_date":"2026-12-19T01:00:00+00:00","updated_at":"2026-12-19T02:30:00+00:00"}
			]}
		}
	}`

	cases := map[string]adapters.Health{
		"aaa": adapters.HealthMajor,
		"bbb": adapters.HealthMaintenance,
		"ccc": adapters.HealthDegraded,
		"ddd": adapters.HealthMajor,
		"eee": adapters.HealthOK,
	}
	for region, want := range cases {
		t.Run(region, func(t *testing.T) {
			srv, adapter, _ := serve(t, body, http.StatusOK)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: region})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.Global != want {
				t.Errorf("Global = %q, want %q", rep.Global, want)
			}
			if len(rep.Components) != 1 || rep.Components[0].Status != want {
				t.Errorf("components = %+v, want status %q", rep.Components, want)
			}
		})
	}
}

func TestVultrMaintenanceIncidentIsInProgress(t *testing.T) {
	body := `{"regions":{"bbb":{"location":"Beta","country":"BB","country_name":"Bland","alerts":[
		{"id":"2","subject":"Beta Scheduled Maintenance","status":"ongoing","start_date":"2026-12-20T02:00:00+00:00"}
	]}}}`
	srv, adapter, _ := serve(t, body, http.StatusOK)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "bbb"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want one", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.Status != "in progress" || inc.Impact != "maintenance" || inc.ResolvedAt != nil {
		t.Errorf("incident = %+v, want in progress maintenance with no end", inc)
	}
}

func TestVultrGlobalServiceAlerts(t *testing.T) {
	body := `{
		"service_alerts":[
			{"id":"g1","subject":"Vultr API issue","status":"ongoing","severity":"warning","start_date":"2026-12-21T08:00:00+00:00"},
			{"id":"g2","subject":"Vultr Console resolved","status":"resolved","start_date":"2026-12-20T08:00:00+00:00"}
		],
		"regions":{
			"aaa":{"location":"Alpha","country":"AA","country_name":"Aland","alerts":[]}
		}
	}`
	srv, adapter, _ := serve(t, body, http.StatusOK)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "aaa"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded from the ongoing global service alert", rep.Global)
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want both global alerts", rep.Incidents)
	}
	open, closed := rep.Incidents[0], rep.Incidents[1]
	if open.SourceID != "g1" || open.Status != "investigating" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v", open)
	}
	if closed.SourceID != "g2" || closed.Status != "resolved" || closed.ResolvedAt == nil {
		t.Errorf("closed incident = %+v", closed)
	}
	if open.URL != "https://status.vultr.com/#AAA" {
		t.Errorf("open URL = %q", open.URL)
	}
}

func TestVultrRegionSelection(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "vultr_status.json"), http.StatusOK)

	for _, tc := range []struct {
		name   string
		target adapters.Target
	}{
		{"endpoint", adapters.Target{URL: srv.URL, Endpoint: "sgp"}},
		{"endpoint uppercase", adapters.Target{URL: srv.URL, Endpoint: "SGP"}},
		{"url query", adapters.Target{URL: srv.URL + "/?region=sgp"}},
		{"url fragment", adapters.Target{URL: "https://status.vultr.com/#SGP"}},
		{"endpoint wins", adapters.Target{URL: srv.URL + "/?region=ams", Endpoint: "sgp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "url fragment" {
				tc.target.URL = srv.URL + "/#SGP"
			}
			rep, err := adapter.Fetch(context.Background(), tc.target)
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.PageID != "status.vultr.com/sgp" {
				t.Errorf("PageID = %q, want sgp", rep.PageID)
			}
		})
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL}); err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("error = %v, want a clear missing-region error", err)
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "zzz"}); err == nil || !strings.Contains(err.Error(), "not in the status document") {
		t.Errorf("error = %v, want unknown region", err)
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "not-a-url", Endpoint: "ams"}); err == nil || !strings.Contains(err.Error(), "scheme") {
		t.Errorf("error = %v, want invalid url", err)
	}
}

func TestVultrIncludeFilter(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "vultr_status.json"), http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL, Endpoint: "sgp", Include: []string{"singapore"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 {
		t.Errorf("components = %+v, want the included Singapore component", rep.Components)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL, Endpoint: "sgp", Include: []string{"tokyo"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 0 {
		t.Errorf("components = %+v, want none after filtering", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major even when component filtered out", rep.Global)
	}
}

func TestVultrErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"403 cloudflare", http.StatusForbidden, "<html>Just a moment...</html>", "HTTP 403"},
		{"503", http.StatusServiceUnavailable, "upstream", "HTTP 503"},
		{"non-json", http.StatusOK, "<html>not json</html>", "decode"},
		{"no regions", http.StatusOK, `{"service_alerts":[],"regions":{}}`, "lists no regions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, adapter, _ := serve(t, tc.body, tc.status)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "sgp"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}
}

func TestVultrRetryAfterIsPreserved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("upstream"))
	}))
	t.Cleanup(srv.Close)
	adapter := NewVultr(srv.Client())

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "sgp"})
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

func TestVultrCacheSharesDocumentAcrossRegions(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != statusPath {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		// Hold the first request so the concurrent callers actually share it.
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fixture(t, "vultr_status.json")))
	}))
	t.Cleanup(srv.Close)

	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	adapter := newVultr(srv.Client(), 60*time.Second, func() time.Time { return now })

	var wg sync.WaitGroup
	for _, region := range []string{"ams", "sgp", "nrt"} {
		region := region
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: region}); err != nil {
				t.Errorf("Fetch %s: %v", region, err)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Errorf("status fetched %d times, want 1 shared download", got)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "sgp"}); err != nil {
		t.Fatalf("Fetch inside ttl: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("status fetched %d times inside ttl, want 1", got)
	}

	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "sgp"}); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("status fetched %d times after ttl expiry, want 2", got)
	}
}

func TestVultrFailuresAreNotCached(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html>Just a moment...</html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fixture(t, "vultr_status.json")))
	}))
	t.Cleanup(srv.Close)
	adapter := NewVultr(srv.Client())

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "ams"}); err == nil {
		t.Fatal("Fetch accepted a 403 challenge")
	}
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL, Endpoint: "ams"})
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
