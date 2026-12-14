package biznetgio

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

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, status, incidents, maintenance string) (*httptest.Server, *BiznetGio) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(status))
		case "/api/incidents":
			if incidents == "" {
				http.Error(w, "no history", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(incidents))
		case "/api/maintenance":
			if maintenance == "" {
				http.Error(w, "no maintenance", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(maintenance))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewBiznetGio(srv.Client())
}

func target(srv *httptest.Server, include ...string) adapters.Target {
	return adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: srv.URL + "/api/",
		Kind:     KindBiznetGio,
		Include:  include,
	}
}

func TestBiznetGioFetchRealFixture(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "biznetgio_status.json"),
		fixture(t, "biznetgio_incidents.json"),
		fixture(t, "biznetgio_maintenance.json"),
	)

	rep, err := adapter.Fetch(context.Background(), target(srv))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if rep.PageID != "https://status.biznetgio.com" {
		t.Errorf("PageID = %q, want the page url", rep.PageID)
	}
	if rep.SourceUpdatedAt.IsZero() {
		t.Error("SourceUpdatedAt is zero, so the page timestamp was not read")
	}

	if len(rep.Components) != 52 {
		t.Fatalf("components = %d, want the 52 services", len(rep.Components))
	}
	first := rep.Components[0]
	if first.Name != "Website Biznet Gio" || first.Group != "Global / Services" || first.Position != 1 {
		t.Errorf("first component = %+v", first)
	}

	byName := make(map[string]adapters.ComponentStatus, len(rep.Components))
	for _, c := range rep.Components {
		byName[c.Name] = c
	}
	if c := byName["NEO Lite"]; c.Group != "West Java / Compute" || c.Status != adapters.HealthMajor {
		t.Errorf("NEO Lite = %+v", c)
	}
	if c := byName["NEO GPU"]; c.Status != adapters.HealthOK {
		t.Errorf("NEO GPU = %+v, want ok", c)
	}

	// One open incident, one resolved and one upcoming maintenance.
	if len(rep.Incidents) != 3 {
		t.Fatalf("incidents = %+v, want three", rep.Incidents)
	}
	open := rep.Incidents[0]
	if open.SourceID != "185" || open.Name != "NEO Lite issue" {
		t.Errorf("open incident = %+v", open)
	}
	if open.Status != "investigating" || open.Impact != "major" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v, want investigating, major and unresolved", open)
	}
	if want := time.Date(2026, 12, 14, 2, 48, 0, 0, time.UTC); !open.StartedAt.Equal(want) {
		t.Errorf("open incident started = %v, want %v", open.StartedAt, want)
	}

	resolved := rep.Incidents[1]
	if resolved.Status != "resolved" || resolved.Impact != "" || resolved.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", resolved)
	}

	maintenance := rep.Incidents[2]
	if maintenance.SourceID != "maintenance-191" || maintenance.Status != "scheduled" || maintenance.Impact != "maintenance" {
		t.Errorf("maintenance = %+v", maintenance)
	}
	if want := time.Date(2029, 12, 31, 20, 0, 0, 0, time.UTC); !maintenance.StartedAt.Equal(want) {
		t.Errorf("maintenance started = %v, want %v", maintenance.StartedAt, want)
	}
}

func TestBiznetGioKeepsOnlyTheChosenComponents(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "biznetgio_status.json"),
		fixture(t, "biznetgio_incidents.json"),
		fixture(t, "biznetgio_maintenance.json"),
	)

	rep, err := adapter.Fetch(context.Background(), target(srv, "neo gpu"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "NEO GPU" {
		t.Errorf("components = %+v, want only NEO GPU", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the state the page reports", rep.Global)
	}
}

func TestBiznetGioFallsBackToTheStatusIncidents(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "biznetgio_status.json"),
		"",
		fixture(t, "biznetgio_maintenance.json"),
	)

	rep, err := adapter.Fetch(context.Background(), target(srv))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	// The four open incidents in status.json still arrive, plus the maintenance.
	if len(rep.Incidents) != 5 {
		t.Errorf("incidents = %d, want the four active ones and the maintenance", len(rep.Incidents))
	}
}

func TestBiznetGioRejectsPagesItCannotRead(t *testing.T) {
	cases := []struct {
		label  string
		status string
	}{
		{"not a status page", `{"hello":"world"}`},
		{"no services", `{"services":[]}`},
	}
	for _, tc := range cases {
		srv, adapter := serve(t, tc.status, "[]", "[]")
		if _, err := adapter.Fetch(context.Background(), target(srv)); err == nil {
			t.Errorf("%s: Fetch accepted a page it should not read", tc.label)
		}
	}
}
