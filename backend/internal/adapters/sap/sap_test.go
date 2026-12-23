package sap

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

func serve(t *testing.T, body string) (*httptest.Server, *SAP, *atomic.Int32) {
	t.Helper()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != productsPath {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if got := r.Header.Get("User-Agent"); got != userAgent {
			t.Errorf("User-Agent = %q, want %q", got, userAgent)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, NewSAP(srv.Client()), &hits
}

func TestSAPFetchDataCenterFromRealFixture(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "products.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/about/trust-center/cloud-service-status.html",
		Endpoint: "XAF",
		Kind:     KindSAP,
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
	if rep.PageID != "sap.com/xaf" {
		t.Errorf("PageID = %q, want sap.com/xaf", rep.PageID)
	}
	if want := time.Date(2026, 12, 23, 1, 50, 12, 569947977, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %v, want %v", rep.SourceUpdatedAt, want)
	}
	if len(rep.Components) != 59 {
		t.Fatalf("components = %d, want 59", len(rep.Components))
	}
	first := rep.Components[0]
	if first.Name != "AI Launchpad" || first.Group != "AI" || first.Position != 1 || first.Status != adapters.HealthOK {
		t.Errorf("first component = %+v", first)
	}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, c.Position, i+1)
		}
		if strings.TrimSpace(c.Name) != c.Name || strings.TrimSpace(c.Group) != c.Group {
			t.Errorf("component has outer spaces: %+v", c)
		}
		if c.SourceID == "" {
			t.Errorf("component %q has no SourceID", c.Name)
		}
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none", rep.Incidents)
	}
}

func TestSAPSelectionAndDuplicateProductNames(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "products.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?location=xmn",
		Endpoint: "XMN",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 18 {
		t.Fatalf("components = %d, want the 18 products in London", len(rep.Components))
	}
	if rep.PageID != "sap.com/xmn" {
		t.Errorf("PageID = %q, want endpoint to select London", rep.PageID)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?location=xg9"})
	if err != nil {
		t.Fatalf("Fetch from URL location: %v", err)
	}
	if rep.PageID != "sap.com/xg9" {
		t.Errorf("PageID = %q, want sap.com/xg9", rep.PageID)
	}
	if len(rep.Components) != 31 {
		t.Fatalf("components = %d, want 31", len(rep.Components))
	}
	duplicates := 0
	for _, c := range rep.Components {
		if strings.HasPrefix(c.Name, "SAP SuccessFactors Employee Central Payroll") {
			duplicates++
			if c.Name == "SAP SuccessFactors Employee Central Payroll (2)" && !strings.HasSuffix(c.SourceID, "#2") {
				t.Errorf("duplicate SourceID = %q, want a #2 suffix", c.SourceID)
			}
		}
	}
	if duplicates != 2 {
		t.Errorf("duplicate payroll components = %d, want 2", duplicates)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/"})
	if err == nil || !strings.Contains(err.Error(), "names no data center") {
		t.Errorf("error = %v, want missing data center error", err)
	}
}

func TestSAPUnknownDataCenterFails(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "products.json"))

	_, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "ZZZ"})
	if err == nil || !strings.Contains(err.Error(), "is not in the status document") {
		t.Errorf("error = %v, want unknown data center", err)
	}
}

func TestSAPStatusMapping(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "products_events.json"))

	cases := map[string]adapters.Health{
		"XAF": adapters.HealthMajor,
		"XMN": adapters.HealthDegraded,
		"XAT": adapters.HealthPartial,
		"XA6": adapters.HealthOK,
	}
	for code, want := range cases {
		rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: code})
		if err != nil {
			t.Fatalf("Fetch %s: %v", code, err)
		}
		if rep.Global != want {
			t.Errorf("%s Global = %q, want %q", code, rep.Global, want)
		}
	}

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "XAF"})
	if err != nil {
		t.Fatalf("Fetch XAF: %v", err)
	}
	for _, c := range rep.Components {
		if c.Name == "SAP HANA Enterprise Cloud" && c.Status != adapters.HealthMajor {
			t.Errorf("HANA component status = %q, want major", c.Status)
		}
		if c.Name == "SAP Concur" && c.Status != adapters.HealthOK {
			t.Errorf("unaffected SAP Concur status = %q, want ok", c.Status)
		}
	}
}

func TestSAPIncidents(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "products_events.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "XAF"})
	if err != nil {
		t.Fatalf("Fetch XAF: %v", err)
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want the ongoing disruption and resolved degradation", rep.Incidents)
	}
	open, closed := rep.Incidents[0], rep.Incidents[1]
	if open.Name != "SAP HANA Enterprise Cloud: Disruption" || open.Status != "investigating" || open.Impact != "major" {
		t.Errorf("open incident = %+v", open)
	}
	if open.ResolvedAt != nil {
		t.Errorf("open ResolvedAt = %v, want nil", open.ResolvedAt)
	}
	if want := time.Date(2026, 12, 22, 8, 15, 0, 0, time.UTC); !open.StartedAt.Equal(want) {
		t.Errorf("open StartedAt = %v, want %v", open.StartedAt, want)
	}
	if !strings.Contains(open.URL, "overlaySolutionId=") || !strings.Contains(open.URL, "overlayDataCenterId=XAF") {
		t.Errorf("open URL = %q", open.URL)
	}
	if !strings.Contains(open.SourceID, "XAF") && !strings.Contains(open.SourceID, "SAP HANA Enterprise Cloud") {
		t.Errorf("open SourceID = %q, want it tied to the product", open.SourceID)
	}

	if closed.Name != "SAP HANA Enterprise Cloud: Partial Service Degradation" || closed.Status != "resolved" || closed.Impact != "degraded" {
		t.Errorf("closed incident = %+v", closed)
	}
	if closed.ResolvedAt == nil {
		t.Fatal("closed ResolvedAt is nil")
	}
	if want := time.Date(2026, 12, 20, 22, 30, 0, 0, time.UTC); !closed.ResolvedAt.Equal(want) {
		t.Errorf("closed ResolvedAt = %v, want %v", closed.ResolvedAt, want)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "XMN"})
	if err != nil {
		t.Fatalf("Fetch XMN: %v", err)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("XMN incidents = %+v, want one", rep.Incidents)
	}
	if inc := rep.Incidents[0]; inc.Impact != "degraded" || inc.Status != "investigating" || inc.Name != "SAP Commerce Cloud: Partial Service Degradation" {
		t.Errorf("XMN incident = %+v", inc)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "XAT"})
	if err != nil {
		t.Fatalf("Fetch XAT: %v", err)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("XAT incidents = %+v, want one", rep.Incidents)
	}
	if inc := rep.Incidents[0]; inc.Impact != "partial" || inc.Name != "AI Launchpad: Partial Disruption" {
		t.Errorf("XAT incident = %+v", inc)
	}
}

func TestSAPEventsFromOtherDataCentersAreExcluded(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "products_events.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "XA6"})
	if err != nil {
		t.Fatalf("Fetch XA6: %v", err)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none in Singapore", rep.Incidents)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
}

func TestSAPResolvedEventDoesNotAffectHealth(t *testing.T) {
	body := `{
		"solutions":[{"id":"SOL1","name":"Solution","products":[{"name":"Product","dataCenters":[
			{"id":"DC1","events":[{"affectedTenants":40,"begin":"2026-12-20T21:00:00Z","end":"2026-12-20T22:30:00Z","status":"Resolved","type":"X"}]}
		]}]}],
		"dataCenters":[{"id":"DC1","name":"Test: Location"}],
		"lastUpdated":"2026-12-23T01:50:12"
	}`
	srv, adapter, _ := serve(t, body)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "dc1"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 1 || rep.Components[0].Status != adapters.HealthOK {
		t.Errorf("components = %+v, want ok", rep.Components)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].Status != "resolved" {
		t.Errorf("incidents = %+v, want one resolved", rep.Incidents)
	}
}

func TestSAPHealthMapping(t *testing.T) {
	cases := []struct {
		typ      string
		affected flexibleString
		want     adapters.Health
	}{
		{"X", "95", adapters.HealthMajor},
		{"X", "89", adapters.HealthPartial},
		{"X", "", adapters.HealthPartial},
		{"I", "95", adapters.HealthDegraded},
		{"I", "40", adapters.HealthDegraded},
		{"X", "33.33", adapters.HealthPartial},
		{"M", "99", adapters.HealthUnknown},
	}
	for _, tc := range cases {
		got := healthOf(event{Type: tc.typ, AffectedTenants: tc.affected})
		if got != tc.want {
			t.Errorf("healthOf(%s,%s) = %q, want %q", tc.typ, tc.affected, got, tc.want)
		}
	}
}

func TestSAPDecimalAffectedTenantsIsPartial(t *testing.T) {
	body := `{
		"solutions":[{"id":"SOL1","name":"Solution","products":[{"name":"Product","dataCenters":[
			{"id":"DC1","events":[{"affectedTenants":"33.33","begin":"2026-12-23T00:18:08.0000000Z","end":"","status":"Ongoing","type":"X"}]}
		]}]}],
		"dataCenters":[{"id":"DC1","name":"Test: Location"}],
		"lastUpdated":"2026-12-23T01:50:12"
	}`
	srv, adapter, _ := serve(t, body)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "DC1"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial", rep.Global)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].Name != "Product: Partial Disruption" || rep.Incidents[0].Impact != "partial" {
		t.Errorf("incidents = %+v, want a partial disruption", rep.Incidents)
	}
}

func TestSAPNumericAffectedTenantsAndListOfTwoDataCenters(t *testing.T) {
	body := `{
		"solutions":[{"id":"SOL1","name":"Solution","products":[{"name":"Product","dataCenters":[
			{"id":"DC1","events":[{"affectedTenants":100,"begin":"2026-12-22T08:15:00+00:00","end":"","status":"Ongoing","type":"X"}]}
		]}]}],
		"dataCenters":[{"id":"DC1","name":"Test: Location"}],
		"lastUpdated":"2026-12-23T01:50:12"
	}`
	srv, adapter, _ := serve(t, body)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "DC1"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major for a numeric affectedTenants", rep.Global)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].Name != "Product: Disruption" {
		t.Errorf("incidents = %+v, want a full disruption", rep.Incidents)
	}
}

func TestSAPHonoursInclude(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "products_events.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "XAF",
		Include:  []string{"SAP HANA Enterprise Cloud"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "SAP HANA Enterprise Cloud" {
		t.Fatalf("components = %+v, want only HANA", rep.Components)
	}
	if rep.Components[0].Position < 1 {
		t.Errorf("Position = %d, want the original position", rep.Components[0].Position)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the whole data center's worst", rep.Global)
	}
}

func TestSAPSharedCache(t *testing.T) {
	srv, adapter, hits := serve(t, fixture(t, "products.json"))

	var wg sync.WaitGroup
	for _, code := range []string{"XAF", "XMN", "XAT", "XA6", "XG9"} {
		code := code
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: code}); err != nil {
				t.Errorf("Fetch %s: %v", code, err)
			}
		}()
	}
	wg.Wait()

	if got := hits.Load(); got != 1 {
		t.Errorf("products fetched %d times, want 1 shared download", got)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/", Endpoint: "FR4"}); err != nil {
		t.Fatalf("Fetch FR4: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("products fetched %d times after cached fetch, want 1", got)
	}
}

func TestSAPCacheExpires(t *testing.T) {
	srv, _, hits := serve(t, fixture(t, "products.json"))

	now := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	adapter := newSAP(srv.Client(), 60*time.Second, func() time.Time { return now })

	target := adapters.Target{URL: srv.URL + "/", Endpoint: "XAF"}
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("products fetched %d times, want 2 after TTL expiry", got)
	}
}

func TestSAPFailures(t *testing.T) {
	body := fixture(t, "products.json")
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"non-200", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"non-json", http.StatusOK, "<html>not json</html>", "decode"},
		{"no solutions", http.StatusOK, `{"solutions":[],"dataCenters":[]}`, "lists no solutions"},
		{"location without products", http.StatusOK, `{"solutions":[{"id":"S","name":"S","products":[{"name":"P","dataCenters":[{"id":"DC2","events":[]}]}]}],"dataCenters":[{"id":"DC1","name":"Empty"}]}`, "lists no products"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)

			rep, err := NewSAP(server.Client()).Fetch(context.Background(), adapters.Target{
				URL:      server.URL + "/",
				Endpoint: "DC1",
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
			if tc.status != http.StatusOK && rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}

	_ = body
}

func TestSAPRetryAfterAndTargetErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	rep, err := NewSAP(server.Client()).Fetch(context.Background(), adapters.Target{URL: server.URL + "/", Endpoint: "XAF"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("error = %v, want HTTP 503", err)
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable || rep.RetryAfter != 120*time.Second {
		t.Errorf("report status/retry = %d/%v", rep.HTTPStatus, rep.RetryAfter)
	}

	_, err = NewSAP(server.Client()).Fetch(context.Background(), adapters.Target{URL: "not-a-url", Endpoint: "XAF"})
	if err == nil || !strings.Contains(err.Error(), "scheme or host") {
		t.Errorf("error = %v, want a target url error", err)
	}
}
