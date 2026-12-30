package datadog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return body
}

func serve(t *testing.T, body []byte, status int, retryAfter string, seen *http.Request) (*Datadog, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = *r
		}
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	adapter := NewDatadog(srv.Client())
	adapter.now = func() time.Time { return time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC) }
	return adapter, srv.URL
}

func componentByID(list []adapters.ComponentStatus, id string) (adapters.ComponentStatus, bool) {
	for _, c := range list {
		if c.SourceID == id {
			return c, true
		}
	}
	return adapters.ComponentStatus{}, false
}

func incidentByID(list []adapters.Incident, id string) (adapters.Incident, bool) {
	for _, inc := range list {
		if inc.SourceID == id {
			return inc, true
		}
	}
	return adapters.Incident{}, false
}

func TestDatadogFetchUS1(t *testing.T) {
	var request http.Request
	adapter, url := serve(t, fixture(t, "us1.json"), http.StatusOK, "", &request)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "datadog", URL: url, Kind: KindDatadog,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if request.URL.Path != "/config.json" {
		t.Errorf("request path = %q, want /config.json", request.URL.Path)
	}
	if request.Header.Get("User-Agent") == "" {
		t.Error("empty User-Agent")
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if rep.PageID != "2609c015-dd26-4775-b4a9-1bbd770a58b1" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 42 {
		t.Fatalf("components = %d, want 42", len(rep.Components))
	}
	if rep.Components[0].SourceID != "160c87ae-0269-4f83-a471-7dec9c4e3514" ||
		rep.Components[0].Name != "APM" || rep.Components[0].Position != 1 {
		t.Errorf("first component = %+v", rep.Components[0])
	}
	if rep.Components[len(rep.Components)-1].Name != "www.datadoghq.com" {
		t.Errorf("last component = %q, want www.datadoghq.com",
			rep.Components[len(rep.Components)-1].Name)
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %d, want the two recent fixture incidents", len(rep.Incidents))
	}
	for _, inc := range rep.Incidents {
		if inc.ResolvedAt == nil || inc.Status != "resolved" {
			t.Errorf("incident %q = %+v, want resolved with a time", inc.SourceID, inc)
		}
		if !strings.HasPrefix(inc.URL, url+"/") {
			t.Errorf("incident URL = %q, want under %s/", inc.URL, url)
		}
	}
	if rep.Incidents[0].Name != "Delayed Monitors Notifications" {
		t.Errorf("first incident = %q, want newest first", rep.Incidents[0].Name)
	}
}

func TestDatadogFetchUS2Gov(t *testing.T) {
	adapter, url := serve(t, fixture(t, "us2_gov.json"), http.StatusOK, "", nil)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "datadog-us2-fed", URL: url, Kind: KindDatadog,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.PageID != "85f6fbfd-7abe-4852-8063-8bedad6a7bce" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 38 {
		t.Errorf("components = %d, want 38", len(rep.Components))
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %d, want none because the page has no history", len(rep.Incidents))
	}
}

func TestDatadogMixedStates(t *testing.T) {
	adapter, url := serve(t, fixture(t, "mixed.json"), http.StatusOK, "", nil)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "datadog-mx1", URL: url, Kind: KindDatadog,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the worst component and notice", rep.Global)
	}

	// Top-level components sort by position and groups are flattened with their
	// parent's name as the group.
	if len(rep.Components) != 8 {
		t.Fatalf("components = %d, want 8 flattened rows", len(rep.Components))
	}
	order := []string{
		"c-infra", "c-apm", "c-logs", "c-web", "c-maint", "c-new", "c-child-ok", "c-child-bad",
	}
	for i, id := range order {
		if rep.Components[i].SourceID != id {
			t.Errorf("component %d = %q, want %q", i, rep.Components[i].SourceID, id)
		}
		if rep.Components[i].Position != i+1 {
			t.Errorf("component %q position = %d, want %d", id, rep.Components[i].Position, i+1)
		}
	}
	wantHealth := map[string]adapters.Health{
		"c-apm":       adapters.HealthOK,
		"c-logs":      adapters.HealthDegraded,
		"c-infra":     adapters.HealthPartial,
		"c-web":       adapters.HealthMajor,
		"c-maint":     adapters.HealthMaintenance,
		"c-new":       adapters.HealthUnknown,
		"c-child-ok":  adapters.HealthOK,
		"c-child-bad": adapters.HealthDegraded,
	}
	for id, health := range wantHealth {
		component, ok := componentByID(rep.Components, id)
		if !ok {
			t.Errorf("component %q missing", id)
			continue
		}
		if component.Status != health {
			t.Errorf("component %q status = %q, want %q", id, component.Status, health)
		}
	}
	child, _ := componentByID(rep.Components, "c-child-bad")
	if child.Group != "Core Group" {
		t.Errorf("grouped child group = %q, want Core Group", child.Group)
	}
	top, _ := componentByID(rep.Components, "c-apm")
	if top.Group != "" {
		t.Errorf("top-level component group = %q, want empty", top.Group)
	}

	// Only the open and recent incidents/maintenances survive, newest first.
	if len(rep.Incidents) != 5 {
		t.Fatalf("incidents = %d, want 5: open + recent resolved + scheduled + in progress + recent completed", len(rep.Incidents))
	}
	if _, ok := incidentByID(rep.Incidents, "inc-ancient"); ok {
		t.Error("ancient incident was not filtered out")
	}
	open, ok := incidentByID(rep.Incidents, "inc-open")
	if !ok {
		t.Fatal("open incident missing")
	}
	if open.Status != "investigating" || open.ResolvedAt != nil || open.Impact != "degraded" {
		t.Errorf("open incident = %+v", open)
	}
	if want := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC); !open.StartedAt.Equal(want) {
		t.Errorf("open incident started = %v, want %v", open.StartedAt, want)
	}
	if open.URL != url+"/inc-open" {
		t.Errorf("open incident URL = %q", open.URL)
	}

	resolved, ok := incidentByID(rep.Incidents, "inc-resolved")
	if !ok {
		t.Fatal("recent resolved incident missing")
	}
	if resolved.Status != "resolved" || resolved.ResolvedAt == nil || resolved.Impact != "major" {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if want := time.Date(2026, 12, 20, 11, 30, 0, 0, time.UTC); resolved.ResolvedAt == nil || !resolved.ResolvedAt.Equal(want) {
		t.Errorf("resolved incident end = %v, want %v", resolved.ResolvedAt, want)
	}

	scheduled, ok := incidentByID(rep.Incidents, "m-scheduled")
	if !ok {
		t.Fatal("scheduled maintenance missing")
	}
	if scheduled.Status != "scheduled" || scheduled.ResolvedAt != nil || scheduled.Impact != "maintenance" {
		t.Errorf("scheduled maintenance = %+v", scheduled)
	}
	if scheduled.URL != url+"/maintenances/m-scheduled" {
		t.Errorf("scheduled maintenance URL = %q", scheduled.URL)
	}
	if want := time.Date(2027, 1, 5, 2, 0, 0, 0, time.UTC); !scheduled.StartedAt.Equal(want) {
		t.Errorf("scheduled maintenance start = %v, want %v", scheduled.StartedAt, want)
	}

	progress, ok := incidentByID(rep.Incidents, "m-progress")
	if !ok || progress.Status != "in_progress" || progress.ResolvedAt != nil {
		t.Errorf("in-progress maintenance = %+v", progress)
	}
	completed, ok := incidentByID(rep.Incidents, "m-completed")
	if !ok || completed.Status != "completed" || completed.ResolvedAt == nil {
		t.Errorf("completed maintenance = %+v", completed)
	}
	if _, ok := incidentByID(rep.Incidents, "m-old"); ok {
		t.Error("old maintenance was not filtered out")
	}
}

func TestDatadogGlobalFollowsActiveNotice(t *testing.T) {
	payload := func(t *testing.T, raw string) []byte {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("bad test payload: %v", err)
		}
		out, _ := json.Marshal(m)
		return out
	}

	base := `{
		"id":"page","components":[
			{"id":"a","name":"APM","position":0,"status":"operational","type":"Component"},
			{"id":"b","name":"Logs","position":1,"status":"operational","type":"Component"}
		],
		"incidents":[
			{"id":"i1","title":"Trouble","currentStatus":"investigating","resolved":false,
			 "publishedDate":"2026-12-30T09:00:00Z",
			 "componentsAffected":[{"id":"a","name":"APM","status":"partial_outage"}]}
		]}`

	cases := []struct {
		name string
		body string
		want adapters.Health
	}{
		{"active incident with affected components", base, adapters.HealthPartial},
		{"resolved incident leaves components in charge", strings.Replace(base, `"currentStatus":"investigating","resolved":false`, `"currentStatus":"resolved","resolved":true,"resolvedDate":"2026-12-30T09:30:00Z"`, 1), adapters.HealthOK},
		{"active maintenance marks the page", `{
			"id":"page","components":[{"id":"a","name":"APM","position":0,"status":"operational"}],
			"maintenances":[{"id":"m1","title":"Work","currentStatus":"in_progress","startDate":"2026-12-30T09:00:00Z"}]}`, adapters.HealthMaintenance},
		{"scheduled maintenance does not mark the page", `{
			"id":"page","components":[{"id":"a","name":"APM","position":0,"status":"operational"}],
			"maintenances":[{"id":"m1","title":"Work","currentStatus":"scheduled","startDate":"2027-01-01T09:00:00Z"}]}`, adapters.HealthOK},
		{"degradations list is read too", `{
			"id":"page","components":[{"id":"a","name":"APM","position":0,"status":"operational"}],
			"degradations":[{"id":"d1","title":"Slow","currentStatus":"monitoring","resolved":false,
				"publishedDate":"2026-12-30T09:00:00Z",
				"componentsAffected":[{"id":"a","name":"APM","status":"degraded"}]}]}`, adapters.HealthDegraded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adapter, url := serve(t, payload(t, tc.body), http.StatusOK, "", nil)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.Global != tc.want {
				t.Errorf("Global = %q, want %q", rep.Global, tc.want)
			}
		})
	}
}

func TestDatadogFiltersComponentsButKeepsGlobal(t *testing.T) {
	adapter, url := serve(t, fixture(t, "us1.json"), http.StatusOK, "", nil)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: url, Include: []string{"apm", "MONITORS"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %d, want 2", len(rep.Components))
	}
	if rep.Components[0].Name != "APM" || rep.Components[1].Name != "Monitors" {
		t.Errorf("components = %+v", rep.Components)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok from the full list", rep.Global)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: url, Include: []string{"not-a-product"}})
	if err != nil {
		t.Fatalf("Fetch with unmatched include: %v", err)
	}
	if len(rep.Components) != 0 {
		t.Errorf("components = %+v, want none", rep.Components)
	}
}

func TestDatadogHTTPErrorsAndRetryAfter(t *testing.T) {
	cases := []struct {
		status int
		retry  string
		wait   time.Duration
	}{
		{http.StatusForbidden, "", 0},
		{http.StatusTooManyRequests, "90", 90 * time.Second},
		{http.StatusServiceUnavailable, "120", 2 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("status-%d", tc.status), func(t *testing.T) {
			adapter, url := serve(t, []byte(`<Error><Code>AccessDenied</Code></Error>`), tc.status, tc.retry, nil)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
			if err == nil {
				t.Fatal("Fetch returned no error")
			}
			if rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
			if rep.RetryAfter != tc.wait {
				t.Errorf("RetryAfter = %v, want %v", rep.RetryAfter, tc.wait)
			}
		})
	}
}

func TestDatadogRejectsNonDatadogDocument(t *testing.T) {
	cases := map[string]string{
		"not json":          `<html><body>temporarily unavailable</body></html>`,
		"empty object":      `{}`,
		"no components":     `{"id":"page","components":[]}`,
		"components absent": `{"id":"page"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			adapter, url := serve(t, []byte(body), http.StatusOK, "", nil)
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: url}); err == nil {
				t.Fatal("Fetch returned no error")
			}
		})
	}
}

func TestDatadogUsesEndpointOverride(t *testing.T) {
	var request http.Request
	adapter, url := serve(t, fixture(t, "us2_gov.json"), http.StatusOK, "", &request)

	if _, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: url, Endpoint: "/custom/config.json",
	}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if request.URL.Path != "/custom/config.json" {
		t.Errorf("request path = %q, want the endpoint override", request.URL.Path)
	}
}

func TestDatadogHealthVocabulary(t *testing.T) {
	cases := map[string]adapters.Health{
		"operational":          adapters.HealthOK,
		"degraded":             adapters.HealthDegraded,
		"degraded_performance": adapters.HealthDegraded,
		"partial_outage":       adapters.HealthPartial,
		"major_outage":         adapters.HealthMajor,
		"maintenance":          adapters.HealthMaintenance,
		"under_maintenance":    adapters.HealthMaintenance,
		"brand_new_state":      adapters.HealthUnknown,
		"":                     adapters.HealthUnknown,
	}
	for raw, want := range cases {
		if got := healthOf(raw); got != want {
			t.Errorf("healthOf(%q) = %q, want %q", raw, got, want)
		}
	}
}
