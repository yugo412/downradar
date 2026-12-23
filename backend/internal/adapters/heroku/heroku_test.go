package heroku

import (
	"context"
	"fmt"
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

func serve(t *testing.T, body string) (*httptest.Server, *Heroku, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != defaultStatusPath {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q, want application/json", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, NewHeroku(srv.Client()), &hits
}

func TestHerokuFetch(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "current_status_incident.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:  srv.URL,
		Kind: KindHeroku,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.PageID != "status.heroku.com" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 3 {
		t.Fatalf("components = %d, want 3", len(rep.Components))
	}
	want := []struct {
		name   string
		id     string
		status adapters.Health
	}{
		{"Apps", "heroku:apps", adapters.HealthDegraded},
		{"Data", "heroku:data", adapters.HealthOK},
		{"Tools", "heroku:tools", adapters.HealthOK},
	}
	for i, c := range rep.Components {
		if c.Name != want[i].name || c.SourceID != want[i].id || c.Status != want[i].status || c.Position != i+1 {
			t.Errorf("component %d = %+v, want %+v", i, c, want[i])
		}
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %d, want 1", len(rep.Incidents))
	}
	inc := rep.Incidents[0]
	if inc.SourceID != "heroku:2413" || inc.Name != "Heroku Security Notification" {
		t.Errorf("incident = %+v", inc)
	}
	if inc.Status != "investigating" || inc.Impact != "degraded" {
		t.Errorf("incident status/impact = %q/%q", inc.Status, inc.Impact)
	}
	if inc.URL != "https://status.heroku.com/incidents/2413" {
		t.Errorf("incident URL = %q", inc.URL)
	}
	if inc.ResolvedAt != nil {
		t.Errorf("open incident ResolvedAt = %v, want nil", inc.ResolvedAt)
	}
	if got := inc.StartedAt.Format(time.RFC3339); got != "2022-04-15T22:32:50Z" {
		t.Errorf("StartedAt = %s", got)
	}
}

func TestHerokuScheduledMaintenance(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "current_status_scheduled.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %d, want 1", len(rep.Incidents))
	}
	inc := rep.Incidents[0]
	if inc.SourceID != "heroku:2669" || inc.Status != "scheduled" || inc.Impact != "maintenance" {
		t.Errorf("incident = %+v", inc)
	}
	if !strings.HasPrefix(inc.Name, "Heroku Maintenance scheduled") {
		t.Errorf("incident name = %q", inc.Name)
	}
}

func TestHerokuHealthyAndInclude(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "current_status.json"))
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK || len(rep.Components) != 3 || len(rep.Incidents) != 0 {
		t.Errorf("healthy report = %+v", rep)
	}

	srv2, adapter2, _ := serve(t, fixture(t, "current_status_incident.json"))
	rep, err = adapter2.Fetch(context.Background(), adapters.Target{URL: srv2.URL, Include: []string{"data", "Tools"}})
	if err != nil {
		t.Fatalf("Fetch with include: %v", err)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %d, want 2", len(rep.Components))
	}
	if rep.Components[0].Name != "Data" || rep.Components[1].Name != "Tools" {
		t.Errorf("components = %+v", rep.Components)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded from the filtered-out Apps system", rep.Global)
	}
}

func TestHerokuStatusMapping(t *testing.T) {
	cases := map[string]adapters.Health{
		"green":   adapters.HealthOK,
		"yellow":  adapters.HealthDegraded,
		"red":     adapters.HealthMajor,
		"blue":    adapters.HealthMaintenance,
		" GREEN ": adapters.HealthOK,
		"orange":  adapters.HealthUnknown,
		"":        adapters.HealthUnknown,
	}
	for raw, want := range cases {
		if got := healthOf(raw); got != want {
			t.Errorf("healthOf(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestHerokuEndpointSelection(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/custom/status" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, fixture(t, "current_status.json"))
	}))
	t.Cleanup(srv.Close)

	adapter := NewHeroku(srv.Client())
	if _, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "/custom/status",
	}); err != nil {
		t.Fatalf("relative endpoint: %v", err)
	}
	if _, err := NewHeroku(srv.Client()).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/ignored",
		Endpoint: srv.URL + "/custom/status",
	}); err != nil {
		t.Fatalf("absolute endpoint: %v", err)
	}
	if len(paths) != 2 || paths[0] != "/custom/status" || paths[1] != "/custom/status" {
		t.Errorf("paths = %v", paths)
	}
}

func TestHerokuSharedCache(t *testing.T) {
	var hits atomic.Int32
	body := fixture(t, "current_status_incident.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(20 * time.Millisecond)
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)

	adapter := NewHeroku(srv.Client())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL}); err != nil {
				t.Errorf("Fetch: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Errorf("document fetched %d times, want 1 shared download", got)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL}); err != nil {
		t.Fatalf("Fetch cached: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("document fetched %d times after cached fetch, want 1", got)
	}
}

func TestHerokuCacheExpires(t *testing.T) {
	srv, _, hits := serve(t, fixture(t, "current_status.json"))
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	adapter := newHeroku(srv.Client(), 60*time.Second, func() time.Time { return now })
	target := adapters.Target{URL: srv.URL}

	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("document fetched %d times, want 2 after TTL expiry", got)
	}
}

func TestHerokuFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"non-200", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"non-json", http.StatusOK, "<html>not here</html>", "decode"},
		{"no systems", http.StatusOK, `{"status":[],"incidents":[],"scheduled":[]}`, "lists no systems"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			t.Cleanup(srv.Close)

			rep, err := NewHeroku(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
			if tc.status != http.StatusOK && rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}

	if _, err := NewHeroku(nil).Fetch(context.Background(), adapters.Target{}); err == nil || !strings.Contains(err.Error(), "no url") {
		t.Errorf("missing url error = %v", err)
	}
}

func TestHerokuRetryAfterAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	rep, err := NewHeroku(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL})
	if err == nil {
		t.Fatal("expected an error for 503")
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	t.Cleanup(slow.Close)
	client := &http.Client{Timeout: 20 * time.Millisecond}
	if _, err := NewHeroku(client).Fetch(context.Background(), adapters.Target{URL: slow.URL}); err == nil || !strings.Contains(err.Error(), "heroku: request") {
		t.Errorf("error = %v, want a request timeout", err)
	}
}

func TestHerokuIncidentDetails(t *testing.T) {
	resolved := "2022-04-16T04:00:00Z"
	item := notice{
		ID:         1,
		Title:      "Fixed outage",
		State:      "resolved",
		CreatedAt:  "2022-04-15T22:00:00.123Z",
		UpdatedAt:  "2022-04-16T04:05:00Z",
		ResolvedAt: &resolved,
		FullURL:    "https://status.heroku.com/incidents/1",
		Systems:    []statusItem{{Name: "Apps", Status: "red"}},
	}
	inc, ok := incidentOf(item)
	if !ok {
		t.Fatal("incidentOf returned false")
	}
	if inc.Status != "resolved" || inc.Impact != "major" || inc.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", inc)
	}
	if inc.StartedAt.Format(time.RFC3339) != "2022-04-15T22:00:00Z" {
		t.Errorf("StartedAt = %s", inc.StartedAt)
	}

	unknown := notice{Title: "Mystery", State: "monitoring", CreatedAt: "bad time"}
	inc, ok = incidentOf(unknown)
	if !ok || inc.Status != "monitoring" || inc.Impact != "informational" || !inc.StartedAt.IsZero() {
		t.Errorf("fallback incident = %+v", inc)
	}
	if inc.SourceID != "heroku:Mystery" {
		t.Errorf("fallback SourceID = %q", inc.SourceID)
	}

	if _, ok := incidentOf(notice{}); ok {
		t.Error("empty notice should be skipped")
	}
}
