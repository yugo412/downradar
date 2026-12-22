package hetzner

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

func serve(t *testing.T, page, feed string, failFeed bool) (*httptest.Server, *Hetzner, *atomic.Int32, *atomic.Int32) {
	t.Helper()

	var pageHits, feedHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			pageHits.Add(1)
			if r.Header.Get("User-Agent") == "" {
				t.Error("empty User-Agent")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(page))
		case feedPath:
			feedHits.Add(1)
			if failFeed {
				http.Error(w, "no feed", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(feed))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewHetzner(srv.Client()), &pageHits, &feedHits
}

func target(srv *httptest.Server, endpoint string, include ...string) adapters.Target {
	return adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: endpoint,
		Kind:     KindHetzner,
		Include:  include,
	}
}

func TestHetznerFetchLocation(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	rep, err := adapter.Fetch(context.Background(), target(srv, "FSN1"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.PageID != "status.hetzner.com/fsn1" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 23 {
		t.Fatalf("components = %d, want 23 FSN1 datacenters", len(rep.Components))
	}
	first := rep.Components[0]
	if first.Name != "FSN1-DC1" || first.Group != "FSN1" || first.Position != 1 || first.Status != adapters.HealthOK {
		t.Errorf("first component = %+v", first)
	}
	last := rep.Components[len(rep.Components)-1]
	if last.Name != "FSN1-DC9" && last.Name != "FSN1-DC24" {
		t.Errorf("last component = %+v", last)
	}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, c.Position, i+1)
		}
		if !strings.HasPrefix(c.Name, "FSN1-DC") {
			t.Errorf("component %d = %q, want an FSN1 datacenter", i, c.Name)
		}
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want the two FSN1 datacenter maintenances", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.SourceID != "c66d3725-e7e6-4d64-946c-63654cbe3f15" {
		t.Errorf("incident id = %q", inc.SourceID)
	}
	if inc.Status != "resolved" || inc.ResolvedAt == nil {
		t.Errorf("incident = %+v, want resolved", inc)
	}
	if inc.Impact != "maintenance" {
		t.Errorf("incident impact = %q, want maintenance", inc.Impact)
	}
	if want := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC); !inc.StartedAt.Equal(want) {
		t.Errorf("incident started = %v, want %v", inc.StartedAt, want)
	}
}

func TestHetznerFetchSystemFromEndpointOrURL(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=Cloud"})
	if err != nil {
		t.Fatalf("Fetch from URL region: %v", err)
	}
	if rep.PageID != "status.hetzner.com/cloud" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 5 {
		t.Fatalf("components = %d, want the five Cloud systems", len(rep.Components))
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}

	rep, err = adapter.Fetch(context.Background(), target(srv, "44"))
	if err != nil {
		t.Fatalf("Fetch by system id: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "vSwitch" {
		t.Fatalf("components = %+v, want only vSwitch", rep.Components)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded for the open vSwitch outage", rep.Global)
	}
}

func TestHetznerAllSystems(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	rep, err := adapter.Fetch(context.Background(), target(srv, "all"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 91 {
		t.Fatalf("components = %d, want 91 published systems", len(rep.Components))
	}
	names := map[string]bool{}
	for _, c := range rep.Components {
		names[c.Name] = true
	}
	for _, hidden := range []string{"General", "system images", "Mirror"} {
		if names[hidden] {
			t.Errorf("hidden system %q was reported", hidden)
		}
	}
}

func TestHetznerStatusMappingAndIncidents(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	rep, err := adapter.Fetch(context.Background(), target(srv, "44"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want the open vSwitch outage", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.Name != "Fault of vSwitch coupling" || inc.Status != "in progress" || inc.Impact != "degraded" {
		t.Errorf("incident = %+v", inc)
	}
	if inc.ResolvedAt != nil {
		t.Errorf("open incident resolved at %v", inc.ResolvedAt)
	}
	if inc.URL != "https://status.hetzner.com/incident/24d2e841-c44b-4bc6-a51a-4df19ca67c42" {
		t.Errorf("incident URL = %q", inc.URL)
	}
	if want := time.Date(2026, 11, 25, 14, 18, 0, 0, time.UTC); !inc.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", inc.StartedAt, want)
	}

	// The Cloud scope is unaffected by the vSwitch outage, so its system status
	// stays ok while the outage is still listed as an incident.
	cloud, err := adapter.Fetch(context.Background(), target(srv, "Cloud"))
	if err != nil {
		t.Fatalf("Fetch Cloud: %v", err)
	}
	if cloud.Global != adapters.HealthOK {
		t.Errorf("Cloud Global = %q, want ok", cloud.Global)
	}
	for _, inc := range cloud.Incidents {
		if inc.Name == "Fault of vSwitch coupling" {
			t.Errorf("vSwitch incident leaked into Cloud: %+v", cloud.Incidents)
		}
	}
}

func TestHetznerKeepsOnlyChosenComponents(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	rep, err := adapter.Fetch(context.Background(), target(srv, "FSN1", "FSN1-DC16"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "FSN1-DC16" {
		t.Fatalf("components = %+v, want only FSN1-DC16", rep.Components)
	}
	if rep.Components[0].Position != 16 {
		t.Errorf("Position = %d, want its page position", rep.Components[0].Position)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want the whole selection's worst", rep.Global)
	}
}

func TestHetznerFeedAddsNoticesThePageMissed(t *testing.T) {
	feed := `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>Hetzner Online GmbH - Status-Webseite</title>
  <entry>
    <id>https://status.hetzner.com/11111111-2222-3333-4444-555555555555/0</id>
    <updated>2026-12-22T09:00:00+00:00</updated>
    <link href="https://status.hetzner.com/incident/11111111-2222-3333-4444-555555555555" />
    <title>Object Storage FSN notice</title>
    <category term="Object Storage"/>
    <content type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml"><p>Start: 2026-12-22T08:00:00+00:00</p><p>Object Storage in FSN1 is slow.</p></div></content>
  </entry>
</feed>`
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), feed, false)

	rep, err := adapter.Fetch(context.Background(), target(srv, "Cloud"))
	if err != nil {
		t.Fatalf("Fetch Cloud: %v", err)
	}
	found := false
	for _, inc := range rep.Incidents {
		if inc.SourceID == "11111111-2222-3333-4444-555555555555" {
			found = true
			if inc.Name != "Object Storage FSN notice" || inc.Status != "identified" {
				t.Errorf("feed incident = %+v", inc)
			}
			if inc.Impact != "informational" {
				t.Errorf("feed incident impact = %q, want informational", inc.Impact)
			}
			if want := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC); !inc.StartedAt.Equal(want) {
				t.Errorf("feed incident started = %v, want %v", inc.StartedAt, want)
			}
		}
	}
	if !found {
		t.Errorf("feed notice missing from Cloud incidents: %+v", rep.Incidents)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok (an informational notice is not a fault)", rep.Global)
	}

	storage, err := adapter.Fetch(context.Background(), target(srv, "Storage"))
	if err != nil {
		t.Fatalf("Fetch Storage: %v", err)
	}
	for _, inc := range storage.Incidents {
		if inc.SourceID == "11111111-2222-3333-4444-555555555555" {
			t.Errorf("Object Storage notice leaked into Storage: %+v", storage.Incidents)
		}
	}
}

func TestHetznerFeedFailureKeepsThePage(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), "", true)

	rep, err := adapter.Fetch(context.Background(), target(srv, "FSN1"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 23 || rep.Global != adapters.HealthOK {
		t.Errorf("components were lost with the feed: %d / %q", len(rep.Components), rep.Global)
	}
	if len(rep.Incidents) != 2 {
		t.Errorf("incidents = %+v, want the page's own resolved incidents", rep.Incidents)
	}
}

func TestHetznerSharedCache(t *testing.T) {
	srv, adapter, pageHits, feedHits := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	var wg sync.WaitGroup
	for _, scope := range []string{"FSN1", "HEL1", "NBG1", "Cloud", "all"} {
		scope := scope
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), target(srv, scope)); err != nil {
				t.Errorf("Fetch %s: %v", scope, err)
			}
		}()
	}
	wg.Wait()

	if got := pageHits.Load(); got != 1 {
		t.Errorf("page fetched %d times, want 1 shared download", got)
	}
	if got := feedHits.Load(); got != 1 {
		t.Errorf("feed fetched %d times, want 1 shared download", got)
	}
}

func TestHetznerCacheExpires(t *testing.T) {
	srv, _, pageHits, _ := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	adapter := newHetzner(srv.Client(), 60*time.Second, func() time.Time { return now })

	tgt := target(srv, "FSN1")
	if _, err := adapter.Fetch(context.Background(), tgt); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), tgt); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := pageHits.Load(); got != 2 {
		t.Errorf("page fetched %d times, want 2 after TTL expiry", got)
	}
}

func TestHetznerUnknownScopeFails(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "hetzner.html"), fixture(t, "en.atom"), false)

	_, err := adapter.Fetch(context.Background(), target(srv, "Nowhere"))
	if err == nil || !strings.Contains(err.Error(), "not a system") {
		t.Errorf("error = %v, want unknown system", err)
	}
	_, err = adapter.Fetch(context.Background(), target(srv, "1"))
	if err == nil || !strings.Contains(err.Error(), "not a published system") {
		t.Errorf("error = %v, want hidden system rejection", err)
	}
}

func TestHetznerFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"non-200", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"no next data", http.StatusOK, `<html><body>not Hetzner</body></html>`, "no __NEXT_DATA__"},
		{"bad json", http.StatusOK, `<script id="__NEXT_DATA__" type="application/json">{bad</script>`, "decode"},
		{"no systems", http.StatusOK, `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"systems":[]}}}</script>`, "lists no systems"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			rep, err := NewHetzner(srv.Client()).Fetch(context.Background(), target(srv, "FSN1"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
			if tc.status != http.StatusOK && rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}
}

func TestHetznerIncidentStatusMapping(t *testing.T) {
	cases := []struct {
		kind  string
		state string
		want  adapters.Health
	}{
		{"outage", "in_progress", adapters.HealthDegraded},
		{"warning", "investigating", adapters.HealthMajor},
		{"maintenance", "scheduled", adapters.HealthMaintenance},
		{"other", "identified", adapters.HealthOK},
		{"mystery", "investigating", adapters.HealthDegraded},
		{"mystery", "scheduled", adapters.HealthMaintenance},
	}
	for _, tc := range cases {
		inc := incident{IncidentType: tc.kind, IncidentState: tc.state}
		if got := incidentHealth(inc); got != tc.want {
			t.Errorf("incidentHealth(%q, %q) = %q, want %q", tc.kind, tc.state, got, tc.want)
		}
	}
}
