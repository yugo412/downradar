package google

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

// serveDashboards answers a page, its product catalog and its incident history
// from the same fixture directory, so one test can cover a whole dashboard.
func serveDashboards(t *testing.T, page string, catalog string, incidents string) (*Google, string) {
	t.Helper()

	pageBody := fixture(t, page)
	catalogBody := fixture(t, catalog)
	incidentsBody := fixture(t, incidents)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/", r.URL.Path == "/dashboard/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(pageBody))
		case r.URL.Path == "/products.json", r.URL.Path == "/dashboard/products.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(catalogBody))
		case r.URL.Path == "/incidents.json", r.URL.Path == "/dashboard/incidents.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(incidentsBody))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &Google{client: srv.Client()}, srv.URL
}

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

// A Search dashboard carries one cell per product, and its catalog names them.
func TestGoogleReadsTheSearchDashboard(t *testing.T) {
	adapter, base := serveDashboards(t, "search.html", "search-products.json", "092baed9-incidents.json")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base, Kind: KindGoogle})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if len(rep.Components) != 4 {
		t.Fatalf("components = %d, want the four products", len(rep.Components))
	}
	byName := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byName[c.Name] = c
	}
	for _, name := range []string{"Crawling", "Indexing", "Ranking", "Serving"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("product %q is missing", name)
		}
	}
	// A core update notice is informational rather than a fault, so the page as
	// a whole is fine.
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if byName["Crawling"].SourceID == "" || byName["Crawling"].Position == 0 {
		t.Errorf("Crawling = %+v, want an id and a position", byName["Crawling"])
	}

	if len(rep.Incidents) == 0 {
		t.Fatal("no incidents were read")
	}
	incident := rep.Incidents[0]
	if incident.SourceID != "AXrqxXXdtSjj3672ux7X" {
		t.Errorf("incident id = %q", incident.SourceID)
	}
	if incident.Impact != "informational" || incident.Status != "informational" {
		t.Errorf("incident = %+v, want an informational notice", incident)
	}
	if incident.ResolvedAt != nil {
		t.Errorf("incident resolved = %v, want nil: the update is still open", incident.ResolvedAt)
	}
	if want := time.Date(2026, 11, 24, 15, 2, 0, 0, time.UTC); !incident.StartedAt.Equal(want) {
		t.Errorf("started = %s, want %s", incident.StartedAt, want)
	}
	if incident.URL == "" {
		t.Error("the incident has no link to its notice")
	}
}

// A Workspace dashboard keeps its JSON under the dashboard's own path.
func TestGoogleReadsTheWorkspaceDashboard(t *testing.T) {
	adapter, base := serveDashboards(t, "workspace.html", "workspace-products.json", "4d697cc4-incidents.json")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base + "/dashboard/", Kind: KindGoogle})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 4 {
		t.Fatalf("components = %d, want the four rows of the fixture", len(rep.Components))
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Incidents) == 0 {
		t.Fatal("no incidents were read")
	}
	if rep.Incidents[0].ResolvedAt == nil {
		t.Errorf("incident = %+v, want a resolved one", rep.Incidents[0])
	}
	if rep.Incidents[0].Status != "resolved" {
		t.Errorf("status = %q, want resolved", rep.Incidents[0].Status)
	}
	if !strings.HasSuffix(rep.Incidents[0].URL, "/dashboard/incidents/"+rep.Incidents[0].SourceID) {
		t.Errorf("incident url = %q, want it beside the dashboard", rep.Incidents[0].URL)
	}
}

// A Cloud product has a cell per region, and the row's own state is the worst of
// them.
func TestGoogleTakesTheWorstRegionOfACloudProduct(t *testing.T) {
	page := `<!doctype html><html><body><table>
<tr><th>Products</th><th>Americas</th><th>Europe</th></tr>
<tr><th class="x__product" scope="row">Access Approval</th>
  <td><svg class="psd__status-icon psd__available" aria-label="Available status"></svg></td>
  <td><svg class="psd__status-icon psd__available" aria-label="Available status"></svg></td></tr>
<tr><th class="x__product" scope="row">Cloud Run</th>
  <td><svg class="psd__status-icon psd__available" aria-label="Available status"></svg></td>
  <td><svg class="psd__status-icon psd__outage" aria-label="Outage status"></svg></td></tr>
<tr><th class="x__product" scope="row">BigQuery</th>
  <td><svg class="psd__status-icon psd__disruption" aria-label="Disruption status"></svg></td>
  <td><svg class="psd__status-icon psd__available" aria-label="Available status"></svg></td></tr>
</table></body></html>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(page))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	adapter := &Google{client: srv.Client()}
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	want := map[string]adapters.Health{
		"Access Approval": adapters.HealthOK,
		"Cloud Run":       adapters.HealthMajor,
		"BigQuery":        adapters.HealthDegraded,
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for _, c := range rep.Components {
		if want[c.Name] != c.Status {
			t.Errorf("%s = %q, want %q", c.Name, c.Status, want[c.Name])
		}
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the worst product, major", rep.Global)
	}

	// Without a catalog the product still gets a stable id from its own name.
	if rep.Components[0].SourceID != "access-approval" {
		t.Errorf("source id = %q, want a slug of the name", rep.Components[0].SourceID)
	}
}

// The icon's class is read when the label is missing, so a page that drops the
// aria label still reports its states.
func TestGoogleReadsTheStateFromTheIconClass(t *testing.T) {
	page := `<table><tr><th class="x__product">Thing</th>
<td><svg class="psd__status-icon psd__warning"></svg></td></tr></table>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(page))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	rep, err := (&Google{client: srv.Client()}).Fetch(context.Background(), adapters.Target{URL: srv.URL})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Status != adapters.HealthPartial {
		t.Errorf("components = %+v, want one partially affected product", rep.Components)
	}
}

// A page with no matrix is a page this adapter cannot read, which is what keeps
// it from claiming a dashboard it does not understand.
func TestGoogleRefusesAPageWithNoMatrix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(`<html><body><p>Nothing here</p></body></html>`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	if _, err := (&Google{client: srv.Client()}).Fetch(context.Background(), adapters.Target{URL: srv.URL}); err == nil {
		t.Fatal("Fetch succeeded on a page with no product matrix")
	}
}

func TestGoogleReportsARefusedRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	rep, err := (&Google{client: srv.Client()}).Fetch(context.Background(), adapters.Target{URL: srv.URL})
	if err == nil {
		t.Fatal("Fetch succeeded on HTTP 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
}

func TestBesideFindsTheJsonNextToADashboard(t *testing.T) {
	cases := map[string]string{
		"https://status.search.google.com":             "https://status.search.google.com/incidents.json",
		"https://status.cloud.google.com/":             "https://status.cloud.google.com/incidents.json",
		"https://www.google.com/appsstatus/dashboard/": "https://www.google.com/appsstatus/dashboard/incidents.json",
		"https://www.google.com/appsstatus/dashboard":  "https://www.google.com/appsstatus/dashboard/incidents.json",
	}
	for in, want := range cases {
		if got := beside(in, "incidents.json"); got != want {
			t.Errorf("beside(%q) = %q, want %q", in, got, want)
		}
	}
}

// The Cloud fixture keeps the real matrix shape: a product header and a cell per
// region, which is what a product row looks like on that dashboard.
func TestGoogleReadsTheCloudFixture(t *testing.T) {
	adapter, base := serveDashboards(t, "cloud.html", "cloud-products.json", "31333994-incidents.json")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base, Kind: KindGoogle})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 3 {
		t.Fatalf("components = %d, want the three rows of the fixture", len(rep.Components))
	}
	byName := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byName[c.Name] = c
	}
	if _, ok := byName["Access Approval"]; !ok {
		t.Errorf("Access Approval is missing: %+v", rep.Components)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Incidents) == 0 {
		t.Fatal("no incidents were read")
	}
}

func TestGoogleNamesAnIncidentInOneLine(t *testing.T) {
	cases := map[string]string{
		"December 2026 core update": "December 2026 core update",
		"**Summary:** Mitigating elevated error rate with Google Workspace Studio web.\n**Description:** Mitigation work is underway.": "Mitigating elevated error rate with Google Workspace Studio web.",
		"Multiple services were experiencing issues in the europe-west2 region.":                                                       "Multiple services were experiencing issues in the europe-west2 region.",
	}
	for in, want := range cases {
		if got := incidentName(in); got != want {
			t.Errorf("incidentName(%q) = %q, want %q", in, got, want)
		}
	}
}
