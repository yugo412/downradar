package vocalstack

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

func serve(t *testing.T, body string, status int) *VocalStack {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &VocalStack{client: srv.Client(), url: srv.URL}
}

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func TestVocalStackFetchesTheRealFixture(t *testing.T) {
	adapter := serve(t, fixture(t, "vocalstack_status.json"), http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://status.vocalstack.com", Kind: KindVocalStack,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok: every system is operational", rep.Global)
	}
	if len(rep.Components) != 6 {
		t.Fatalf("components = %d, want the whole list", len(rep.Components))
	}

	byName := make(map[string]adapters.ComponentStatus, len(rep.Components))
	for _, component := range rep.Components {
		byName[component.Name] = component
	}
	for _, name := range []string{"API", "Live streams", "Links", "Search", "Dashboard", "Website"} {
		component, ok := byName[name]
		if !ok {
			t.Errorf("component %q is missing", name)
			continue
		}
		if component.Status != adapters.HealthOK {
			t.Errorf("%s = %q, want ok", name, component.Status)
		}
		if component.SourceID == "" || component.Position == 0 {
			t.Errorf("%s = %+v, want a source id and a position", name, component)
		}
	}
	if want := time.Date(2026, 11, 30, 6, 28, 0, 0, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %s, want %s", rep.SourceUpdatedAt, want)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none in the fixture", rep.Incidents)
	}
	if rep.PageID != "" {
		t.Errorf("PageID = %q, want empty: the page has no identity to pin", rep.PageID)
	}
}

func TestVocalStackUsesThePagesOwnStates(t *testing.T) {
	adapter := serve(t, `{
		"status":"outage",
		"checkedAt":"2026-11-30T06:28:00Z",
		"components":[
			{"id":"api","name":"API","status":"operational","since":null},
			{"id":"live","name":"Live streams","status":"degraded","since":"2026-11-30T05:00:00Z"},
			{"id":"links","name":"Links","status":"outage","since":"2026-11-30T05:10:00Z"},
			{"id":"search","name":"Search","status":"unknown"},
			{"id":"dashboard","name":"Dashboard","status":"maintenance"},
			{"name":"No id","status":"operational"}
		],
		"incidents":[
			{"component":"links","startedAt":"2026-11-30T05:10:00Z"},
			{"component":"live","startedAt":"2026-11-29T10:00:00Z","endedAt":"2026-11-29T10:30:00Z"},
			{"component":"api","startedAt":"not-a-time"}
		]
	}`, http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://status.vocalstack.com"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}

	want := map[string]adapters.Health{
		"API":          adapters.HealthOK,
		"Live streams": adapters.HealthDegraded,
		"Links":        adapters.HealthMajor,
		"Search":       adapters.HealthUnknown,
		"Dashboard":    adapters.HealthMaintenance,
		"No id":        adapters.HealthOK,
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for _, component := range rep.Components {
		if want[component.Name] != component.Status {
			t.Errorf("%s = %q, want %q", component.Name, component.Status, want[component.Name])
		}
	}

	// A state that started at a time carries it; one that is still healthy does
	// not need one.
	for _, component := range rep.Components {
		switch component.Name {
		case "Live streams":
			if want := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC); !component.ChangedAt.Equal(want) {
				t.Errorf("Live streams since = %s, want %s", component.ChangedAt, want)
			}
		case "API":
			if !component.ChangedAt.IsZero() {
				t.Errorf("API since = %s, want none", component.ChangedAt)
			}
		}
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %d, want the two with a readable start", len(rep.Incidents))
	}
	open := rep.Incidents[0]
	if open.Name != "Links" || open.Status != "investigating" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v, want Links investigating with no end", open)
	}
	if open.SourceID == "" {
		t.Error("the open incident has no source id")
	}
	closed := rep.Incidents[1]
	if closed.Name != "Live streams" || closed.Status != "resolved" || closed.ResolvedAt == nil {
		t.Errorf("closed incident = %+v, want Live streams resolved with an end", closed)
	}
}

func TestVocalStackFallsBackToTheWorstComponent(t *testing.T) {
	adapter := serve(t, `{
		"status":"unknown",
		"checkedAt":"2026-11-30T06:28:00Z",
		"components":[
			{"id":"one","name":"One","status":"operational"},
			{"id":"two","name":"Two","status":"outage"}
		],
		"incidents":[]
	}`, http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://status.vocalstack.com"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the worst component, major", rep.Global)
	}
}

func TestVocalStackReportsARefusedRequest(t *testing.T) {
	adapter := serve(t, `{"error":"unavailable"}`, http.StatusServiceUnavailable)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://status.vocalstack.com"})
	if err == nil {
		t.Fatal("Fetch succeeded on HTTP 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
}
