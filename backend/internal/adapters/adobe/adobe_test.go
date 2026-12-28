package adobe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

type testServer struct {
	*httptest.Server
	registryHits *atomic.Int32
	eventsHits   *atomic.Int32
}

func serve(t *testing.T, registry, events string) (*testServer, *Adobe) {
	t.Helper()
	ts := &testServer{registryHits: &atomic.Int32{}, eventsHits: &atomic.Int32{}}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.URL.Path {
		case "/registry":
			ts.registryHits.Add(1)
			body = registry
		case "/events":
			ts.eventsHits.Add(1)
			body = events
		default:
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q, want application/json", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(ts.Close)
	adapter := newAdobe(ts.Client(), defaultEventTTL, registryCacheTTL, time.Now)
	adapter.registryURL = ts.URL + "/registry"
	adapter.eventsURL = ts.URL + "/events"
	return ts, adapter
}

func TestAdobeFetchHealthyCloud(t *testing.T) {
	ts, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_empty.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Endpoint: "creative_cloud",
		Kind:     KindAdobe,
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
	if rep.PageID != "status.adobe.com/cloud/creative_cloud" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if len(rep.Components) != 29 {
		t.Fatalf("components = %d, want the 29 Creative Cloud products", len(rep.Components))
	}
	byID := map[string]adapters.ComponentStatus{}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %s position = %d, want %d", c.Name, c.Position, i+1)
		}
		if c.Group != "Creative Cloud" {
			t.Errorf("component %s group = %q, want Creative Cloud", c.Name, c.Group)
		}
		if c.Name == "" || c.SourceID == "" {
			t.Errorf("component has empty field: %+v", c)
		}
		if c.Status != adapters.HealthOK {
			t.Errorf("component %s status = %q, want ok", c.Name, c.Status)
		}
		byID[c.SourceID] = c
	}
	if c := byID["503493"]; c.Name != "Photoshop" {
		t.Errorf("photoshop = %+v", c)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %d, want none", len(rep.Incidents))
	}
	if got := ts.registryHits.Load(); got != 1 {
		t.Errorf("registry hits = %d, want 1", got)
	}
	if got := ts.eventsHits.Load(); got != 1 {
		t.Errorf("events hits = %d, want 1", got)
	}
}

func TestAdobeFetchIncidentsAndMaintenance(t *testing.T) {
	_, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_active.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "creative_cloud"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial from the minor incident", rep.Global)
	}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	if got := byID["503487"].Status; got != adapters.HealthPartial {
		t.Errorf("Lightroom = %q, want partial", got)
	}
	if got := byID["503493"].Status; got != adapters.HealthPartial {
		t.Errorf("Photoshop = %q, want partial", got)
	}
	if got := byID["536716"].Status; got != adapters.HealthPartial {
		t.Errorf("Firefly = %q, want partial", got)
	}
	if got := byID["503501"].Status; got != adapters.HealthOK {
		t.Errorf("Adobe Fonts = %q, want ok", got)
	}

	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %d, want 1", len(rep.Incidents))
	}
	inc := rep.Incidents[0]
	if inc.SourceID != "adobe:202611180010" {
		t.Errorf("SourceID = %q", inc.SourceID)
	}
	if inc.Status != "investigating" || inc.Impact != "minor" {
		t.Errorf("status/impact = %q/%q, want investigating/minor", inc.Status, inc.Impact)
	}
	if inc.ResolvedAt != nil {
		t.Errorf("ResolvedAt = %v, want nil", inc.ResolvedAt)
	}
	if !strings.Contains(inc.Name, "Firefly and 2 more") || !strings.Contains(inc.Name, "opened a minor issue") {
		t.Errorf("Name = %q", inc.Name)
	}
	if inc.URL != "https://status.adobe.com/cloud/creative_cloud/202611180010" {
		t.Errorf("URL = %q", inc.URL)
	}
	if got := inc.StartedAt.Format(time.RFC3339); got != "2026-11-18T15:33:25Z" {
		t.Errorf("StartedAt = %s", got)
	}
}

func TestAdobeFetchMajorIncidentAndMaintenance(t *testing.T) {
	_, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_active.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "document_cloud"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if len(rep.Components) != 4 {
		t.Fatalf("components = %d, want 4", len(rep.Components))
	}
	for _, c := range rep.Components {
		want := adapters.HealthOK
		if c.SourceID == "512699" {
			want = adapters.HealthMajor
		}
		if c.Status != want {
			t.Errorf("%s status = %q, want %q", c.Name, c.Status, want)
		}
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want 2", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.SourceID != "adobe:202611230003" || inc.Impact != "major" || !strings.Contains(inc.Name, "Acrobat") {
		t.Errorf("major incident = %+v", inc)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{Endpoint: "cloud_services"})
	if err != nil {
		t.Fatalf("Fetch cloud_services: %v", err)
	}
	if rep.Global != adapters.HealthMaintenance {
		t.Errorf("Adobe Services Global = %q, want maintenance", rep.Global)
	}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	if got := byID["503474"].Status; got != adapters.HealthMaintenance {
		t.Errorf("Adobe Connect = %q, want maintenance", got)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("Adobe Services incidents = %d, want 1", len(rep.Incidents))
	}
	maint := rep.Incidents[0]
	if maint.SourceID != "adobe:CHG006728990" || maint.Status != "in_progress" || maint.Impact != "maintenance" {
		t.Errorf("maintenance = %+v", maint)
	}
	if !strings.Contains(maint.Name, "Adobe Connect") || !strings.Contains(maint.Name, "We’ve started a maintenance") {
		t.Errorf("maintenance name = %q", maint.Name)
	}
	if maint.ResolvedAt != nil {
		t.Errorf("maintenance ResolvedAt = %v, want nil", maint.ResolvedAt)
	}
}

func TestAdobeFetchResolvedIncidentAndCompletedMaintenance(t *testing.T) {
	_, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_resolved.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "document_cloud"})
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
	if inc.Status != "resolved" || inc.Impact != "minor" {
		t.Errorf("incident status/impact = %q/%q", inc.Status, inc.Impact)
	}
	if inc.ResolvedAt == nil || inc.ResolvedAt.Format(time.RFC3339) != "2026-12-23T12:22:00Z" {
		t.Errorf("ResolvedAt = %v", inc.ResolvedAt)
	}
	if got := inc.StartedAt.Format(time.RFC3339); got != "2026-12-14T12:00:00Z" {
		t.Errorf("StartedAt = %s", got)
	}
	if !strings.Contains(inc.Name, "Acrobat") || !strings.Contains(inc.Name, "We’ve closed a minor issue") {
		t.Errorf("incident name = %q", inc.Name)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{Endpoint: "creative_cloud"})
	if err != nil {
		t.Fatalf("Fetch creative_cloud: %v", err)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("creative incidents = %d, want 1", len(rep.Incidents))
	}
	maint := rep.Incidents[0]
	if maint.SourceID != "adobe:CHG006895761" || maint.Status != "canceled" {
		t.Errorf("maintenance = %+v", maint)
	}
	if maint.ResolvedAt == nil {
		t.Error("canceled maintenance has no resolved time")
	}
}

func TestAdobeFetchScheduledMaintenance(t *testing.T) {
	_, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_scheduled.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "creative_cloud"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok for a scheduled maintenance", rep.Global)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %d, want 1", len(rep.Incidents))
	}
	inc := rep.Incidents[0]
	if inc.Status != "scheduled" || inc.Impact != "maintenance" {
		t.Errorf("status/impact = %q/%q", inc.Status, inc.Impact)
	}
	if inc.ResolvedAt != nil {
		t.Errorf("ResolvedAt = %v, want nil", inc.ResolvedAt)
	}
	if inc.StartedAt.IsZero() {
		t.Error("scheduled maintenance has no start")
	}
}

func TestAdobeEndpointSelection(t *testing.T) {
	_, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_empty.json"))

	for _, target := range []adapters.Target{
		{Endpoint: "cx_enterprise"},
		{Endpoint: "experience_cloud"},
		{URL: "https://status.adobe.com/cloud/document_cloud"},
		{Endpoint: "creative_cloud", URL: "https://status.adobe.com/cloud/document_cloud"},
	} {
		rep, err := adapter.Fetch(context.Background(), target)
		if err != nil {
			t.Errorf("Fetch(%+v): %v", target, err)
			continue
		}
		switch {
		case target.Endpoint == "creative_cloud":
			if len(rep.Components) != 29 || rep.PageID != "status.adobe.com/cloud/creative_cloud" {
				t.Errorf("creative components/page = %d/%q", len(rep.Components), rep.PageID)
			}
		case target.Endpoint == "cx_enterprise" || target.Endpoint == "experience_cloud":
			if len(rep.Components) != 23 || rep.PageID != "status.adobe.com/cloud/cx_enterprise" {
				t.Errorf("cx components/page = %d/%q", len(rep.Components), rep.PageID)
			}
		default:
			if len(rep.Components) != 4 || rep.PageID != "status.adobe.com/cloud/document_cloud" {
				t.Errorf("document components/page = %d/%q", len(rep.Components), rep.PageID)
			}
		}
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://status.adobe.com/"}); err == nil ||
		!strings.Contains(err.Error(), "names no cloud") {
		t.Errorf("missing cloud error = %v", err)
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "not_a_cloud"}); err == nil ||
		!strings.Contains(err.Error(), "is not one of") {
		t.Errorf("unknown cloud error = %v", err)
	}
}

func TestAdobeIncludeFilterKeepsGlobal(t *testing.T) {
	_, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_active.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Endpoint: "creative_cloud",
		Include:  []string{"photoshop"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Photoshop" {
		t.Fatalf("components = %+v", rep.Components)
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial from the filtered-out components", rep.Global)
	}
}

func TestAdobeCloudRegistry(t *testing.T) {
	_, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_empty.json"))

	want := map[string]int{
		"creative_cloud":      29,
		"document_cloud":      4,
		"cx_enterprise":       23,
		"cloud_services":      15,
		"experience_platform": 5,
	}
	total := 0
	for endpoint, count := range want {
		rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: endpoint})
		if err != nil {
			t.Fatalf("Fetch %s: %v", endpoint, err)
		}
		if len(rep.Components) != count {
			t.Errorf("%s components = %d, want %d", endpoint, len(rep.Components), count)
		}
		total += len(rep.Components)
	}
	if total != 76 {
		t.Errorf("total components = %d, want 76", total)
	}
}

func TestAdobeErrorsAndRetryAfter(t *testing.T) {
	cases := []struct {
		name     string
		registry string
		events   string
		status   int
		want     string
	}{
		{"bad registry", "not json", fixture(t, "events_empty.json"), http.StatusOK, "decode the service registry"},
		{"bad events", fixture(t, "registry.json"), "not json", http.StatusOK, "decode the status events"},
		{"no products", `{"clouds":{"503459":{"id":"503459","name":"Creative Cloud","cloudProducts":[]}},"products":{}}`,
			fixture(t, "events_empty.json"), http.StatusOK, "lists no products"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, adapter := serve(t, tc.registry, tc.events)
			_, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "creative_cloud"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprint(w, `busy`)
	}))
	t.Cleanup(srv.Close)
	adapter := newAdobe(srv.Client(), time.Minute, time.Minute, time.Now)
	adapter.registryURL = srv.URL + "/registry"
	adapter.eventsURL = srv.URL + "/events"

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "creative_cloud"})
	if err == nil {
		t.Fatal("expected an error for 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}

func TestAdobeCacheSharesDownloads(t *testing.T) {
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	ts, adapter := serve(t, fixture(t, "registry.json"), fixture(t, "events_active.json"))
	adapter.now = func() time.Time { return now }

	for _, endpoint := range []string{"creative_cloud", "document_cloud", "cx_enterprise"} {
		if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: endpoint}); err != nil {
			t.Fatalf("Fetch %s: %v", endpoint, err)
		}
	}
	if got := ts.registryHits.Load(); got != 1 {
		t.Errorf("registry hits = %d, want 1", got)
	}
	if got := ts.eventsHits.Load(); got != 1 {
		t.Errorf("events hits = %d, want 1", got)
	}

	now = now.Add(2 * time.Minute)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "creative_cloud"}); err != nil {
		t.Fatalf("Fetch after event ttl: %v", err)
	}
	if got := ts.eventsHits.Load(); got != 2 {
		t.Errorf("events hits = %d, want 2 after ttl", got)
	}
	if got := ts.registryHits.Load(); got != 1 {
		t.Errorf("registry hits = %d, want 1 while registry ttl holds", got)
	}
}

func TestAdobeHealthMapping(t *testing.T) {
	cases := map[string]adapters.Health{
		"Major":       adapters.HealthMajor,
		"minor":       adapters.HealthPartial,
		" Potential ": adapters.HealthDegraded,
		"Trivial":     adapters.HealthOK,
		"":            adapters.HealthUnknown,
		"unknown":     adapters.HealthUnknown,
	}
	for raw, want := range cases {
		if got, ok := severityHealth[strings.ToLower(strings.TrimSpace(raw))]; ok != (want != adapters.HealthUnknown) || (ok && got != want) {
			t.Errorf("severityHealth[%q] = %q, %v; want %q", raw, got, ok, want)
		}
	}
}
