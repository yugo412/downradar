package kunavo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func serve(t *testing.T, body string, status int, retryAfter string) *Kunavo {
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
	return &Kunavo{client: srv.Client(), url: srv.URL}
}

const page = `<html><body>
<span>Major outage</span>
<div class="rounded-2xl border"><h3 class="name">API Gateway</h3><span class="badge"><svg></svg>Operational</span><span>Last 90 days</span><span>97.39% avg success</span></div>
<div class="rounded-2xl border"><h3 class="name">Chat &amp; Messages</h3><span class="badge"><svg></svg>Degraded</span><span>Last 90 days</span><span>97.71% avg success</span></div>
<div class="rounded-2xl border"><h3 class="name">Generative Media</h3><span class="badge"><svg></svg>Outage</span><span>Last 90 days</span><span>95.39% avg success</span></div>
<div class="rounded-2xl border"><h3 class="name">Auth &amp; Billing</h3><span class="badge"><svg></svg>No data</span><span>Last 90 days</span><span>—</span></div>
<div class="mt-8 rounded-2xl border"><h3>Synthetic checks</h3><span>since 2026-12-09</span></div>
<script>var a = "<div class=\"rounded-2xl\"><h3>Ignored</h3><span><svg></svg>Operational</span></div>";</script>
</body></html>`

func TestKunavoReadsTheServiceCards(t *testing.T) {
	adapter := serve(t, page, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://kunavo.com/status", Kind: KindKunavo,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the page summary", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true so removed services are cleared")
	}
	if len(rep.Components) != 4 {
		t.Fatalf("components = %d, want the four service cards", len(rep.Components))
	}

	want := []struct {
		id     string
		name   string
		status adapters.Health
	}{
		{"api_gateway", "API Gateway", adapters.HealthOK},
		{"chat_messages", "Chat & Messages", adapters.HealthDegraded},
		{"images_video", "Generative Media", adapters.HealthMajor},
		{"auth_billing", "Auth & Billing", adapters.HealthUnknown},
	}
	for i, expected := range want {
		component := rep.Components[i]
		if component.SourceID != expected.id || component.Name != expected.name ||
			component.Status != expected.status {
			t.Errorf("component %d = %q/%q/%q, want %q/%q/%q", i,
				component.SourceID, component.Name, component.Status,
				expected.id, expected.name, expected.status)
		}
		if component.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, component.Position, i+1)
		}
	}
}

func TestKunavoFallsBackToTheWorstCard(t *testing.T) {
	body := `<div class="rounded-2xl border"><h3>API Gateway</h3><span><svg></svg>Operational</span></div>
<div class="rounded-2xl border"><h3>Chat &amp; Messages</h3><span><svg></svg>Degraded</span></div>`
	adapter := serve(t, body, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://kunavo.com/status", Kind: KindKunavo,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded from the cards", rep.Global)
	}
}

func TestKunavoReportsAnApiError(t *testing.T) {
	adapter := serve(t, `busy`, http.StatusServiceUnavailable, "120")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: "https://kunavo.com/status", Kind: KindKunavo,
	})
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
