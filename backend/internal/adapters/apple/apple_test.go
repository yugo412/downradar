package apple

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

func serve(t *testing.T, body string, status int, retryAfter string) *Apple {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Apple{client: srv.Client(), url: srv.URL}
}

func fixture(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func TestAppleReadsEveryService(t *testing.T) {
	adapter := serve(t, fixture(t, "apple_status.json"), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://www.apple.com/support/systemstatus/", Kind: KindApple,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major: the App Store is down", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true so a removed service is cleared")
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none", rep.Incidents)
	}

	want := []struct {
		id       string
		name     string
		status   adapters.Health
		position int
	}{
		{"app-store", "App Store", adapters.HealthMajor, 1},
		{"icloud", "iCloud", adapters.HealthDegraded, 2},
		{"apple-music", "Apple Music", adapters.HealthOK, 3},
		{"developer", "Developer", adapters.HealthOK, 4},
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for i, w := range want {
		component := rep.Components[i]
		if component.SourceID != w.id {
			t.Errorf("component %d id = %q, want %q", i, component.SourceID, w.id)
		}
		if component.Name != w.name {
			t.Errorf("%s name = %q, want %q", w.id, component.Name, w.name)
		}
		if component.Group != "Apple" {
			t.Errorf("%s group = %q, want Apple", w.id, component.Group)
		}
		if component.Position != w.position {
			t.Errorf("%s position = %d, want %d", w.id, component.Position, w.position)
		}
		if component.Status != w.status {
			t.Errorf("%s = %q, want %q", w.id, component.Status, w.status)
		}
	}
}

func TestAppleOnlyOngoingEventsCount(t *testing.T) {
	cases := []struct {
		name   string
		events []appleEvent
		want   adapters.Health
	}{
		{"outage", []appleEvent{{EventType: "outage", EventStatus: "ongoing"}}, adapters.HealthMajor},
		{"issue", []appleEvent{{EventType: "issue", EventStatus: "ongoing"}}, adapters.HealthDegraded},
		{"performance", []appleEvent{{EventType: "performance", EventStatus: "ongoing"}}, adapters.HealthDegraded},
		{"maintenance", []appleEvent{{EventType: "maintenance", EventStatus: "ongoing"}}, adapters.HealthMaintenance},
		{"upcoming", []appleEvent{{EventType: "maintenance", EventStatus: "upcoming"}}, adapters.HealthOK},
		{"resolved", []appleEvent{{EventType: "outage", EventStatus: "resolved"}}, adapters.HealthOK},
		{"completed", []appleEvent{{EventType: "maintenance", EventStatus: "completed"}}, adapters.HealthOK},
		{"no events", nil, adapters.HealthOK},
		{"worst ongoing", []appleEvent{
			{EventType: "issue", EventStatus: "ongoing"},
			{EventType: "outage", EventStatus: "ongoing"},
		}, adapters.HealthMajor},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := appleServiceHealth(tc.events); got != tc.want {
				t.Errorf("appleServiceHealth = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAppleReportsARefusedRequest(t *testing.T) {
	adapter := serve(t, `{"services":[]}`, http.StatusServiceUnavailable, "120")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://www.apple.com/support/systemstatus/",
	})
	if err == nil {
		t.Fatal("Fetch succeeded on HTTP 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}
