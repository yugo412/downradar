package playstation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"downradar.info/backend/internal/adapters"
)

func serve(t *testing.T, body string, status int) *PlayStation {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &PlayStation{client: srv.Client(), url: srv.URL}
}

func TestPlayStationFetchesTheUSCountry(t *testing.T) {
	adapter := serve(t, `{
		"regionName":"SCEA",
		"status":[{"statusType":"outage"}],
		"countries":[
			{"countryCode":"US","services":[
				{"serviceId":"1","serviceName":"PlayStation Network","status":[]},
				{"serviceId":"2","serviceName":"Account Management","status":[{"statusType":"outage"}]},
				{"serviceId":"3","serviceName":"Online Gaming","status":[{"statusType":"maintenance"},{"statusType":"degraded"}]},
				{"serviceId":"4","serviceName":"PlayStation Store","status":[{"statusType":"maintenance"}]}
			]},
			{"countryCode":"CA","services":[
				{"serviceId":"9","serviceName":"Canada Outage","status":[{"statusType":"degraded"}]}
			]}
		]
	}`, http.StatusOK)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Kind: KindPlayStation})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true so removed services are cleared")
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the worst US service, major", rep.Global)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if rep.FetchedAt.IsZero() {
		t.Error("FetchedAt is zero")
	}

	want := []struct {
		id     string
		name   string
		status adapters.Health
	}{
		{"playstation-network", "PlayStation Network", adapters.HealthOK},
		{"account-management", "Account Management", adapters.HealthMajor},
		{"online-gaming", "Online Gaming", adapters.HealthDegraded},
		{"playstation-store", "PlayStation Store", adapters.HealthMaintenance},
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for i, w := range want {
		component := rep.Components[i]
		if component.SourceID != w.id || component.Name != w.name || component.Status != w.status {
			t.Errorf("component %d = %q/%q/%q, want %q/%q/%q", i,
				component.SourceID, component.Name, component.Status,
				w.id, w.name, w.status)
		}
		if component.Group != "PlayStation Network" {
			t.Errorf("%s group = %q, want PlayStation Network", component.SourceID, component.Group)
		}
		if component.Position != i+1 {
			t.Errorf("%s position = %d, want %d", component.SourceID, component.Position, i+1)
		}
	}
	for _, component := range rep.Components {
		if component.SourceID == "canada-outage" {
			t.Error("a non-US country's service leaked into the components")
		}
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none", rep.Incidents)
	}
}

func TestPlayStationReportsAnHTTPError(t *testing.T) {
	adapter := serve(t, `{"error":"unavailable"}`, http.StatusServiceUnavailable)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Kind: KindPlayStation})
	if err == nil {
		t.Fatal("Fetch succeeded on HTTP 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if len(rep.Components) != 0 {
		t.Errorf("components = %d, want none on an error", len(rep.Components))
	}
}
