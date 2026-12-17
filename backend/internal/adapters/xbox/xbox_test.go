package xbox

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

func serve(t *testing.T, body string, status int, retryAfter string) *Xbox {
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
	return &Xbox{client: srv.Client(), url: srv.URL}
}

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func TestXboxReadsTheCoreServices(t *testing.T) {
	adapter := serve(t, fixture(t, "xbox_status.json"), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://support.xbox.com/en-US/xbox-live-status", Kind: KindXbox,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded: an impacted service is the worst row", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true so removed services are cleared")
	}
	if len(rep.Components) != 4 {
		t.Fatalf("components = %d, want the four core services", len(rep.Components))
	}

	want := []struct {
		id     string
		name   string
		status adapters.Health
	}{
		{"account-profile", "Account & profile", adapters.HealthOK},
		{"multiplayer-gaming", "Multiplayer gaming", adapters.HealthDegraded},
		{"store-subscriptions", "Store & subscriptions", adapters.HealthMaintenance},
		{"cloud-gaming-remote-play", "Cloud gaming & remote play", adapters.HealthUnknown},
	}
	for i, expected := range want {
		component := rep.Components[i]
		if component.SourceID != expected.id || component.Name != expected.name ||
			component.Status != expected.status {
			t.Errorf("component %d = %q/%q/%q, want %q/%q/%q", i,
				component.SourceID, component.Name, component.Status,
				expected.id, expected.name, expected.status)
		}
		if component.Group != xboxGroup {
			t.Errorf("component %d group = %q, want %q", i, component.Group, xboxGroup)
		}
		if component.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, component.Position, i+1)
		}
	}

	wantUpdated := time.Date(2026, 12, 17, 4, 7, 52, 323989500, time.UTC)
	if !rep.SourceUpdatedAt.Equal(wantUpdated) {
		t.Errorf("SourceUpdatedAt = %s, want %s", rep.SourceUpdatedAt, wantUpdated)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none in this cut", rep.Incidents)
	}
}

func TestXboxFallsBackToTheOverallStatus(t *testing.T) {
	cases := []struct {
		name string
		body string
		want adapters.Health
	}{
		{
			name: "impacted overall",
			body: `{"Status":{"Overall":{"State":"Impacted","Id":2}}}`,
			want: adapters.HealthDegraded,
		},
		{
			name: "no overall",
			body: `{"CoreServices":[]}`,
			want: adapters.HealthUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adapter := serve(t, tc.body, http.StatusOK, "")

			rep, err := adapter.Fetch(context.Background(), adapters.Target{})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.Global != tc.want {
				t.Errorf("Global = %q, want %q", rep.Global, tc.want)
			}
			if len(rep.Components) != 0 {
				t.Errorf("components = %+v, want none", rep.Components)
			}
			if !rep.ReplaceComponents {
				t.Error("ReplaceComponents = false, want true")
			}
		})
	}
}

func TestXboxReportsARefusedRequest(t *testing.T) {
	adapter := serve(t, `{"error":"unavailable"}`, http.StatusServiceUnavailable, "120")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{})
	if err == nil {
		t.Fatal("Fetch succeeded on HTTP 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m from the header", rep.RetryAfter)
	}
}
