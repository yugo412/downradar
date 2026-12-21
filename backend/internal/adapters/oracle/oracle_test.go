package oracle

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

func serve(t *testing.T, components, incidents string) (*httptest.Server, *Oracle, *atomic.Int32, *atomic.Int32) {
	t.Helper()

	var componentHits, incidentHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case componentsPath:
			componentHits.Add(1)
			if r.Header.Get("User-Agent") == "" {
				t.Error("empty User-Agent")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(components))
		case incidentsPath:
			incidentHits.Add(1)
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(incidents))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewOracle(srv.Client()), &componentHits, &incidentHits
}

func TestOracleFetchRegionFromEndpoint(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-tokyo-1",
		Endpoint: "ap-tokyo-1",
		Kind:     KindOracle,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.PageID != "ocistatus.oraclecloud.com/ap-tokyo-1" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 103 {
		t.Fatalf("components = %d, want 103", len(rep.Components))
	}
	first := rep.Components[0]
	if first.SourceID != "account-management-and-billing" ||
		first.Name != "Account Management and Billing" ||
		first.Group != "Cloud Services" ||
		first.Position != 1 ||
		first.Status != adapters.HealthOK {
		t.Errorf("first component = %+v", first)
	}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, c.Position, i+1)
		}
		if strings.TrimSpace(c.Name) != c.Name || strings.TrimSpace(c.Group) != c.Group {
			t.Errorf("component has outer spaces: %+v", c)
		}
	}
}

func TestOracleMulticloudRegionKeepsItsGroups(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=mc-ap-tokyo-1",
		Endpoint: "mc-ap-tokyo-1",
		Kind:     KindOracle,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.PageID != "ocistatus.oraclecloud.com/mc-ap-tokyo-1" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 18 {
		t.Fatalf("components = %d, want 18", len(rep.Components))
	}
	groups := map[string]int{}
	for _, c := range rep.Components {
		groups[c.Group]++
	}
	if groups["Oracle AI Database@Azure"] != 7 || groups["Oracle AI Database@Google Cloud"] != 6 || groups["Oracle AI Database@AWS"] != 5 {
		t.Errorf("groups = %v", groups)
	}
}

func TestOracleRegionFromURLAndEndpoint(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=ap-tokyo-1"})
	if err != nil {
		t.Fatalf("Fetch from URL region: %v", err)
	}
	if len(rep.Components) != 103 {
		t.Errorf("components = %d, want 103", len(rep.Components))
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-tokyo-1",
		Endpoint: "mc-ap-tokyo-1",
	})
	if err != nil {
		t.Fatalf("Fetch from endpoint: %v", err)
	}
	if rep.PageID != "ocistatus.oraclecloud.com/mc-ap-tokyo-1" {
		t.Errorf("PageID = %q, want endpoint to win over URL", rep.PageID)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/"})
	if err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("error = %v, want a clear missing-region error", err)
	}
}

func TestOracleUnknownRegionFails(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	_, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "xx-nowhere-1",
	})
	if err == nil || !strings.Contains(err.Error(), "not in the status document") {
		t.Errorf("error = %v, want unknown region", err)
	}
}

func TestOracleStatusMapping(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components_degraded.json"), fixture(t, "incidents.rss"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "test-region-1",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	want := map[string]adapters.Health{
		"Compute":         adapters.HealthOK,
		"Networking":      adapters.HealthOK,
		"Object Storage":  adapters.HealthDegraded,
		"Database":        adapters.HealthPartial,
		"Functions":       adapters.HealthPartial,
		"Load Balancing":  adapters.HealthMajor,
		"DNS":             adapters.HealthMajor,
		"Vault":           adapters.HealthUnknown,
		"Monitoring":      adapters.HealthMaintenance,
		"Mystery Service": adapters.HealthUnknown,
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for _, c := range rep.Components {
		if expected := want[c.Name]; c.Status != expected {
			t.Errorf("%s status = %q, want %q", c.Name, c.Status, expected)
		}
	}
	if rep.Components[9].Group != "Other" || rep.Components[9].Position != 10 {
		t.Errorf("last component = %+v", rep.Components[9])
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major (worst component)", rep.Global)
	}
}

func TestOracleHealthCaseInsensitive(t *testing.T) {
	cases := map[string]adapters.Health{
		"NormalPerformance":   adapters.HealthOK,
		"normalperformance":   adapters.HealthOK,
		"NORMAL":              adapters.HealthOK,
		"Informational":       adapters.HealthDegraded,
		"Service Disruption":  adapters.HealthPartial,
		"service_disruption":  adapters.HealthPartial,
		"ServiceDown":         adapters.HealthMajor,
		"Service Down":        adapters.HealthMajor,
		"ServiceNotAvailable": adapters.HealthUnknown,
		"Maintenance":         adapters.HealthMaintenance,
		"":                    adapters.HealthUnknown,
		"Whatever":            adapters.HealthUnknown,
	}
	for raw, expected := range cases {
		if got := healthOf(raw); got != expected {
			t.Errorf("healthOf(%q) = %q, want %q", raw, got, expected)
		}
	}
}

func TestOracleIncidentsMatchRegion(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "us-ashburn-1",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	byRef := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		byRef[inc.Name] = inc
	}
	ashburn, ok := byRef["Multiple services | US East (Ashburn) | fd17d8bc"]
	if !ok {
		t.Fatalf("Ashburn incident missing: %+v", rep.Incidents)
	}
	if ashburn.Status != "resolved" {
		t.Errorf("status = %q, want resolved", ashburn.Status)
	}
	if ashburn.ResolvedAt == nil {
		t.Fatal("ResolvedAt is nil for a resolved incident")
	}
	if want := time.Date(2026, 12, 2, 19, 30, 0, 0, time.UTC); !ashburn.ResolvedAt.Equal(want) {
		t.Errorf("ResolvedAt = %v, want %v", ashburn.ResolvedAt, want)
	}
	if want := time.Date(2026, 12, 1, 21, 31, 0, 0, time.UTC); !ashburn.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", ashburn.StartedAt, want)
	}
	if !strings.Contains(ashburn.URL, "https://ocistatus.oraclecloud.com/#/incidents/") {
		t.Errorf("URL = %q", ashburn.URL)
	}
	if _, ok := byRef["Networking | Multiple Regions | CN-6256486"]; !ok {
		t.Error("global incident missing for a region")
	}
	if _, ok := byRef["Oracle Cloud Network Infrastructure | Saudi Arabia West (Jeddah) | 2b39f072"]; ok {
		t.Error("another region's incident leaked into Ashburn")
	}
	if _, ok := byRef["Oracle Cloud Infrastructure Compute | Multiple Regions | 68cc9191"]; !ok {
		t.Error("global incident with no start time missing")
	}
}

func TestOracleIncidentsForTokyoExcludeOtherRegions(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "ap-tokyo-1",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	for _, inc := range rep.Incidents {
		if strings.Contains(inc.Name, "Ashburn") || strings.Contains(inc.Name, "Jeddah") {
			t.Errorf("regional incident leaked into Tokyo: %+v", inc)
		}
	}
	if len(rep.Incidents) == 0 {
		t.Error("expected global incidents for Tokyo")
	}
}

func TestOracleOpenIncidentIsNotResolved(t *testing.T) {
	feed := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel>
<item>
<title>Compute | Japan East (Tokyo) | abc12345</title>
<description>&lt;p&gt;&lt;small&gt;Dec&lt;var data-var='date'&gt;20&lt;/var&gt;&lt;var data-var='time'&gt;08:15&lt;/var&gt; UTC&lt;/small&gt;&lt;br&gt;&lt;strong&gt;Monitoring&lt;/strong&gt; - Engineers are monitoring recovery.&lt;br&gt;&lt;b&gt;Start Time &lt;/b&gt;: December 20, 2026 06:00 UTC&lt;/p&gt;</description>
<link>https://ocistatus.oraclecloud.com/#/incidents/ocid1.example</link>
<guid>ocid1.example</guid>
<pubDate>Sun, 20 Dec 2026 08:15:00 UTC</pubDate>
</item>
<item>
<title>Compute | Japan East (Tokyo) | def67890</title>
<description>&lt;p&gt;&lt;small&gt;Dec&lt;var data-var='date'&gt;21&lt;/var&gt;&lt;var data-var='time'&gt;09:00&lt;/var&gt; UTC&lt;/small&gt;&lt;br&gt;&lt;strong&gt;Investigating&lt;/strong&gt; - Still looking.&lt;br&gt;&lt;b&gt;Start Time &lt;/b&gt;: December 21, 2026 07:30 UTC&lt;/p&gt;</description>
<link>https://ocistatus.oraclecloud.com/#/incidents/ocid1.second</link>
<guid>ocid1.second</guid>
<pubDate>Mon, 21 Dec 2026 09:00:00 UTC</pubDate>
</item>
</channel></rss>`
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), feed)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "ap-tokyo-1"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want two", rep.Incidents)
	}
	monitoring, investigating := rep.Incidents[0], rep.Incidents[1]
	if monitoring.Status != "monitoring" || monitoring.ResolvedAt != nil {
		t.Errorf("monitoring incident = %+v", monitoring)
	}
	if want := time.Date(2026, 12, 20, 6, 0, 0, 0, time.UTC); !monitoring.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", monitoring.StartedAt, want)
	}
	if investigating.Status != "investigating" || investigating.ResolvedAt != nil {
		t.Errorf("investigating incident = %+v", investigating)
	}
}

func TestOracleIncidentResolvedByEndTime(t *testing.T) {
	feed := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel>
<item>
<title>Networking | US East (Ashburn) | zzz99999</title>
<description>&lt;p&gt;&lt;small&gt;Dec&lt;var data-var='date'&gt;02&lt;/var&gt;&lt;var data-var='time'&gt;21:06&lt;/var&gt; UTC&lt;/small&gt;&lt;br&gt;&lt;strong&gt;Identified&lt;/strong&gt; - Work continues.&lt;br&gt;&lt;b&gt;Start Time &lt;/b&gt;: December 01, 2026 21:31 UTC&lt;br&gt;&lt;b&gt;End Time &lt;/b&gt;: December 02, 2026 19:30 UTC&lt;/p&gt;</description>
<link>https://ocistatus.oraclecloud.com/#/incidents/ocid1.end</link>
<guid>ocid1.end</guid>
<pubDate>Wed, 02 Dec 2026 21:06:05 UTC</pubDate>
</item>
</channel></rss>`
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), feed)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "us-ashburn-1"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want one", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.Status != "resolved" || inc.ResolvedAt == nil {
		t.Fatalf("incident = %+v, want resolved with an end time", inc)
	}
	if want := time.Date(2026, 12, 2, 19, 30, 0, 0, time.UTC); !inc.ResolvedAt.Equal(want) {
		t.Errorf("ResolvedAt = %v, want %v", inc.ResolvedAt, want)
	}
}

func TestOracleSharedCache(t *testing.T) {
	srv, adapter, componentHits, incidentHits := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	var wg sync.WaitGroup
	for _, region := range []string{"ap-tokyo-1", "mc-ap-tokyo-1", "us-ashburn-1"} {
		region := region
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: region}); err != nil {
				t.Errorf("Fetch %s: %v", region, err)
			}
		}()
	}
	wg.Wait()

	if got := componentHits.Load(); got != 1 {
		t.Errorf("components fetched %d times, want 1 shared download", got)
	}
	if got := incidentHits.Load(); got != 1 {
		t.Errorf("incidents fetched %d times, want 1 shared download", got)
	}

	// A second fetch inside the TTL still uses the cache.
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "ap-tokyo-1"}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := componentHits.Load(); got != 1 {
		t.Errorf("components fetched %d times after cached fetch, want 1", got)
	}
}

func TestOracleCacheExpires(t *testing.T) {
	srv, _, componentHits, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	adapter := newOracle(srv.Client(), 60*time.Second, func() time.Time { return now })

	target := adapters.Target{URL: srv.URL + "/", Endpoint: "ap-tokyo-1"}
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := componentHits.Load(); got != 2 {
		t.Errorf("components fetched %d times, want 2 after TTL expiry", got)
	}
}

func TestOracleFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"non-200", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"non-json", http.StatusOK, "<html>not json</html>", "decode"},
		{"no regions", http.StatusOK, `{"realm":"OC1","regionHealthReports":[]}`, "not in the status document"},
		{"empty region", http.StatusOK, `{"realm":"OC1","regionHealthReports":[{"regionCanonicalName":"ap-tokyo-1","serviceHealthReports":[]}]}`, "lists no services"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			rep, err := NewOracle(srv.Client()).Fetch(context.Background(), adapters.Target{
				URL:      srv.URL + "/?region=ap-tokyo-1",
				Endpoint: "ap-tokyo-1",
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

func TestOracleIncidentFeedFailureKeepsComponents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case componentsPath:
			_, _ = w.Write([]byte(fixture(t, "components.json")))
		default:
			http.Error(w, "no feed", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)

	rep, err := NewOracle(srv.Client()).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "ap-tokyo-1",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none when the feed fails", rep.Incidents)
	}
	if len(rep.Components) != 103 || rep.Global != adapters.HealthOK {
		t.Errorf("components were lost with the feed: %d / %q", len(rep.Components), rep.Global)
	}
}

func TestOracleHonoursInclude(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "components.json"), fixture(t, "incidents.rss"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "ap-tokyo-1",
		Include:  []string{"console"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Console" {
		t.Fatalf("components = %+v, want only Console", rep.Components)
	}
	if rep.Components[0].Position != 2 {
		t.Errorf("Position = %d, want its API position 2", rep.Components[0].Position)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want the whole region's worst", rep.Global)
	}
}
