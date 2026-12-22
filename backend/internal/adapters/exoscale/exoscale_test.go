package exoscale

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

func serve(t *testing.T, page string) (*httptest.Server, *Exoscale, *atomic.Int32) {
	t.Helper()

	detail := fixture(t, "incident_canceled.html")
	var hits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/incidents/") {
			if r.URL.Path != "/incidents/245917" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(detail))
			return
		}
		hits.Add(1)
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		if !strings.Contains(r.Header.Get("Accept"), "text/html") {
			t.Errorf("Accept = %q, want html", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(strings.ReplaceAll(page, "https://exoscalestatus.com", srv.URL)))
	}))
	t.Cleanup(srv.Close)
	return srv, NewExoscale(srv.Client()), &hits
}

func TestExoscaleFetchZoneFromEndpoint(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "exoscale_status.html"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "CH-GVA-2",
		Kind:     KindExoscale,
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
	if rep.PageID != "exoscalestatus.com/CH-GVA-2" {
		t.Errorf("PageID = %q, want the zone identity", rep.PageID)
	}
	if len(rep.Components) != 13 {
		t.Fatalf("components = %d, want 13", len(rep.Components))
	}
	first := rep.Components[0]
	if first.SourceID != "10346" || first.Name != "API" || first.Group != "" || first.Position != 1 || first.Status != adapters.HealthOK {
		t.Errorf("first component = %+v", first)
	}
	var dedicated *adapters.ComponentStatus
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, c.Position, i+1)
		}
		if c.Name == "Dedicated Inference" {
			dedicated = &rep.Components[i]
		}
	}
	if dedicated == nil {
		t.Fatal("nested Concrete AI child missing")
	}
	if dedicated.Group != "Concrete AI" {
		t.Errorf("nested child group = %q, want Concrete AI", dedicated.Group)
	}
	if len(rep.Incidents) == 0 {
		t.Fatal("expected zone incidents from window.incidents")
	}
	for _, inc := range rep.Incidents {
		if inc.URL == "" || !strings.HasSuffix(inc.URL, "/incidents/"+inc.SourceID) {
			t.Errorf("incident URL = %q", inc.URL)
		}
	}
}

func TestExoscaleFetchGlobalRoot(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "exoscale_status.html"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "global",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.PageID != "exoscalestatus.com/global" {
		t.Errorf("PageID = %q, want the global identity", rep.PageID)
	}
	if len(rep.Components) != 3 {
		t.Fatalf("components = %d, want 3 global services", len(rep.Components))
	}
	want := []string{"DNS", "Portal", "Support Hotline"}
	for i, name := range want {
		if rep.Components[i].Name != name || rep.Components[i].Status != adapters.HealthOK {
			t.Errorf("component %d = %+v, want %s ok", i, rep.Components[i], name)
		}
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want the two phone system notices", rep.Incidents)
	}
	for _, inc := range rep.Incidents {
		if inc.Name == "" || inc.Impact != "maintenance" || inc.Status != "resolved" {
			t.Errorf("global incident = %+v", inc)
		}
	}
}

func TestExoscaleStatusMapping(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "exoscale_status_degraded.html"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "CH-GVA-2",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	if got := byID["10346"].Status; got != adapters.HealthMajor {
		t.Errorf("API status = %q, want major", got)
	}
	if got := byID["22200"].Status; got != adapters.HealthOK {
		t.Errorf("Block Storage status = %q, want ok", got)
	}
	if got := byID["10327"]; got.Status != adapters.HealthUnknown && got.Status != "" {
		// The zone row itself is not a component, only its children are.
		t.Errorf("zone row leaked into components: %+v", got)
	}
}

func TestExoscaleHealthFallback(t *testing.T) {
	cases := []struct {
		class, label string
		want         adapters.Health
	}{
		{"none", "Operational", adapters.HealthOK},
		{"minor", "Degraded Performance", adapters.HealthDegraded},
		{"major", "Major Outage", adapters.HealthMajor},
		{"scheduled", "Under maintenance", adapters.HealthMaintenance},
		{"", "Operational", adapters.HealthOK},
		{"", "Degraded Performance", adapters.HealthDegraded},
		{"", "Partial Outage", adapters.HealthPartial},
		{"", "Major Outage", adapters.HealthMajor},
		{"", "Under maintenance", adapters.HealthMaintenance},
		{"something", "Weird", adapters.HealthUnknown},
		{"", "", adapters.HealthUnknown},
	}
	for _, tc := range cases {
		if got := healthOf(tc.class, tc.label); got != tc.want {
			t.Errorf("healthOf(%q, %q) = %q, want %q", tc.class, tc.label, got, tc.want)
		}
	}
}

func TestExoscaleIncidentFields(t *testing.T) {
	root := "https://exoscalestatus.com"
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	ended := "2026-12-18T12:55:59"
	cases := []struct {
		name       string
		incident   statusPalIncident
		wantStatus string
		wantImpact string
		wantRes    bool
	}{
		{
			name: "resolved major",
			incident: statusPalIncident{
				ID: 257081, Title: "Object Storage Endpoint Connectivity Issues",
				StartsAt: "2026-11-24T04:06:25", EndsAt: &ended,
				IType: incidentType{Key: "major", Title: "Major outage", AffectsUptime: true},
			},
			wantStatus: "resolved", wantImpact: "major", wantRes: true,
		},
		{
			name: "upcoming maintenance",
			incident: statusPalIncident{
				ID: 260305, Title: "[Phone system] Emergency system upgrade",
				StartsAt: "2027-01-01T12:00:00",
				IType:    incidentType{Key: "scheduled", Title: "Scheduled maintenance", IsMaintenance: true},
			},
			wantStatus: "scheduled", wantImpact: "maintenance",
		},
		{
			name: "ongoing maintenance",
			incident: statusPalIncident{
				ID: 240482, Title: "SKS control plane components migration",
				StartsAt: "2026-07-02T09:00:00",
				IType:    incidentType{Key: "scheduled", Title: "Scheduled maintenance", IsMaintenance: true},
			},
			wantStatus: "in_progress", wantImpact: "maintenance",
		},
		{
			name: "open minor incident",
			incident: statusPalIncident{
				ID: 300001, Title: "API latency",
				StartsAt: "2026-12-22T08:00:00",
				IType:    incidentType{Key: "minor", Title: "Minor incident"},
			},
			wantStatus: "investigating", wantImpact: "degraded",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := incidentOf(tc.incident, root, now)
			if !ok {
				t.Fatal("incidentOf returned false")
			}
			if item.Status != tc.wantStatus || item.Impact != tc.wantImpact {
				t.Errorf("status/impact = %q/%q, want %q/%q", item.Status, item.Impact, tc.wantStatus, tc.wantImpact)
			}
			if (item.ResolvedAt != nil) != tc.wantRes {
				t.Errorf("ResolvedAt = %v, want resolved=%v", item.ResolvedAt, tc.wantRes)
			}
			if item.SourceID != "257081" && tc.incident.ID == 257081 {
				t.Errorf("SourceID = %q", item.SourceID)
			}
		})
	}
}

func TestExoscaleCanceledMaintenanceIsClosed(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "exoscale_status.html"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "AT-VIE-1",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	var inc *adapters.Incident
	for i := range rep.Incidents {
		if rep.Incidents[i].SourceID == "245917" {
			inc = &rep.Incidents[i]
		}
	}
	if inc == nil {
		t.Fatalf("incidents = %+v, want the 245917 maintenance naming AT-VIE-1", rep.Incidents)
	}
	if inc.Status != "canceled" || inc.ResolvedAt == nil {
		t.Errorf("incident = %+v, want canceled with the activity time", inc)
	}
	if want := time.Date(2026, 8, 20, 10, 1, 35, 0, time.UTC); inc.ResolvedAt != nil && !inc.ResolvedAt.Equal(want) {
		t.Errorf("ResolvedAt = %v, want %v", inc.ResolvedAt, want)
	}
	if inc.Impact != "maintenance" {
		t.Errorf("Impact = %q, want maintenance", inc.Impact)
	}
}

func TestExoscaleRegionFromURLAndEndpoint(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "exoscale_status.html"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=CH-DK-2"})
	if err != nil {
		t.Fatalf("Fetch from URL region: %v", err)
	}
	if rep.PageID != "exoscalestatus.com/CH-DK-2" {
		t.Errorf("PageID = %q, want region from URL query", rep.PageID)
	}
	if len(rep.Components) != 13 {
		t.Errorf("components = %d, want 13", len(rep.Components))
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=CH-DK-2",
		Endpoint: "DE-FRA-1",
	})
	if err != nil {
		t.Fatalf("Fetch from endpoint: %v", err)
	}
	if rep.PageID != "exoscalestatus.com/DE-FRA-1" {
		t.Errorf("PageID = %q, want endpoint to win over URL", rep.PageID)
	}
	if len(rep.Components) != 13 || rep.Components[0].SourceID != "10348" {
		t.Errorf("components = %+v, want DE-FRA-1's services when endpoint wins", rep.Components[:min(1, len(rep.Components))])
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/"})
	if err == nil || !strings.Contains(err.Error(), "zone") {
		t.Errorf("error = %v, want a clear missing-zone error", err)
	}
}

func TestExoscaleUnknownZoneFails(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "exoscale_status.html"))

	_, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "XX-NOWHERE-1",
	})
	if err == nil || !strings.Contains(err.Error(), "not on the status page") {
		t.Errorf("error = %v, want unknown zone", err)
	}
}

func TestExoscaleFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"non-200", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"not statuspal", http.StatusOK, "<html><body>hello</body></html>", "no StatusPal service list"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			rep, err := NewExoscale(srv.Client()).Fetch(context.Background(), adapters.Target{
				URL:      srv.URL + "/?region=CH-GVA-2",
				Endpoint: "CH-GVA-2",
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

func TestExoscaleRetryAfterOnRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)

	rep, err := NewExoscale(srv.Client()).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "CH-GVA-2",
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("error = %v, want HTTP 429", err)
	}
	if rep.HTTPStatus != http.StatusTooManyRequests {
		t.Errorf("HTTPStatus = %d, want 429", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}

func TestExoscaleSharedCache(t *testing.T) {
	srv, adapter, hits := serve(t, fixture(t, "exoscale_status.html"))

	var wg sync.WaitGroup
	for _, zone := range []string{"CH-GVA-2", "CH-DK-2", "DE-FRA-1", "DE-MUC-1", "AT-VIE-1", "AT-VIE-2"} {
		zone := zone
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: zone}); err != nil {
				t.Errorf("Fetch %s: %v", zone, err)
			}
		}()
	}
	wg.Wait()

	if got := hits.Load(); got != 1 {
		t.Errorf("page fetched %d times, want 1 shared download", got)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "CH-GVA-2"}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("page fetched %d times after cached fetch, want 1", got)
	}
}

func TestExoscaleCacheExpires(t *testing.T) {
	srv, _, hits := serve(t, fixture(t, "exoscale_status.html"))

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	adapter := newExoscale(srv.Client(), 60*time.Second, func() time.Time { return now })

	target := adapters.Target{URL: srv.URL + "/", Endpoint: "CH-GVA-2"}
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("page fetched %d times, want 2 after TTL expiry", got)
	}
}

func TestExoscaleHonoursInclude(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "exoscale_status.html"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "CH-GVA-2",
		Include:  []string{"  compute  "},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Compute" {
		t.Fatalf("components = %+v, want only Compute", rep.Components)
	}
	if rep.Components[0].Position != 3 {
		t.Errorf("Position = %d, want its API position 3", rep.Components[0].Position)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want the whole zone's worst", rep.Global)
	}
}
