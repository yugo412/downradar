package emailvalidation

import (
	"context"
	"fmt"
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

const fixtureNow = "2026-12-27T13:02:00Z"

func fixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, status, history string) (*httptest.Server, *EmailValidation, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var statusHits, historyHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var hits *atomic.Int32
		var body string
		switch r.URL.Path {
		case statusPath:
			hits, body = &statusHits, status
		case historyPath:
			hits, body = &historyHits, history
		default:
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q, want application/json", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)

	now, err := time.Parse(time.RFC3339, fixtureNow)
	if err != nil {
		t.Fatal(err)
	}
	adapter := newEmailValidation(srv.Client(), defaultCacheTTL, func() time.Time { return now })
	return srv, adapter, &statusHits, &historyHits
}

func TestEmailValidationFetch(t *testing.T) {
	statusBody := fixture(t, "status.json")
	srv, adapter, statusHits, historyHits := serve(t, statusBody, fixture(t, "history.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:  srv.URL + "/status/",
		Kind: KindEmailValidation,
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
	if rep.PageID != pageID {
		t.Errorf("PageID = %q, want %q", rep.PageID, pageID)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if string(rep.Raw) != statusBody {
		t.Error("Raw is not the status document")
	}
	if got := rep.SourceUpdatedAt.Format(time.RFC3339Nano); got != "2026-12-27T13:00:36.765Z" {
		t.Errorf("SourceUpdatedAt = %s", got)
	}
	if got := rep.FetchedAt.Format(time.RFC3339); got != fixtureNow {
		t.Errorf("FetchedAt = %s, want %s", got, fixtureNow)
	}
	if statusHits.Load() != 1 || historyHits.Load() != 1 {
		t.Errorf("hits = %d status, %d history; want one each", statusHits.Load(), historyHits.Load())
	}

	want := []struct {
		name   string
		id     string
		status adapters.Health
	}{
		{"Website", "email-validation:website", adapters.HealthOK},
		{"API", "email-validation:api", adapters.HealthOK},
		{"Bulk processing", "email-validation:bulk", adapters.HealthOK},
		{"Sign-in", "email-validation:sign_in", adapters.HealthOK},
		{"Payments", "email-validation:payments", adapters.HealthOK},
		{"Support", "email-validation:support", adapters.HealthOK},
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %d, want %d", len(rep.Components), len(want))
	}
	for i, c := range rep.Components {
		if c.Name != want[i].name || c.SourceID != want[i].id || c.Status != want[i].status || c.Position != i+1 {
			t.Errorf("component %d = %+v, want %+v", i, c, want[i])
		}
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %d, want none", len(rep.Incidents))
	}
}

func TestEmailValidationIncidents(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "status_incident.json"), fixture(t, "history.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	byID := make(map[string]adapters.ComponentStatus, len(rep.Components))
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	if got := byID["email-validation:api"].Status; got != adapters.HealthMajor {
		t.Errorf("api = %q, want major", got)
	}
	if got := byID["email-validation:bulk"].Status; got != adapters.HealthDegraded {
		t.Errorf("bulk = %q, want degraded", got)
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %d, want 2", len(rep.Incidents))
	}
	open := rep.Incidents[0]
	if open.SourceID != "email-validation:inc_api_timeouts" || open.Name != "API requests are timing out" {
		t.Errorf("open incident = %+v", open)
	}
	if open.Status != "investigating" || open.Impact != "API" {
		t.Errorf("open status/impact = %q/%q", open.Status, open.Impact)
	}
	if open.StartedAt.Format(time.RFC3339) != "2026-12-27T12:55:00Z" {
		t.Errorf("open StartedAt = %s", open.StartedAt)
	}
	if open.ResolvedAt != nil {
		t.Errorf("open ResolvedAt = %v, want nil", open.ResolvedAt)
	}
	if open.URL != srv.URL+"/status/#incidents" {
		t.Errorf("open URL = %q", open.URL)
	}

	resolved := rep.Incidents[1]
	if resolved.ResolvedAt == nil || resolved.ResolvedAt.Format(time.RFC3339) != "2026-12-20T09:30:00Z" {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if resolved.Impact != "Bulk processing" {
		t.Errorf("resolved impact = %q", resolved.Impact)
	}
}

func TestEmailValidationHistoryIsRequired(t *testing.T) {
	cases := []struct {
		name    string
		history string
		want    string
	}{
		{"unavailable", `{"available":false,"components":{"website":[]}}`, "not available"},
		{"no components", `{"available":true,"components":{}}`, "lists no components"},
		{"not json", `not json`, "decode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, adapter, _, _ := serve(t, fixture(t, "status.json"), tc.history)
			_, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestEmailValidationHistoryOnlyComponent(t *testing.T) {
	history := `{"available":true,"recorded_from":"2026-10-21","components":{"website":[{"day":"2026-12-27","measured_minutes":780,"outage_minutes":0}],"api":[{"day":"2026-12-27","measured_minutes":780,"outage_minutes":0}]}}`
	status := `{"status":"operational","components":{"website":"operational","support":"operational"},"updated_at":"2026-12-27T13:00:00Z","incidents":[]}`
	srv, adapter, _, _ := serve(t, status, history)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := []struct {
		name   string
		status adapters.Health
	}{
		{"Website", adapters.HealthOK},
		{"API", adapters.HealthUnknown},
		{"Support", adapters.HealthOK},
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %+v, want %d", rep.Components, len(want))
	}
	for i, c := range rep.Components {
		if c.Name != want[i].name || c.Status != want[i].status {
			t.Errorf("component %d = %+v, want %+v", i, c, want[i])
		}
	}
	if rep.Global != adapters.HealthUnknown {
		t.Errorf("Global = %q, want unknown from the component without a state", rep.Global)
	}
}

func TestEmailValidationStaleDocument(t *testing.T) {
	statusBody := fixture(t, "status_incident.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case historyPath:
			_, _ = fmt.Fprint(w, fixture(t, "history.json"))
		case statusPath:
			_, _ = fmt.Fprint(w, statusBody)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	updated, _ := time.Parse(time.RFC3339Nano, "2026-12-27T13:00:36.765Z")
	adapter := newEmailValidation(srv.Client(), 0, func() time.Time { return updated.Add(staleAfter + time.Minute) })

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthUnknown {
		t.Errorf("Global = %q, want unknown for a stale document", rep.Global)
	}
	for _, c := range rep.Components {
		if c.Status != adapters.HealthUnknown {
			t.Errorf("%s = %q, want unknown", c.Name, c.Status)
		}
	}
	if len(rep.Incidents) != 2 {
		t.Errorf("incidents = %d, want the published incidents kept", len(rep.Incidents))
	}
}

func TestEmailValidationInclude(t *testing.T) {
	srv, adapter, _, _ := serve(t, fixture(t, "status_incident.json"), fixture(t, "history.json"))
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:     srv.URL + "/status/",
		Include: []string{"api", "Payments"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 2 || rep.Components[0].Name != "API" || rep.Components[1].Name != "Payments" {
		t.Fatalf("components = %+v, want API and Payments", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the filtered-out bulk and api states", rep.Global)
	}
}

func TestEmailValidationCache(t *testing.T) {
	now := time.Now()
	var statusHits, historyHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case historyPath:
			historyHits.Add(1)
			_, _ = fmt.Fprint(w, fixture(t, "history.json"))
		case statusPath:
			statusHits.Add(1)
			_, _ = fmt.Fprint(w, fixture(t, "status.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var mu sync.Mutex
	adapter := newEmailValidation(srv.Client(), defaultCacheTTL, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	target := adapters.Target{URL: srv.URL + "/status/"}

	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	if statusHits.Load() != 1 || historyHits.Load() != 1 {
		t.Fatalf("hits = %d status, %d history; want one each", statusHits.Load(), historyHits.Load())
	}
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if statusHits.Load() != 1 || historyHits.Load() != 1 {
		t.Fatalf("cached hits = %d status, %d history; want one each", statusHits.Load(), historyHits.Load())
	}

	mu.Lock()
	now = now.Add(defaultCacheTTL + time.Second)
	mu.Unlock()
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("third Fetch: %v", err)
	}
	if statusHits.Load() != 2 || historyHits.Load() != 2 {
		t.Errorf("expired hits = %d status, %d history; want two each", statusHits.Load(), historyHits.Load())
	}
}

func TestEmailValidationFailures(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		statusBody string
		history    string
		want       string
	}{
		{"history non-200", http.StatusInternalServerError, fixture(t, "status.json"), "", "HTTP 500"},
		{"status non-200", http.StatusBadGateway, "", fixture(t, "history.json"), "HTTP 502"},
		{"status not json", http.StatusOK, "<html>not here</html>", fixture(t, "history.json"), "decode"},
		{"status no components", http.StatusOK, `{"status":"operational","components":{},"updated_at":"2026-12-27T13:00:00Z"}`, fixture(t, "history.json"), "lists no components"},
		{"status bad updated_at", http.StatusOK, `{"status":"operational","components":{"website":"operational"},"updated_at":"soon"}`, fixture(t, "history.json"), "updated_at"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			if tc.history == "" && tc.name == "history non-200" {
				srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(tc.status)
				}))
			} else {
				srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case historyPath:
						_, _ = fmt.Fprint(w, tc.history)
					case statusPath:
						if tc.status != http.StatusOK {
							w.WriteHeader(tc.status)
							return
						}
						_, _ = fmt.Fprint(w, tc.statusBody)
					default:
						http.NotFound(w, r)
					}
				}))
			}
			t.Cleanup(srv.Close)

			rep, err := newEmailValidation(srv.Client(), 0, time.Now).Fetch(
				context.Background(), adapters.Target{URL: srv.URL + "/status/"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
			if tc.status != http.StatusOK && rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}
}

func TestEmailValidationRetryAfterAndTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	rep, err := NewEmailValidation(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status/"})
	if err == nil {
		t.Fatal("expected an error for 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}

	if _, err := NewEmailValidation(nil).Fetch(context.Background(), adapters.Target{URL: "not a url"}); err == nil ||
		!strings.Contains(err.Error(), "scheme or host") {
		t.Errorf("bad url error = %v", err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	t.Cleanup(slow.Close)
	client := &http.Client{Timeout: 20 * time.Millisecond}
	if _, err := NewEmailValidation(client).Fetch(context.Background(), adapters.Target{URL: slow.URL + "/status/"}); err == nil ||
		!strings.Contains(err.Error(), "emailvalidation: request") {
		t.Errorf("error = %v, want a request timeout", err)
	}
}

func TestEmailValidationStateMapping(t *testing.T) {
	cases := map[string]adapters.Health{
		"operational":    adapters.HealthOK,
		" Operational ":  adapters.HealthOK,
		"degraded":       adapters.HealthDegraded,
		"partial_outage": adapters.HealthPartial,
		"outage":         adapters.HealthMajor,
		"major_outage":   adapters.HealthMajor,
		"maintenance":    adapters.HealthMaintenance,
		"unknown":        adapters.HealthUnknown,
		"":               adapters.HealthUnknown,
		"something new":  adapters.HealthUnknown,
	}
	for raw, want := range cases {
		if got := healthOf(raw); got != want {
			t.Errorf("healthOf(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestEmailValidationComponentLabels(t *testing.T) {
	cases := map[string]string{
		"website":   "Website",
		"api":       "API",
		"sign_in":   "Sign-in",
		"web-hooks": "Web Hooks",
		"new_one":   "New One",
	}
	for key, want := range cases {
		if got := componentLabel(key); got != want {
			t.Errorf("componentLabel(%q) = %q, want %q", key, got, want)
		}
	}

	keys := componentKeys(
		map[string][]historyDay{"api": nil, "website": nil, "zzz": nil},
		map[string]string{"support": "operational", "website": "operational"},
	)
	want := []string{"website", "api", "support", "zzz"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("componentKeys = %v, want %v", keys, want)
	}
}
