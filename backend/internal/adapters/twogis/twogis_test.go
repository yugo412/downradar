package twogis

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

func serve(t *testing.T, body string, status int) *TwoGIS {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &TwoGIS{client: srv.Client(), url: srv.URL}
}

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func TestTwoGISFetchesTheRealFixture(t *testing.T) {
	adapter := serve(t, fixture(t, "twogis_status.json"), http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://platform.2gis.ru/status", Kind: KindTwoGIS,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok: every service is stable", rep.Global)
	}
	if len(rep.Components) != 16 {
		t.Fatalf("components = %d, want the whole list", len(rep.Components))
	}

	byCode := make(map[string]adapters.ComponentStatus, len(rep.Components))
	for _, component := range rep.Components {
		byCode[component.SourceID] = component
	}
	for code, want := range map[string]struct {
		name  string
		group string
	}{
		"tiles-api":           {"Map Tiles API", "Maps"},
		"geocoder-api":        {"Geocoder API", "Search"},
		"distance-matrix-api": {"Distance Matrix API", "Navigation"},
	} {
		component, ok := byCode[code]
		if !ok {
			t.Errorf("component %q is missing", code)
			continue
		}
		if component.Name != want.name || component.Group != want.group {
			t.Errorf("%s = %q/%q, want %q/%q", code, component.Name, component.Group, want.name, want.group)
		}
		if component.Status != adapters.HealthOK {
			t.Errorf("%s = %q, want ok", code, component.Status)
		}
		if component.Position == 0 {
			t.Errorf("%s has no position", code)
		}
	}
	if want := time.Date(2026, 11, 30, 6, 40, 0, 0, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %s, want %s", rep.SourceUpdatedAt, want)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none: the page has none", rep.Incidents)
	}
}

func TestTwoGISUsesTheLatestDayAndItsOwnNames(t *testing.T) {
	adapter := serve(t, `{
		"meta":{"code":200,"message":"ok"},
		"result":{
			"last_update":"2026-11-30T06:40:00Z",
			"services":[
				{"code":"tiles-api","days":[{"date":"2026-11-29","status":"stable"},{"date":"2026-11-30","status":"partially_unstable"}]},
				{"code":"routing-api","days":[{"date":"2026-11-30","status":"unstable"}]},
				{"code":"markers-api","days":[{"date":"2026-11-30","status":"unstable_and_partial"}]},
				{"code":"new-service-api","days":[{"date":"2026-11-30","status":"stable"}]},
				{"code":"empty-api","days":[]}
			]
		}
	}`, http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://platform.2gis.ru/status"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the worst service, major", rep.Global)
	}

	want := map[string]struct {
		status adapters.Health
		name   string
		group  string
	}{
		"tiles-api":       {adapters.HealthDegraded, "Map Tiles API", "Maps"},
		"routing-api":     {adapters.HealthMajor, "Routing API", "Navigation"},
		"markers-api":     {adapters.HealthMajor, "Markers API", "Search"},
		"new-service-api": {adapters.HealthOK, "New Service API", ""},
		"empty-api":       {adapters.HealthUnknown, "Empty API", ""},
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for _, component := range rep.Components {
		w, ok := want[component.SourceID]
		if !ok {
			t.Errorf("unexpected component %q", component.SourceID)
			continue
		}
		if component.Status != w.status || component.Name != w.name || component.Group != w.group {
			t.Errorf("%s = %q/%q/%q, want %q/%q/%q", component.SourceID,
				component.Status, component.Name, component.Group,
				w.status, w.name, w.group)
		}
	}
}

func TestTwoGISReportsAnApiError(t *testing.T) {
	adapter := serve(t, `{"meta":{"code":500,"message":"internal"},"result":{}}`, http.StatusOK)

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://platform.2gis.ru/status"}); err == nil {
		t.Fatal("Fetch succeeded on an API error in the body")
	}
}

func TestTwoGISReportsARefusedRequest(t *testing.T) {
	adapter := serve(t, `{"error":"unavailable"}`, http.StatusServiceUnavailable)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://platform.2gis.ru/status"})
	if err == nil {
		t.Fatal("Fetch succeeded on HTTP 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
}
