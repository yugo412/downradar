package aclclouds

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func serve(t *testing.T, body []byte, status int, retryAfter string, seen *http.Request) (*ACLClouds, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = *r
		}
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return NewACLClouds(srv.Client()), srv.URL
}

func componentByID(list []adapters.ComponentStatus, id string) (adapters.ComponentStatus, bool) {
	for _, component := range list {
		if component.SourceID == id {
			return component, true
		}
	}
	return adapters.ComponentStatus{}, false
}

func incidentByID(list []adapters.Incident, id string) (adapters.Incident, bool) {
	for _, incident := range list {
		if incident.SourceID == id {
			return incident, true
		}
	}
	return adapters.Incident{}, false
}

func TestACLCloudsReadsTheStatusPage(t *testing.T) {
	var request http.Request
	adapter, base := serve(t, fixture(t, "status.json"), http.StatusOK, "", &request)
	page := base + "/en/status"

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "aclclouds", URL: page, Kind: KindACLClouds,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if request.URL.Path != "/api/public/status" {
		t.Errorf("request path = %q, want /api/public/status", request.URL.Path)
	}
	if got := request.Header.Get("Accept"); got != "application/json" {
		t.Errorf("Accept = %q, want application/json", got)
	}
	if request.Header.Get("User-Agent") == "" {
		t.Error("empty User-Agent")
	}
	if rep.PageID != pageID {
		t.Errorf("PageID = %q, want %q", rep.PageID, pageID)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
	wantUpdated := time.Date(2026, 12, 30, 23, 34, 11, 0, time.UTC)
	if !rep.SourceUpdatedAt.Equal(wantUpdated) {
		t.Errorf("SourceUpdatedAt = %v, want %v", rep.SourceUpdatedAt, wantUpdated)
	}
	if len(rep.Raw) == 0 {
		t.Error("Raw is empty")
	}

	// The page reports the fourteen top-level components; the child nodes under
	// a component are not separate rows there.
	if len(rep.Components) != 14 {
		t.Fatalf("components = %d, want 14", len(rep.Components))
	}
	groups := map[string]int{}
	for i, component := range rep.Components {
		groups[component.Group]++
		if component.Position != i+1 {
			t.Errorf("component %q position = %d, want %d", component.SourceID, component.Position, i+1)
		}
	}
	if groups["Services essentiels"] != 7 || groups["Infrastructure technique"] != 3 ||
		groups["Infrastructure d’hébergement"] != 4 {
		t.Errorf("groups = %v", groups)
	}

	site, ok := componentByID(rep.Components, "site")
	if !ok || site.Name != "Site ACLClouds" || site.Status != adapters.HealthOK ||
		site.Group != "Services essentiels" {
		t.Errorf("site component = %+v (found %v)", site, ok)
	}
	storage, ok := componentByID(rep.Components, "hypervisor-storage")
	if !ok || storage.Status != adapters.HealthDegraded ||
		storage.Group != "Infrastructure technique" {
		t.Errorf("hypervisor-storage = %+v (found %v)", storage, ok)
	}
	games, ok := componentByID(rep.Components, "games")
	if !ok || games.Status != adapters.HealthDegraded ||
		games.Group != "Infrastructure d’hébergement" || games.Position != 11 {
		t.Errorf("games = %+v (found %v)", games, ok)
	}
	if _, ok := componentByID(rep.Components, "storage-pve8"); ok {
		t.Error("storage-pve8 is a child node and should not be a component row")
	}

	if len(rep.Incidents) != 32 {
		t.Fatalf("incidents = %d, want 2 current plus 30 resolved", len(rep.Incidents))
	}
	for i := 1; i < len(rep.Incidents); i++ {
		if rep.Incidents[i].StartedAt.After(rep.Incidents[i-1].StartedAt) {
			t.Errorf("incidents are not newest first at %d: %v before %v",
				i, rep.Incidents[i-1].StartedAt, rep.Incidents[i].StartedAt)
		}
	}
	current, ok := incidentByID(rep.Incidents, "automatic-games")
	if !ok {
		t.Fatal("current incident automatic-games is missing")
	}
	wantStarted := time.Date(2026, 12, 30, 10, 25, 16, 0, time.UTC)
	if current.Name != "Serveurs de jeux" || current.Status != "degraded" ||
		current.Impact != "degraded" || !current.StartedAt.Equal(wantStarted) ||
		current.ResolvedAt != nil || current.URL != page {
		t.Errorf("current incident = %+v", current)
	}
	resolved, ok := incidentByID(rep.Incidents, "automatic-bots-resolved-20261230190206")
	if !ok {
		t.Fatal("resolved incident is missing")
	}
	wantResolved := time.Date(2026, 12, 30, 18, 2, 6, 0, time.UTC)
	if resolved.Status != "resolved" || resolved.Impact != "" ||
		resolved.ResolvedAt == nil || !resolved.ResolvedAt.Equal(wantResolved) {
		t.Errorf("resolved incident = %+v", resolved)
	}
}

func TestACLCloudsIncludeAndEndpointOverride(t *testing.T) {
	var request http.Request
	adapter, base := serve(t, fixture(t, "status.json"), http.StatusOK, "", &request)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      base + "/en/status",
		Endpoint: base + "/custom/status.json",
		Include:  []string{"Games"},
		Kind:     KindACLClouds,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if request.URL.Path != "/custom/status.json" {
		t.Errorf("request path = %q, want the absolute endpoint override", request.URL.Path)
	}
	if len(rep.Components) != 1 || rep.Components[0].SourceID != "games" ||
		rep.Components[0].Position != 11 {
		t.Errorf("included components = %+v", rep.Components)
	}
	// The overall state is the document's own, not the filtered subset's.
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
}

func TestACLCloudsHealthMapping(t *testing.T) {
	tests := map[string]adapters.Health{
		"operational":    adapters.HealthOK,
		"degraded":       adapters.HealthDegraded,
		"partial_outage": adapters.HealthPartial,
		"major_outage":   adapters.HealthMajor,
		"maintenance":    adapters.HealthMaintenance,
		"unknown":        adapters.HealthUnknown,
		"something_new":  adapters.HealthUnknown,
	}
	for raw, want := range tests {
		if got := healthOf(raw); got != want {
			t.Errorf("healthOf(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestACLCloudsMaintenanceAndFallbackOverall(t *testing.T) {
	body := []byte(`{
		"overall": "something_new",
		"updated_at": "not a time",
		"groups": [{"id": "g", "name": "Core", "components": [
			{"id": "a", "name": "Panel", "status": "operational"},
			{"id": "b", "name": "Site", "status": "degraded"}
		]}],
		"incidents": {"current": [], "resolved": []},
		"maintenances": [{
			"id": "maint-1",
			"title": "Maintenance réseau",
			"status": "scheduled",
			"in_progress": true,
			"starts_at": "2026-12-31T01:00:00+01:00",
			"ends_at": "2026-12-31T03:00:00+01:00",
			"translations": {"en": {"title": "Network maintenance", "message": "Planned work"}}
		}]
	}`)
	adapter, base := serve(t, body, http.StatusOK, "", nil)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: base + "/en/status", Kind: KindACLClouds,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded from the worst component when overall is unknown", rep.Global)
	}
	if !rep.SourceUpdatedAt.IsZero() {
		t.Errorf("SourceUpdatedAt = %v, want zero for an unparseable timestamp", rep.SourceUpdatedAt)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %d, want the maintenance row", len(rep.Incidents))
	}
	maint := rep.Incidents[0]
	if maint.SourceID != "maint-1" || maint.Name != "Network maintenance" ||
		maint.Status != "in_progress" || maint.Impact != "maintenance" {
		t.Errorf("maintenance = %+v", maint)
	}
	wantStart := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if !maint.StartedAt.Equal(wantStart) || maint.ResolvedAt != nil {
		t.Errorf("maintenance times = %v / %v", maint.StartedAt, maint.ResolvedAt)
	}
}

func TestACLCloudsErrors(t *testing.T) {
	adapter, base := serve(t, []byte(`not json`), http.StatusOK, "", nil)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: base}); err == nil {
		t.Error("invalid JSON should fail")
	}

	empty, emptyBase := serve(t, []byte(`{"overall":"unknown","groups":[]}`), http.StatusOK, "", nil)
	if _, err := empty.Fetch(context.Background(), adapters.Target{URL: emptyBase}); err == nil ||
		!strings.Contains(err.Error(), "lists no components") {
		t.Errorf("empty groups error = %v", err)
	}

	limited, limitedBase := serve(t, []byte(`{}`), http.StatusTooManyRequests, "17", nil)
	rep, err := limited.Fetch(context.Background(), adapters.Target{URL: limitedBase})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Errorf("429 error = %v", err)
	}
	if rep.HTTPStatus != http.StatusTooManyRequests || rep.RetryAfter != 17*time.Second {
		t.Errorf("429 report = %+v, want status 429 and 17s retry", rep)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "example.com/status"}); err == nil {
		t.Error("a target without scheme or host should fail")
	}
}
