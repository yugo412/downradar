package meta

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

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, orgs, outages, history string, failIncidents bool) (*httptest.Server, *Meta) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/data/orgs.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(orgs))
		case strings.HasPrefix(r.URL.Path, "/data/outages/"):
			if failIncidents {
				http.Error(w, "no history", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/data/outages/marketing-api.json":
				_, _ = w.Write([]byte(outages))
			case "/data/outages/marketing-api.history.json":
				_, _ = w.Write([]byte(history))
			default:
				_, _ = w.Write([]byte("[]"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewMeta(srv.Client())
}

func target(srv *httptest.Server, product string, include ...string) adapters.Target {
	return adapters.Target{
		URL:      srv.URL + "/" + product,
		Endpoint: srv.URL + "/data/",
		Kind:     KindMeta,
		Include:  include,
	}
}

func TestMetaFetchRealFixture(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "meta_orgs.json"),
		fixture(t, "meta_outages.json"),
		fixture(t, "meta_history.json"),
		false,
	)

	rep, err := adapter.Fetch(context.Background(), target(srv, "marketing-api"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if rep.PageID != "metastatus.com/marketing-api" {
		t.Errorf("PageID = %q, want the product id", rep.PageID)
	}
	if rep.SourceUpdatedAt.IsZero() {
		t.Error("SourceUpdatedAt is zero, so the service timestamps were not read")
	}

	if len(rep.Components) != 2 {
		t.Fatalf("components = %+v, want the two services", rep.Components)
	}
	first := rep.Components[0]
	if first.Name != "Ads Creation and Editing API" || first.Status != adapters.HealthMajor || first.Position != 1 {
		t.Errorf("first component = %+v", first)
	}
	if second := rep.Components[1]; second.Name != "Ads Insights API" || second.Status != adapters.HealthMajor {
		t.Errorf("second component = %+v", second)
	}

	// Two active outages and three resolved ones.
	if len(rep.Incidents) != 5 {
		t.Fatalf("incidents = %d, want the two active and three historical", len(rep.Incidents))
	}

	byID := make(map[string]adapters.Incident, len(rep.Incidents))
	for _, item := range rep.Incidents {
		byID[item.SourceID] = item
	}
	active, ok := byID["1797228498236886"]
	if !ok {
		t.Fatalf("the active outage is missing: %+v", rep.Incidents)
	}
	if active.Name != "Ads Insights API" || active.Status != "investigating" || active.Impact != "major" {
		t.Errorf("active incident = %+v", active)
	}
	if active.ResolvedAt != nil {
		t.Errorf("active incident is resolved: %+v", active)
	}
	if want := time.Date(2026, 12, 14, 3, 50, 58, 0, time.UTC); !active.StartedAt.Equal(want) {
		t.Errorf("active incident started = %v, want %v", active.StartedAt, want)
	}

	resolved, ok := byID["1781279015589798"]
	if !ok {
		t.Fatalf("the historical outage is missing: %+v", rep.Incidents)
	}
	if resolved.Status != "resolved" || resolved.Impact != "partial" || resolved.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if resolved.Name != "Ads Creation and Editing API" {
		t.Errorf("resolved incident name = %q", resolved.Name)
	}
}

func TestMetaProductComesFromThePage(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "meta_orgs.json"),
		fixture(t, "meta_outages.json"),
		fixture(t, "meta_history.json"),
		false,
	)

	rep, err := adapter.Fetch(context.Background(), target(srv, "adsmanager"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.PageID != "metastatus.com/ads-manager" {
		t.Errorf("PageID = %q, want the mapped product id", rep.PageID)
	}
	if len(rep.Components) != 3 || rep.Components[0].Name != "Ads Creation and Editing" {
		t.Errorf("components = %+v, want the three Ads Manager services", rep.Components)
	}

	rep, err = adapter.Fetch(context.Background(), target(srv, "work-accounts"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.PageID != "metastatus.com/admin-center" {
		t.Errorf("PageID = %q, want admin-center", rep.PageID)
	}
	if len(rep.Components) != 4 {
		t.Errorf("components = %d, want the four admin center services", len(rep.Components))
	}
}

func TestMetaKeepsOnlyTheChosenComponents(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "meta_orgs.json"),
		fixture(t, "meta_outages.json"),
		fixture(t, "meta_history.json"),
		false,
	)

	rep, err := adapter.Fetch(context.Background(), target(srv, "marketing-api", "ads insights api"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Ads Insights API" {
		t.Errorf("components = %+v, want only Ads Insights API", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the worst of the product's services", rep.Global)
	}
}

func TestMetaFallsBackWhenTheIncidentsFail(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "meta_orgs.json"),
		fixture(t, "meta_outages.json"),
		fixture(t, "meta_history.json"),
		true,
	)

	rep, err := adapter.Fetch(context.Background(), target(srv, "marketing-api"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none when the files cannot be read", rep.Incidents)
	}
	if len(rep.Components) != 2 || rep.Global != adapters.HealthMajor {
		t.Errorf("the status was lost with the incidents: %+v", rep)
	}
}

func TestMetaRejectsPagesItCannotRead(t *testing.T) {
	srv, adapter := serve(t,
		fixture(t, "meta_orgs.json"),
		fixture(t, "meta_outages.json"),
		fixture(t, "meta_history.json"),
		false,
	)
	if _, err := adapter.Fetch(context.Background(), target(srv, "no-such-product")); err == nil {
		t.Error("Fetch accepted a product that is not in the overview")
	}

	srv, adapter = serve(t, `{}`, "[]", "[]", false)
	if _, err := adapter.Fetch(context.Background(), target(srv, "marketing-api")); err == nil {
		t.Error("Fetch accepted an overview that is not a list of products")
	}
}
