package garmin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func serve(t *testing.T, body string, status int, retryAfter string) (*Garmin, string) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewGarmin(srv.Client()), srv.URL
}

func fixture(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile("testdata/fragment.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(body)
}

func TestGarminReadsTheFragment(t *testing.T) {
	adapter, url := serve(t, fixture(t), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Endpoint: url, Kind: KindGarmin,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true so removed services are cleared")
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the failing feature", rep.Global)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if len(rep.Raw) == 0 {
		t.Error("Raw is empty, want the fragment kept")
	}

	want := []struct {
		id     string
		name   string
		group  string
		status adapters.Health
	}{
		{"GarminConnect", "Garmin Connect", "Platforms", adapters.HealthOK},
		{"GarminGolf", "Garmin Golf", "Platforms", adapters.HealthDegraded},
		{"ActivityUploads", "Activity Uploads", "Features", adapters.HealthOK},
		{"ChallengesConnections", "Challenges & Connections", "Features", adapters.HealthOK},
		{"DeviceRegistration", "Device Registration", "Features", adapters.HealthOK},
		{"Workouts", "Workouts", "Features", adapters.HealthMajor},
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for i, expected := range want {
		component := rep.Components[i]
		if component.SourceID != expected.id || component.Name != expected.name ||
			component.Group != expected.group || component.Status != expected.status {
			t.Errorf("component %d = %q/%q/%q/%q, want %q/%q/%q/%q", i,
				component.SourceID, component.Name, component.Group, component.Status,
				expected.id, expected.name, expected.group, expected.status)
		}
		if component.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, component.Position, i+1)
		}
	}
}

const limitedPage = `<div class="status-container" id="platforms">
<div id="GarminConnect" class="service green"><div class="item"><span class="status-symbol"></span>Garmin Connect</div><div class="status-reasons"></div></div>
<div id="LiveTrack" class="service yellow"><div class="item"><span class="status-symbol"></span>LiveTrack</div><div class="status-reasons"><ul><li>LiveTrack links may take longer to appear.</li></ul></div></div>
</div>`

func TestGarminDerivesTheOverallFromTheServices(t *testing.T) {
	adapter, url := serve(t, limitedPage, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded from the limited platform", rep.Global)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %d, want 2", len(rep.Components))
	}
}

func TestGarminReadsAnUnknownStateAsUnknown(t *testing.T) {
	body := `<div class="status-container" id="features">
<div id="ECG" class="service purple"><div class="item"><span class="status-symbol"></span>ECG</div><div class="status-reasons"></div></div>
<div id="Home" class="service gray"><div class="item"><span class="status-symbol"></span>Home</div><div class="status-reasons"></div></div>
</div>`
	adapter, url := serve(t, body, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %d, want 2", len(rep.Components))
	}
	for i, component := range rep.Components {
		if component.Status != adapters.HealthUnknown {
			t.Errorf("component %d status = %q, want unknown", i, component.Status)
		}
	}
	if rep.Global != adapters.HealthUnknown {
		t.Errorf("Global = %q, want unknown", rep.Global)
	}
}

func TestGarminFiltersIncludedComponentsButKeepsTheOverall(t *testing.T) {
	adapter, url := serve(t, fixture(t), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Endpoint: url, Include: []string{"workouts"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].SourceID != "Workouts" {
		t.Fatalf("components = %+v, want only Workouts", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from every service, not only the included one", rep.Global)
	}
}

func TestGarminRejectsTheStatusShell(t *testing.T) {
	shell := `<html><body><main><iframe src="/site-status/garmin-connect-status-content.html"></iframe></main></body></html>`
	adapter, url := serve(t, shell, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: url})
	if err == nil {
		t.Fatal("Fetch returned no error for the page shell")
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
}

func TestGarminRejectsAnEmptySection(t *testing.T) {
	body := `<div class="status-container" id="platforms"></div>`
	adapter, url := serve(t, body, http.StatusOK, "")

	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: url}); err == nil {
		t.Fatal("Fetch returned no error for a section with no services")
	}
}

func TestGarminRejectsAServiceWithoutAName(t *testing.T) {
	body := `<div class="status-container" id="features">
<div id="Workouts" class="service green"><div class="item"></div></div>
</div>`
	adapter, url := serve(t, body, http.StatusOK, "")

	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: url}); err == nil {
		t.Fatal("Fetch returned no error for a service without a name")
	}
}

func TestGarminReportsAnHttpError(t *testing.T) {
	adapter, url := serve(t, `busy`, http.StatusServiceUnavailable, "120")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: url})
	if err == nil {
		t.Fatal("Fetch returned no error for a 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}

func TestGarminUsesTheEndpointOverTheVendorUrl(t *testing.T) {
	adapter, url := serve(t, limitedPage, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      "https://connect.garmin.com/status/",
		Endpoint: url,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %d, want the fragment the endpoint names", len(rep.Components))
	}
}
