package shinory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func serve(t *testing.T, body string, status int, retryAfter string) *Shinory {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Shinory{client: srv.Client(), url: srv.URL}
}

func fixture(t *testing.T) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", "summary.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(body)
}

func TestShinoryReadsTheSummary(t *testing.T) {
	adapter := serve(t, fixture(t), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://status.shinory.ru", Kind: KindShinory,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major: one monitor is down", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true so removed monitors are cleared")
	}
	if want := time.Date(2026, 12, 16, 8, 4, 48, 237670367, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %s, want %s", rep.SourceUpdatedAt, want)
	}
	if len(rep.Components) != 5 {
		t.Fatalf("components = %d, want every monitor", len(rep.Components))
	}

	want := map[string]struct {
		name   string
		group  string
		status adapters.Health
	}{
		"m1": {"Shinory.ru", "Websites", adapters.HealthOK},
		"m2": {"Shinory Status", "Websites", adapters.HealthDegraded},
		"m3": {"ShinoryID API", "Websites", adapters.HealthMajor},
		"m4": {"CDN", "Infrastructure", adapters.HealthUnknown},
		"m5": {"Mail", "Infrastructure", adapters.HealthUnknown},
	}
	for _, component := range rep.Components {
		expected, ok := want[component.SourceID]
		if !ok {
			t.Errorf("unexpected component %q", component.SourceID)
			continue
		}
		if component.Name != expected.name || component.Group != expected.group ||
			component.Status != expected.status {
			t.Errorf("%s = %q/%q/%q, want %q/%q/%q", component.SourceID,
				component.Name, component.Group, component.Status,
				expected.name, expected.group, expected.status)
		}
		if component.Position == 0 {
			t.Errorf("%s has no position", component.SourceID)
		}
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %d, want the active and resolved ones, not the scheduled one", len(rep.Incidents))
	}
	byID := make(map[string]adapters.Incident, len(rep.Incidents))
	for _, incident := range rep.Incidents {
		byID[incident.SourceID] = incident
	}
	active, ok := byID["a1"]
	if !ok {
		t.Fatal("active incident a1 is missing")
	}
	if active.Name != "API errors" || active.Status != "investigating" ||
		active.Impact != "major" || !active.StartedAt.Equal(time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("active incident = %+v", active)
	}
	if active.URL != shinoryIncidentsURL {
		t.Errorf("active incident url = %q", active.URL)
	}
	resolved, ok := byID["a3"]
	if !ok {
		t.Fatal("resolved incident a3 is missing")
	}
	if resolved.ResolvedAt == nil ||
		!resolved.ResolvedAt.Equal(time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)) {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if _, ok := byID["a2"]; ok {
		t.Error("a scheduled maintenance is shown as an open incident")
	}
}

func TestShinoryFiltersIncludedMonitors(t *testing.T) {
	adapter := serve(t, fixture(t), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://status.shinory.ru", Kind: KindShinory,
		Include: []string{"Shinory Status"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].SourceID != "m2" {
		t.Errorf("components = %+v, want only the included monitor", rep.Components)
	}
}

func TestShinoryReportsAnApiError(t *testing.T) {
	adapter := serve(t, `{"error":"busy"}`, http.StatusServiceUnavailable, "120")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://status.shinory.ru", Kind: KindShinory,
	})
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
