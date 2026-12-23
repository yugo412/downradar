package contabo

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

func serve(t *testing.T, page, feed string) (*httptest.Server, *Contabo, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var pageHits, feedHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rss":
			feedHits.Add(1)
			if r.Header.Get("User-Agent") == "" {
				t.Error("empty User-Agent")
			}
			if feed == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(feed))
		case "/", "/index.php":
			pageHits.Add(1)
			if r.Header.Get("User-Agent") == "" {
				t.Error("empty User-Agent")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(page))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewContabo(srv.Client()), &pageHits, &feedHits
}

func componentMap(rep adapters.Report) map[string]adapters.ComponentStatus {
	out := make(map[string]adapters.ComponentStatus, len(rep.Components))
	for _, c := range rep.Components {
		out[c.SourceID] = c
	}
	return out
}

func incidentBySource(rep adapters.Report, source string) (adapters.Incident, bool) {
	for _, inc := range rep.Incidents {
		if inc.SourceID == source {
			return inc, true
		}
	}
	return adapters.Incident{}, false
}

func TestContaboFetchLiveEU(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "page.html"), fixture(t, "feed.xml"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "eu",
		Kind:     KindContabo,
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
	if rep.PageID != "contabo-status.com/eu" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if want := time.Date(2026, 12, 11, 12, 57, 58, 0, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %v, want %v", rep.SourceUpdatedAt, want)
	}

	if len(rep.Components) != 7 {
		t.Fatalf("components = %d, want 7: %+v", len(rep.Components), rep.Components)
	}
	wantHealth := map[string]adapters.Health{
		"cloud-vps":              adapters.HealthOK,
		"vds":                    adapters.HealthOK,
		"object-storage":         adapters.HealthDegraded,
		"auto-backup":            adapters.HealthDegraded,
		"web-hosting":            adapters.HealthOK,
		"customer-control-panel": adapters.HealthOK,
		"network":                adapters.HealthOK,
	}
	wantGroups := map[string]string{
		"cloud-vps": "Compute", "vds": "Compute", "object-storage": "Storage",
		"auto-backup": "Storage", "web-hosting": "Hosting",
		"customer-control-panel": "Management", "network": "Network",
	}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %s position = %d, want %d", c.SourceID, c.Position, i+1)
		}
		if c.Status != wantHealth[c.SourceID] {
			t.Errorf("component %s status = %q, want %q", c.SourceID, c.Status, wantHealth[c.SourceID])
		}
		if c.Group != wantGroups[c.SourceID] {
			t.Errorf("component %s group = %q, want %q", c.SourceID, c.Group, wantGroups[c.SourceID])
		}
		if c.Name == "" || strings.TrimSpace(c.Name) != c.Name {
			t.Errorf("component has bad name: %+v", c)
		}
	}

	if len(rep.Incidents) != 3 {
		t.Fatalf("incidents = %d, want 3: %+v", len(rep.Incidents), rep.Incidents)
	}
	if !strings.Contains(rep.Incidents[0].Name, "Security Advisory") {
		t.Errorf("first incident = %q, want advisory first by start time", rep.Incidents[0].Name)
	}
	storage, ok := incidentBySource(rep, "https://contabo-status.com/232")
	if !ok {
		t.Fatal("object storage incident missing")
	}
	if storage.Status != "investigating" || storage.ResolvedAt != nil {
		t.Errorf("storage incident = %+v", storage)
	}
	if storage.Impact != "EU" {
		t.Errorf("storage impact = %q, want EU", storage.Impact)
	}
	if want := time.Date(2026, 12, 7, 20, 38, 0, 0, time.UTC); !storage.StartedAt.Equal(want) {
		t.Errorf("storage started = %v, want %v (from the page timestamp)", storage.StartedAt, want)
	}
	if storage.URL != "https://contabo-status.com#232" {
		t.Errorf("storage URL = %q", storage.URL)
	}
	advisory, ok := incidentBySource(rep, "https://contabo-status.com/234")
	if !ok {
		t.Fatal("advisory incident missing")
	}
	if want := time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC); !advisory.StartedAt.Equal(want) {
		t.Errorf("advisory started = %v, want %v", advisory.StartedAt, want)
	}
	if advisory.Impact != "Global" {
		t.Errorf("advisory impact = %q, want Global", advisory.Impact)
	}
}

func TestContaboRegionsSelectTheirProducts(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "page.html"), fixture(t, "feed.xml"))

	cases := []struct {
		region        string
		components    int
		incidents     int
		objectStorage bool
		webHosting    bool
	}{
		{"eu", 7, 3, true, true},
		{"us-central", 6, 3, true, false},
		{"us-east", 5, 2, false, false},
		{"us-west", 5, 2, false, false},
		{"sin", 6, 3, true, false},
		{"uk", 5, 2, false, false},
		{"aus", 5, 2, false, false},
		{"jpn", 5, 2, false, false},
		{"ind", 5, 2, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.region, func(t *testing.T) {
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: tc.region})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.Global != adapters.HealthDegraded {
				t.Errorf("Global = %q, want degraded", rep.Global)
			}
			if len(rep.Components) != tc.components {
				t.Errorf("components = %d, want %d", len(rep.Components), tc.components)
			}
			if len(rep.Incidents) != tc.incidents {
				t.Errorf("incidents = %d, want %d", len(rep.Incidents), tc.incidents)
			}
			components := componentMap(rep)
			if _, ok := components["object-storage"]; ok != tc.objectStorage {
				t.Errorf("object-storage present = %v, want %v", ok, tc.objectStorage)
			}
			if _, ok := components["web-hosting"]; ok != tc.webHosting {
				t.Errorf("web-hosting present = %v, want %v", ok, tc.webHosting)
			}
			if backup := components["auto-backup"].Status; backup != adapters.HealthDegraded {
				t.Errorf("auto-backup = %q, want degraded", backup)
			}
			if rep.PageID != "contabo-status.com/"+tc.region {
				t.Errorf("PageID = %q", rep.PageID)
			}
		})
	}
}

func TestContaboRegionSelection(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "page.html"), fixture(t, "feed.xml"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=eu#sin",
		Endpoint: "Singapore",
	})
	if err != nil {
		t.Fatalf("Fetch with endpoint: %v", err)
	}
	if rep.PageID != "contabo-status.com/sin" {
		t.Errorf("PageID = %q, want endpoint to win", rep.PageID)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=us-central"})
	if err != nil {
		t.Fatalf("Fetch with query: %v", err)
	}
	if rep.PageID != "contabo-status.com/us-central" {
		t.Errorf("PageID = %q, want us-central from query", rep.PageID)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/#new-york"})
	if err != nil {
		t.Fatalf("Fetch with fragment: %v", err)
	}
	if rep.PageID != "contabo-status.com/us-east" {
		t.Errorf("PageID = %q, want us-east from fragment", rep.PageID)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/"})
	if err == nil || !strings.Contains(err.Error(), "names no region") {
		t.Errorf("error = %v, want missing region", err)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "mars-1"})
	if err == nil || !strings.Contains(err.Error(), "is not a Contabo region") {
		t.Errorf("error = %v, want unknown region", err)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: "://bad", Endpoint: "eu"})
	if err == nil || !strings.Contains(err.Error(), "parse target url") {
		t.Errorf("error = %v, want bad url", err)
	}
}

func syntheticPage(sections string) string {
	return `<!DOCTYPE html><html><head><title>Contabo Server Status</title></head><body>` +
		sections + `</body></html>`
}

func TestContaboMaintenanceAndResolvedEntries(t *testing.T) {
	page := syntheticPage(`
<div id="tab_area_interruption" class="tab_area"><p>No Interruptions</p></div>
<div id="tab_area_running" class="tab_area">
	<div class="content_inner_head">03.01.2026 09:00 am (UTC+1)&nbsp;Emergency maintenance on host system 5</div>
	<div class="content_inner_body">All VPS on the host system will not be reachable during the maintenance.</div>
</div>
<div id="tab_area_scheduled" class="tab_area">
	<div class="content_inner_head">04.01.2026 09:00 am (UTC+1)&nbsp;Scheduled maintenance for Webspace</div>
	<div class="content_inner_body">All Webspace packages on the host system will be unavailable.</div>
</div>
<div id="tab_area_finished" class="tab_area">
	<div class="content_inner_head">01.01.2026 09:00 am (UTC+1)&nbsp;All VPS on host system 9</div>
	<div class="content_inner_body">An urgent maintenance was completed on the host system.</div>
</div>`)
	srv, adapter, _, _ := serve(t, page, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "eu"})
	if err != nil {
		t.Fatalf("Fetch EU: %v", err)
	}
	if rep.Global != adapters.HealthMaintenance {
		t.Errorf("EU Global = %q, want maintenance", rep.Global)
	}
	components := componentMap(rep)
	if components["cloud-vps"].Status != adapters.HealthMaintenance {
		t.Errorf("cloud-vps = %q, want maintenance", components["cloud-vps"].Status)
	}
	if components["web-hosting"].Status != adapters.HealthMaintenance {
		t.Errorf("web-hosting = %q, want maintenance", components["web-hosting"].Status)
	}
	if components["vds"].Status != adapters.HealthOK {
		t.Errorf("vds = %q, want ok", components["vds"].Status)
	}
	if len(rep.Incidents) != 3 {
		t.Fatalf("EU incidents = %d, want 3: %+v", len(rep.Incidents), rep.Incidents)
	}
	byName := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		byName[inc.Name] = inc
	}
	running := byName["Emergency maintenance on host system 5"]
	if running.Status != "in_progress" || running.ResolvedAt != nil {
		t.Errorf("running incident = %+v", running)
	}
	if want := time.Date(2026, 1, 3, 8, 0, 0, 0, time.UTC); !running.StartedAt.Equal(want) {
		t.Errorf("running started = %v, want %v", running.StartedAt, want)
	}
	scheduled := byName["Scheduled maintenance for Webspace"]
	if scheduled.Status != "scheduled" || scheduled.ResolvedAt != nil {
		t.Errorf("scheduled incident = %+v", scheduled)
	}
	finished := byName["All VPS on host system 9"]
	if finished.Status != "resolved" || finished.ResolvedAt == nil {
		t.Errorf("finished incident = %+v, want resolved", finished)
	}
	if want := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC); finished.ResolvedAt == nil || !finished.ResolvedAt.Equal(want) {
		t.Errorf("finished resolved = %v, want %v", finished.ResolvedAt, want)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "us-east"})
	if err != nil {
		t.Fatalf("Fetch US East: %v", err)
	}
	if rep.Global != adapters.HealthMaintenance {
		t.Errorf("US East Global = %q, want maintenance from VPS only", rep.Global)
	}
	if len(rep.Incidents) != 2 {
		t.Errorf("US East incidents = %d, want 2 (web hosting skipped): %+v", len(rep.Incidents), rep.Incidents)
	}
	if _, ok := componentMap(rep)["web-hosting"]; ok {
		t.Error("US East lists web-hosting, which is not offered there")
	}
}

func TestContaboStatusMapping(t *testing.T) {
	cases := []struct {
		name string
		item entry
		want adapters.Health
	}{
		{"advisory", entry{section: "interruptions", title: "Security Advisory: PHP vulnerability", body: "Mitigation recommended."}, adapters.HealthOK},
		{"degraded", entry{section: "interruptions", title: "Object Storage – Performance degradation (global)", body: "Slower responses."}, adapters.HealthDegraded},
		{"disruption", entry{section: "interruptions", title: "Object Storage (Singapore region) – Service Disruption", body: "Customers may see errors."}, adapters.HealthMajor},
		{"partial", entry{section: "interruptions", title: "Partially degraded network in the EU region", body: "Some links are degraded."}, adapters.HealthPartial},
		{"reboot", entry{section: "interruptions", title: "VDS reboots due to critical security vulnerability patches", body: "The physical hosts must be rebooted."}, adapters.HealthMajor},
		{"issue", entry{section: "interruptions", title: "Network Connectivity Issues - US Central DC", body: "We are investigating."}, adapters.HealthDegraded},
		{"running", entry{section: "running", title: "Emergency maintenance", body: "VPS will be rebooted."}, adapters.HealthMaintenance},
		{"scheduled", entry{section: "scheduled", title: "Scheduled maintenance", body: "Webspace will be unavailable."}, adapters.HealthMaintenance},
		{"finished", entry{section: "finished", title: "Finished maintenance", body: "Work completed."}, adapters.HealthOK},
		{"solved update", entry{section: "interruptions", title: "Limited functionality", body: "[UPDATE 17.01.2023 09:03 pm (UTC+1)] The issue with the limited servers' functionality has been solved. All operations are smoothly available."}, adapters.HealthOK},
		{"fix mentioned is not a resolution", entry{section: "interruptions", title: "Security Advisory: PHP vulnerability", body: "Mitigation recommended. The vulnerability was fixed on 8 December 2026."}, adapters.HealthOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := healthOf(tc.item); got != tc.want {
				t.Errorf("healthOf(%+v) = %q, want %q", tc.item, got, tc.want)
			}
		})
	}
}

func TestContaboResolvedNeedsAnUpdateOrFinishedSection(t *testing.T) {
	cases := []struct {
		name string
		item entry
		want bool
	}{
		{
			name: "finished section",
			item: entry{section: "finished", body: "Work completed."},
			want: true,
		},
		{
			name: "status line",
			item: entry{section: "interruptions", body: "Customers may see errors.\nStatus: Resolved"},
			want: true,
		},
		{
			name: "update says solved",
			item: entry{section: "interruptions", body: "[UPDATE 17.01.2023 09:03 pm (UTC+1)] The issue has been solved."},
			want: true,
		},
		{
			name: "a fix mentioned in an advisory is not a resolution",
			item: entry{section: "interruptions", body: "Mitigation recommended. A separate vulnerability was fixed on 8 December 2026."},
			want: false,
		},
		{
			name: "regions are restored but the notice stays open",
			item: entry{section: "interruptions", body: "Region status: EU: degraded · US: degraded · SIN: degraded\nWe will update this notice as individual regions are restored."},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isResolved(tc.item); got != tc.want {
				t.Errorf("isResolved(%+v) = %v, want %v", tc.item.body, got, tc.want)
			}
		})
	}
}

func TestContaboParsesFeedCategories(t *testing.T) {
	feed := `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <updated>2026-12-23T02:00:00+01:00</updated>
  <entry>
    <title>Scheduled Maintenances: All VPS on host system 3312</title>
    <link rel="alternate" href="https://contabo-status.com#1066" />
    <id>https://contabo-status.com/1066</id>
    <updated>2026-12-23T03:00:00+01:00</updated>
    <category term="Scheduled Maintenances"></category>
    <summary type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml"><div><b>Description</b><p>The VPS will be unavailable.</p></div></div></summary>
  </entry>
  <entry>
    <title>Finished Maintenances: All VPS on host system 1655</title>
    <link rel="alternate" href="https://contabo-status.com#1000" />
    <id>https://contabo-status.com/1000</id>
    <updated>2026-12-22T03:00:00+01:00</updated>
    <category term="Finished Maintenances"></category>
    <summary type="xhtml"><div xmlns="http://www.w3.org/1999/xhtml"><div><b>Description</b><p>Work finished.</p></div></div></summary>
  </entry>
</feed>`
	entries, updated, err := parseFeed([]byte(feed))
	if err != nil {
		t.Fatalf("parseFeed: %v", err)
	}
	if want := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC); !updated.Equal(want) {
		t.Errorf("updated = %v, want %v", updated, want)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if entries[0].title != "All VPS on host system 3312" || entries[0].section != "scheduled" {
		t.Errorf("scheduled entry = %+v", entries[0])
	}
	if entries[0].sourceID != "https://contabo-status.com/1066" || entries[0].link != "https://contabo-status.com#1066" || entries[0].id != "1066" {
		t.Errorf("scheduled entry links = %+v", entries[0])
	}
	if entries[1].title != "All VPS on host system 1655" || entries[1].section != "finished" {
		t.Errorf("finished entry = %+v", entries[1])
	}
	if !isResolved(entries[1]) {
		t.Error("finished feed entry is not resolved")
	}
}

func TestContaboRegionStatusLineAndProductScope(t *testing.T) {
	page := syntheticPage(`
<div id="tab_area_interruption" class="tab_area">
	<div id="900" class="content_inner_head">07.12.2026 09:38 pm (UTC+1)&nbsp;Object Storage – Performance degradation (global)</div>
	<div class="content_inner_body">Slower response times.<br />
Region status: EU: degraded · US: degraded · SIN: degraded<br />
We will update this notice as individual regions are restored and mark them as OK</div>
</div>`)
	srv, adapter, _, _ := serve(t, page, "")

	eu, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "eu"})
	if err != nil {
		t.Fatalf("Fetch EU: %v", err)
	}
	if eu.Global != adapters.HealthDegraded || componentMap(eu)["object-storage"].Status != adapters.HealthDegraded {
		t.Errorf("EU status = %q, object-storage = %q", eu.Global, componentMap(eu)["object-storage"].Status)
	}
	if len(eu.Incidents) != 1 {
		t.Errorf("EU incidents = %+v, want 1", eu.Incidents)
	}

	usCentral, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "us-central"})
	if err != nil {
		t.Fatalf("Fetch US Central: %v", err)
	}
	if usCentral.Global != adapters.HealthDegraded {
		t.Errorf("US Central Global = %q, want degraded", usCentral.Global)
	}

	usEast, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "us-east"})
	if err != nil {
		t.Fatalf("Fetch US East: %v", err)
	}
	if usEast.Global != adapters.HealthOK {
		t.Errorf("US East Global = %q, want ok (no object storage there)", usEast.Global)
	}
	if len(usEast.Incidents) != 0 {
		t.Errorf("US East incidents = %+v, want none", usEast.Incidents)
	}

	uk, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "uk"})
	if err != nil {
		t.Fatalf("Fetch UK: %v", err)
	}
	if uk.Global != adapters.HealthOK || len(uk.Incidents) != 0 {
		t.Errorf("UK status = %q incidents = %+v, want clean", uk.Global, uk.Incidents)
	}
}

func TestContaboAdvisoryLeavesStatusOK(t *testing.T) {
	page := syntheticPage(`
<div id="tab_area_interruption" class="tab_area">
	<div id="901" class="content_inner_head">05.01.2026 09:00 am (UTC+1)&nbsp;Security Advisory: PHP vulnerability</div>
	<div class="content_inner_body">Mitigation recommended.</div>
</div>`)
	srv, adapter, _, _ := serve(t, page, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "eu"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want 1", rep.Incidents)
	}
	if rep.Incidents[0].Status != "investigating" || rep.Incidents[0].ResolvedAt != nil {
		t.Errorf("advisory incident = %+v", rep.Incidents[0])
	}
}

func TestContaboLocationScope(t *testing.T) {
	cases := []struct {
		name      string
		item      entry
		locations []string
		products  []string
		global    bool
	}{
		{
			name:      "title region",
			item:      entry{title: "Object Storage (EU region) – Service Disruption"},
			locations: []string{"eu"},
			products:  []string{"object-storage"},
		},
		{
			name:      "auto backup region",
			item:      entry{title: "Issue with Auto Backup in the EU region"},
			locations: []string{"eu"},
			products:  []string{"auto-backup"},
		},
		{
			name:      "specific US DC",
			item:      entry{title: "Network Connectivity Issues - US Central DC"},
			locations: []string{"us-central"},
			products:  []string{"network"},
		},
		{
			name:      "singapore",
			item:      entry{title: "Object Storage (Singapore region) – Service Disruption"},
			locations: []string{"sin"},
			products:  []string{"object-storage"},
		},
		{
			name:     "unlocated is global",
			item:     entry{title: "VDS reboots due to critical security vulnerability patches"},
			products: []string{"vds"},
			global:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope := scopeOf(tc.item)
			if scope.global != tc.global {
				t.Errorf("global = %v, want %v", scope.global, tc.global)
			}
			if len(scope.locations) != len(tc.locations) {
				t.Errorf("locations = %v, want %v", scope.locations, tc.locations)
			}
			for _, key := range tc.locations {
				if !scope.locations[key] {
					t.Errorf("locations missing %s: %v", key, scope.locations)
				}
			}
			if len(scope.products) != len(tc.products) {
				t.Errorf("products = %v, want %v", scope.products, tc.products)
			}
			for _, key := range tc.products {
				if !scope.products[key] {
					t.Errorf("products missing %s: %v", key, scope.products)
				}
			}
		})
	}
}

func TestContaboStripsNormalClausesFromLocationText(t *testing.T) {
	locations := locationsIn("14.10.2026 Object Storage is functioning normally in EU and US, this incident now only affects the APAC region Object Storage. Additionally, customers in Sydney might experience slower data transfer speeds.")
	if len(locations) != 2 || !locations["sin"] || !locations["aus"] {
		t.Errorf("locations = %v, want sin and aus only", locations)
	}
}

func TestContaboSharedCache(t *testing.T) {
	srv, adapter, pageHits, feedHits := serve(t, fixture(t, "page.html"), fixture(t, "feed.xml"))

	var wg sync.WaitGroup
	for _, name := range []string{"eu", "us-central", "us-east", "us-west", "sin", "uk", "aus", "jpn", "ind"} {
		name := name
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: name}); err != nil {
				t.Errorf("Fetch %s: %v", name, err)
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
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "eu"}); err != nil {
		t.Fatalf("cached Fetch: %v", err)
	}
	if got := pageHits.Load(); got != 1 {
		t.Errorf("page fetched %d times after cached fetch, want 1", got)
	}
}

func TestContaboCacheExpires(t *testing.T) {
	srv, _, pageHits, _ := serve(t, fixture(t, "page.html"), fixture(t, "feed.xml"))

	now := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	adapter := newContabo(srv.Client(), 60*time.Second, func() time.Time { return now })
	target := adapters.Target{URL: srv.URL + "/", Endpoint: "eu"}
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := pageHits.Load(); got != 2 {
		t.Errorf("page fetched %d times, want 2 after TTL expiry", got)
	}
}

func TestContaboFeedFailureFallsBackToPage(t *testing.T) {
	for _, name := range []string{"missing", "malformed"} {
		t.Run(name, func(t *testing.T) {
			feed := ""
			if name == "malformed" {
				feed = "this is not xml"
			}
			srv, adapter, _, _ := serve(t, fixture(t, "page.html"), feed)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "eu"})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.Global != adapters.HealthDegraded {
				t.Errorf("Global = %q, want degraded", rep.Global)
			}
			if len(rep.Incidents) != 3 {
				t.Fatalf("incidents = %d, want 3 from the page: %+v", len(rep.Incidents), rep.Incidents)
			}
			storage, ok := incidentBySource(rep, srv.URL+"/232")
			if !ok {
				t.Fatalf("page source incident missing: %+v", rep.Incidents)
			}
			if want := time.Date(2026, 12, 7, 20, 38, 0, 0, time.UTC); !storage.StartedAt.Equal(want) {
				t.Errorf("storage started = %v, want %v", storage.StartedAt, want)
			}
		})
	}
}

func TestContaboFailures(t *testing.T) {
	t.Run("non-200", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		adapter := NewContabo(srv.Client())
		rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "eu"})
		if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
			t.Fatalf("error = %v, want HTTP 429", err)
		}
		if rep.HTTPStatus != http.StatusTooManyRequests || rep.RetryAfter != 30*time.Second {
			t.Errorf("report status/retry = %d/%v", rep.HTTPStatus, rep.RetryAfter)
		}
	})

	t.Run("wrong page", func(t *testing.T) {
		srv, adapter, _, _ := serve(t, `<html><body>not here</body></html>`, "")
		_, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "eu"})
		if err == nil || !strings.Contains(err.Error(), "not the Contabo status page") {
			t.Errorf("error = %v, want wrong page", err)
		}
	})
}

func TestContaboIncludeFiltersComponents(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "page.html"), fixture(t, "feed.xml"))
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "eu",
		Include:  []string{"object storage"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Object Storage" {
		t.Errorf("components = %+v, want only Object Storage", rep.Components)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded from all components", rep.Global)
	}
}
