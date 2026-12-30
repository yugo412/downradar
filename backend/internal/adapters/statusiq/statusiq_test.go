package statusiq

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

const testPage = `<!doctype html>
<script>var statuspages = {"globals":{"enc_statuspage_id":"test-page-id="}};</script>
`

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, page, summary string) (*httptest.Server, *StatusIQ) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, page)
		case strings.HasPrefix(r.URL.Path, "/sp/api/public/summary_details/statuspages/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, summary)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewStatusIQ(srv.Client())
}

func TestStatusIQFetchRealFixture(t *testing.T) {
	srv, adapter := serve(t, testPage, fixture(t, "statusiq_canonical.json"))

	// The page is hash routed, as Canonical's is, so the adapter has to read
	// the origin without the fragment.
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "canonical", URL: srv.URL + "/#/", Kind: KindStatusIQ,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if rep.PageID != "test-page-id=" {
		t.Errorf("PageID = %q, want the id from the page", rep.PageID)
	}
	if len(rep.Components) != 43 {
		t.Fatalf("components = %d, want the 43 the page lists", len(rep.Components))
	}
	first := rep.Components[0]
	if first.Name != "Azure archive mirrors" || first.Status != adapters.HealthOK || first.Group != "" {
		t.Errorf("first component = %+v", first)
	}
	if first.Position != 1 || first.SourceID == "" {
		t.Errorf("first component = %+v, want a position and a source id", first)
	}
	if len(rep.Incidents) == 0 {
		t.Error("incidents are empty, want the history the page still lists")
	}
	for _, inc := range rep.Incidents {
		if inc.Status == "resolved" && inc.ResolvedAt == nil {
			t.Errorf("resolved incident %q has no resolved time", inc.Name)
		}
		if inc.ResolvedAt == nil && inc.Status != "scheduled" {
			t.Errorf("incident %q is open but the page is up", inc.Name)
		}
	}
}

func TestStatusIQFlattensGroups(t *testing.T) {
	srv, adapter := serve(t, testPage, fixture(t, "statusiq_manageengine.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/", Kind: KindStatusIQ,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if len(rep.Components) != 19 {
		t.Fatalf("components = %d, want the 12 rows and the 7 under the three groups", len(rep.Components))
	}
	grouped := map[string]int{}
	for _, c := range rep.Components {
		if c.Group != "" {
			grouped[c.Group]++
		}
	}
	if len(grouped) != 3 || grouped["Endpoint Central Cloud"] != 3 {
		t.Errorf("groups = %v, want three groups with three rows under Endpoint Central Cloud", grouped)
	}
	first := rep.Components[0]
	if first.Name != "Endpoint Central" || first.Group != "Endpoint Central Cloud" {
		t.Errorf("first component = %+v", first)
	}
}

func TestStatusIQFetchOpenIssues(t *testing.T) {
	srv, adapter := serve(t, testPage, fixture(t, "statusiq_incidents.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/", Kind: KindStatusIQ,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the open outage", rep.Global)
	}

	if len(rep.Components) != 6 {
		t.Fatalf("components = %+v, want six", rep.Components)
	}
	cases := []struct {
		name   string
		group  string
		status adapters.Health
	}{
		{"API", "", adapters.HealthMajor},
		{"D Hanis", "Blue Ring", adapters.HealthMajor},
		{"Carrizo Springs", "Blue Ring", adapters.HealthOK},
		{"Docs", "", adapters.HealthMaintenance},
		{"Search", "", adapters.HealthDegraded},
		{"Release notes", "", adapters.HealthOK},
	}
	for i, tc := range cases {
		c := rep.Components[i]
		if c.Name != tc.name || c.Group != tc.group || c.Status != tc.status {
			t.Errorf("component %d = %+v, want %q in %q, %q", i, c, tc.name, tc.group, tc.status)
		}
	}

	// One open incident, two resolved and one scheduled maintenance.
	if len(rep.Incidents) != 4 {
		t.Fatalf("incidents = %+v, want four", rep.Incidents)
	}

	open := rep.Incidents[0]
	if open.SourceID != "active-api-outage" || open.Name != "API outage" {
		t.Errorf("open incident = %+v", open)
	}
	if open.Status != "acknowledged" || open.Impact != "major" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v, want acknowledged, major and unresolved", open)
	}
	if want := time.Date(2026, 11, 9, 1, 0, 0, 0, time.UTC); !open.StartedAt.Equal(want) {
		t.Errorf("open incident started = %v, want %v", open.StartedAt, want)
	}

	build := rep.Incidents[1]
	if build.Name != "Build service degraded" || build.Status != "resolved" || build.Impact != "partial" {
		t.Errorf("build incident = %+v", build)
	}
	if build.ResolvedAt == nil {
		t.Error("build incident has no resolved time")
	} else if want := time.Date(2026, 11, 8, 10, 30, 0, 0, time.UTC); !build.ResolvedAt.Equal(want) {
		t.Errorf("build incident resolved = %v, want %v", build.ResolvedAt, want)
	}

	maintenance := rep.Incidents[2]
	if maintenance.Name != "Weekly maintenance" || maintenance.Status != "resolved" || maintenance.Impact != "maintenance" {
		t.Errorf("finished maintenance = %+v", maintenance)
	}

	upcoming := rep.Incidents[3]
	if upcoming.Name != "Nightly backup" || upcoming.Status != "scheduled" || upcoming.Impact != "maintenance" {
		t.Errorf("upcoming maintenance = %+v", upcoming)
	}
	if want := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC); !upcoming.StartedAt.Equal(want) {
		t.Errorf("upcoming maintenance started = %v, want %v", upcoming.StartedAt, want)
	}
}

func TestStatusIQKeepsOnlyTheChosenComponents(t *testing.T) {
	srv, adapter := serve(t, testPage, fixture(t, "statusiq_incidents.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/", Kind: KindStatusIQ, Include: []string{"api"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if len(rep.Components) != 1 || rep.Components[0].Name != "API" {
		t.Errorf("components = %+v, want only API", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the state the page reports", rep.Global)
	}
}

func TestStatusIQReadsTheLegacyPageId(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "statusiq_legacy_page.html"), fixture(t, "statusiq_zoho.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/", Kind: KindStatusIQ,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.PageID != "Di-skrVIo8k_NnBP_JkW-H6eUopD0trm8Vmwtj48BrU=" {
		t.Errorf("PageID = %q, want the legacy encodedStatuspageId", rep.PageID)
	}
	if len(rep.Components) != 8 {
		t.Fatalf("components = %d, want 4 flat products and 4 under two groups", len(rep.Components))
	}
	groups := map[string]int{}
	for _, c := range rep.Components {
		groups[c.Group]++
	}
	if groups["Zepto Mail"] != 2 || groups["Zoho Mail"] != 2 || groups[""] != 4 {
		t.Errorf("groups = %v, want two rows under each group and four flat", groups)
	}
}

func TestStatusIQReadsTheNewZohoPage(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "statusiq_zoho_new_page.html"), fixture(t, "statusiq_zoho.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/", Kind: KindStatusIQ,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.PageID != "9vZ_Y8x6pBBw5SoL-YNOAZNsdX5QKBfCtdKbL3jH3sE=" {
		t.Errorf("PageID = %q, want the enc_statuspage_id from the page", rep.PageID)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the open incident and the down component", rep.Global)
	}
	if len(rep.Incidents) != 3 {
		t.Fatalf("incidents = %+v, want one active, one resolved and one upcoming maintenance", rep.Incidents)
	}
	if rep.Incidents[0].Status != "observing" || rep.Incidents[0].Impact != "major" || rep.Incidents[0].ResolvedAt != nil {
		t.Errorf("active incident = %+v, want observing, major and unresolved", rep.Incidents[0])
	}
	if rep.Incidents[1].Status != "resolved" || rep.Incidents[1].ResolvedAt == nil {
		t.Errorf("resolved incident = %+v, want resolved with a time", rep.Incidents[1])
	}
	if rep.Incidents[2].Name != "Zoho Mail maintenance" || rep.Incidents[2].Status != "scheduled" {
		t.Errorf("maintenance = %+v, want the upcoming maintenance only", rep.Incidents[2])
	}
}

func TestStatusIQMissingSections(t *testing.T) {
	srv, adapter := serve(t, testPage, `{"code":0,"message":"success","data":{"current_status":[`+
		`{"enc_component_id":"one","display_name":"Only product","is_group":false,"component_status":1}]}}`)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Kind: KindStatusIQ})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 1 || len(rep.Incidents) != 0 {
		t.Errorf("report = %+v, want one component and no incidents", rep)
	}
}

func TestStatusIQStatusAndImpactMapping(t *testing.T) {
	health := map[int]adapters.Health{
		1: adapters.HealthOK, 2: adapters.HealthOK, 3: adapters.HealthDegraded,
		4: adapters.HealthMaintenance, 5: adapters.HealthPartial, 6: adapters.HealthMajor,
		0: adapters.HealthUnknown, 7: adapters.HealthUnknown,
	}
	for state, want := range health {
		if got := statusiqHealthOf(state); got != want {
			t.Errorf("statusiqHealthOf(%d) = %q, want %q", state, got, want)
		}
	}
	impacts := map[int]adapters.Health{
		2: adapters.HealthOK, 3: adapters.HealthDegraded, 4: adapters.HealthMaintenance,
		5: adapters.HealthPartial, 6: adapters.HealthMajor, 0: adapters.HealthUnknown,
	}
	for severity, want := range impacts {
		if got := statusiqImpactHealth(severity); got != want {
			t.Errorf("statusiqImpactHealth(%d) = %q, want %q", severity, got, want)
		}
	}
}

func TestStatusIQAPIAndPageErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = io.WriteString(w, testPage)
			return
		}
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `upstream unavailable`)
	}))
	t.Cleanup(srv.Close)

	rep, err := NewStatusIQ(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Kind: KindStatusIQ})
	if err == nil {
		t.Fatal("Fetch accepted an HTTP 503 summary")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable || rep.RetryAfter != 2*time.Minute {
		t.Errorf("report = %+v, want status 503 and Retry-After 2m", rep)
	}

	srvBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = io.WriteString(w, testPage)
			return
		}
		_, _ = io.WriteString(w, `{not json`)
	}))
	t.Cleanup(srvBad.Close)
	if _, err := NewStatusIQ(srvBad.Client()).Fetch(context.Background(), adapters.Target{URL: srvBad.URL + "/", Kind: KindStatusIQ}); err == nil {
		t.Error("Fetch accepted malformed JSON")
	}
}

func TestStatusIQRejectsPagesItCannotRead(t *testing.T) {
	srv, adapter := serve(t, `<html><body>not a status page</body></html>`, `{}`)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Kind: KindStatusIQ}); err == nil {
		t.Error("Fetch accepted a page without the StatusIQ id")
	}

	srv, adapter = serve(t, testPage, `{"code": 7, "message": "no such page"}`)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Kind: KindStatusIQ}); err == nil {
		t.Error("Fetch accepted an API error")
	}
}
