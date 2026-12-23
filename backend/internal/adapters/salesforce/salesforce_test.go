package salesforce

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

func serve(t *testing.T, override map[string]string, status int) (*httptest.Server, *Salesforce, *atomic.Int32) {
	t.Helper()

	var hits atomic.Int32
	files := map[string]string{
		"/products":                     "products.json",
		"/products/Salesforce_Services": "product_salesforce_services.json",
		"/products/Marketing_Cloud":     "product_marketing_cloud.json",
		"/products/Mulesoft":            "product_mulesoft.json",
		"/products/Tableau":             "product_tableau.json",
		"/products/Spiff":               "product_spiff.json",
		"/instances/status/preview":     "preview_status.json",
		"/incidents/active":             "incidents_active.json",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		if r.URL.Path == "/products/Slack" {
			_, _ = w.Write([]byte(`{"key":"Slack","Instances":[]}`))
			return
		}
		if body, ok := override[r.URL.Path]; ok {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
		name, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/instances/status/preview" && r.URL.RawQuery != "statusOnly=true" {
			t.Errorf("preview query = %q, want statusOnly=true", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fixture(t, name)))
	}))
	t.Cleanup(srv.Close)
	return srv, newSalesforce(srv.Client(), srv.URL, time.Minute, time.Hour, time.Now), &hits
}

func TestSalesforceFetchLocationFromEndpoint(t *testing.T) {
	_, adapter, _ := serve(t, nil, http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      "https://status.salesforce.com/",
		Endpoint: "na",
		Kind:     KindSalesforce,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the USA710S core incident", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.PageID != "status.salesforce.com/NA" {
		t.Errorf("PageID = %q, want status.salesforce.com/NA", rep.PageID)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if len(rep.Components) != 5 {
		t.Fatalf("components = %+v, want 5 active products with NA instances", rep.Components)
	}
	wantOrder := []string{"Salesforce_Services", "Marketing_Cloud", "Tableau", "Mulesoft", "Spiff"}
	for i, c := range rep.Components {
		if c.SourceID != wantOrder[i] {
			t.Errorf("component %d = %q, want %q", i, c.SourceID, wantOrder[i])
		}
		if c.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, c.Position, i+1)
		}
	}
	first := rep.Components[0]
	if first.Name != "Salesforce Services" || first.Group != "Sales and Service" || first.Status != adapters.HealthMajor {
		t.Errorf("Salesforce Services = %+v, want major in Sales and Service", first)
	}
	if rep.Components[1].Status != adapters.HealthOK || rep.Components[2].Status != adapters.HealthOK {
		t.Errorf("healthy products = %+v, want ok", rep.Components[1:3])
	}
	if rep.Components[4].Status != adapters.HealthMaintenance {
		t.Errorf("Spiff = %q, want maintenance from SPIFF-GIC", rep.Components[4].Status)
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want the NA incident and the global one", rep.Incidents)
	}
	open := rep.Incidents[0]
	if open.SourceID != "20004607" || open.Name != "Core Service degradation" {
		t.Errorf("open incident = %+v", open)
	}
	if open.Status != "in_progress" || open.Impact != "degraded" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v, want in_progress degraded with no end", open)
	}
	if want := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC); !open.StartedAt.Equal(want) {
		t.Errorf("open StartedAt = %v, want %v", open.StartedAt, want)
	}
	if open.URL != "https://status.salesforce.com/incidents/20004607" {
		t.Errorf("open URL = %q", open.URL)
	}
	global := rep.Incidents[1]
	if global.SourceID != "20004621" || global.Status != "investigating" || global.Impact != "degraded" {
		t.Errorf("global incident = %+v", global)
	}
}

func TestSalesforceFetchRegionSelection(t *testing.T) {
	srv, adapter, _ := serve(t, nil, http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:  srv.URL + "/?region=emea",
		Kind: KindSalesforce,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.PageID != "status.salesforce.com/EMEA" {
		t.Errorf("PageID = %q, want EMEA from the region query", rep.PageID)
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial from the EMEA minor core incident", rep.Global)
	}
	if len(rep.Components) != 5 {
		t.Fatalf("components = %+v, want 5 EMEA products", rep.Components)
	}
	byKey := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byKey[c.SourceID] = c
	}
	if got := byKey["Salesforce_Services"].Status; got != adapters.HealthDegraded {
		t.Errorf("Salesforce Services = %q, want degraded from the non core incident", got)
	}
	if got := byKey["Mulesoft"].Status; got != adapters.HealthPartial {
		t.Errorf("Mulesoft = %q, want partial from the minor core incident", got)
	}
	if got := byKey["Spiff"].Status; got != adapters.HealthOK {
		t.Errorf("Spiff = %q, want ok in EMEA", got)
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want the EMEA incident and the global one", rep.Incidents)
	}
	if rep.Incidents[0].SourceID != "20004612" || rep.Incidents[0].Status != "monitoring" || rep.Incidents[0].Impact != "major" {
		t.Errorf("EMEA incident = %+v", rep.Incidents[0])
	}
	if !strings.HasPrefix(rep.Incidents[0].Name, "API Designer (+7 more) disruption") {
		t.Errorf("EMEA incident name = %q", rep.Incidents[0].Name)
	}
}

func TestSalesforceFetchAPACSkipsMissingProduct(t *testing.T) {
	srv, adapter, _ := serve(t, nil, http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/",
		Endpoint: "APAC",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the APAC core incident", rep.Global)
	}
	if len(rep.Components) != 4 {
		t.Fatalf("components = %+v, want 4 APAC products (Spiff has no APAC instance)", rep.Components)
	}
	for _, c := range rep.Components {
		if c.SourceID == "Spiff" {
			t.Errorf("Spiff should not be a component in APAC")
		}
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want only the global incident (the APAC one is resolved)", rep.Incidents)
	}
	if rep.Incidents[0].SourceID != "20004621" {
		t.Errorf("incident = %+v", rep.Incidents[0])
	}
}

func TestSalesforceSharedCacheAndExpiry(t *testing.T) {
	_, adapter, hits := serve(t, nil, http.StatusOK)
	now := time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	adapter.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for _, location := range []string{"NA", "EMEA", "APAC"} {
		wg.Add(1)
		go func(location string) {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: location}); err != nil {
				errs <- err
			}
		}(location)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Fetch: %v", err)
	}
	// Preview, active incidents, products and the five active product details
	// are each fetched once for all three locations.
	if got := hits.Load(); got != 8 {
		t.Errorf("hits = %d, want 8 shared fetches", got)
	}

	mu.Lock()
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "NA"}); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	// The two status documents expire; the catalog stays cached.
	if got := hits.Load(); got != 10 {
		t.Errorf("hits after expiry = %d, want 10", got)
	}
}

func TestSalesforceUnknownLocationFails(t *testing.T) {
	srv, adapter, _ := serve(t, nil, http.StatusOK)

	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "LATAM"}); err == nil {
		t.Fatal("Fetch accepted an unknown location")
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/"}); err == nil {
		t.Fatal("Fetch accepted a target without a location")
	}
}

func TestSalesforceFailures(t *testing.T) {
	_, adapter, _ := serve(t, map[string]string{"/instances/status/preview": "oops"}, http.StatusTooManyRequests)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "NA"})
	if err == nil {
		t.Fatal("Fetch succeeded on HTTP 429")
	}
	if rep.HTTPStatus != http.StatusTooManyRequests {
		t.Errorf("HTTPStatus = %d, want 429", rep.HTTPStatus)
	}

	_, adapter2, _ := serve(t, map[string]string{"/instances/status/preview": "not json"}, http.StatusOK)
	rep, err = adapter2.Fetch(context.Background(), adapters.Target{Endpoint: "NA"})
	if err == nil {
		t.Fatal("Fetch succeeded on invalid JSON")
	}
	if rep.HTTPStatus != http.StatusOK || string(rep.Raw) != "not json" {
		t.Errorf("decode error report = %+v", rep)
	}

	_, adapter3, _ := serve(t, map[string]string{"/products": "not json"}, http.StatusOK)
	if _, err := adapter3.Fetch(context.Background(), adapters.Target{Endpoint: "NA"}); err == nil {
		t.Fatal("Fetch succeeded on an invalid product catalog")
	}

	_, adapter4, _ := serve(t, map[string]string{"/products/Mulesoft": "not json"}, http.StatusOK)
	if _, err := adapter4.Fetch(context.Background(), adapters.Target{Endpoint: "NA"}); err == nil {
		t.Fatal("Fetch succeeded on an invalid product document")
	}

	_, adapter5, _ := serve(t, map[string]string{"/products/Mulesoft": ""}, http.StatusInternalServerError)
	rep, err = adapter5.Fetch(context.Background(), adapters.Target{Endpoint: "NA"})
	if err == nil {
		t.Fatal("Fetch succeeded on a product HTTP 500")
	}
	if rep.HTTPStatus != http.StatusInternalServerError {
		t.Errorf("HTTPStatus = %d, want 500", rep.HTTPStatus)
	}

	// The active incidents list is not allowed to take the status report
	// down: a failure there leaves the components and their health intact.
	_, adapter6, _ := serve(t, map[string]string{"/incidents/active": ""}, http.StatusInternalServerError)
	rep, err = adapter6.Fetch(context.Background(), adapters.Target{Endpoint: "NA"})
	if err != nil {
		t.Fatalf("Fetch failed on an incidents error: %v", err)
	}
	if len(rep.Components) != 5 || rep.Global != adapters.HealthMajor || len(rep.Incidents) != 0 {
		t.Errorf("report without incidents = %+v", rep)
	}
}

func TestSalesforceStatusMapping(t *testing.T) {
	cases := map[string]adapters.Health{
		"OK":                     adapters.HealthOK,
		"MAJOR_INCIDENT_CORE":    adapters.HealthMajor,
		"MINOR_INCIDENT_CORE":    adapters.HealthPartial,
		"MAINTENANCE_CORE":       adapters.HealthMaintenance,
		"MAJOR_INCIDENT_NONCORE": adapters.HealthDegraded,
		"MINOR_INCIDENT_NONCORE": adapters.HealthDegraded,
		"MAINTENANCE_NONCORE":    adapters.HealthMaintenance,
		"something else":         adapters.HealthUnknown,
	}
	for raw, want := range cases {
		if got := healthOf(raw); got != want {
			t.Errorf("healthOf(%q) = %q, want %q", raw, got, want)
		}
	}
	if got := humanizeKey("Customer360Audiences"); got != "Customer 360 Audiences" {
		t.Errorf("humanizeKey = %q", got)
	}
	if got := humanizeKey("CloudHub20Applications-US-EAST-1"); got != "Cloud Hub 20 Applications US EAST 1" {
		t.Errorf("humanizeKey = %q", got)
	}
}
