package kenari

import (
	"context"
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

func fixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, page string, status int, retryAfter string) (*Kenari, string, *string) {
	t.Helper()
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, page)
	}))
	t.Cleanup(srv.Close)
	return NewKenari(srv.Client()), srv.URL, &query
}

func pageWith(hero, rows string, extra string) string {
	return `<!doctype html><html><body><div class="wrap">` +
		`<section class="hero b-` + hero + `"><h1>kenari API status</h1></section>` +
		`<details class="group" data-group><summary><span class="gn"><b>Provider</b></span></summary>` +
		`<div class="rows">` + rows + `</div></details>` + extra +
		`</div></body></html>`
}

func freeGroup(rows string) string {
	return `<div class="freewrap"><details class="group free" data-group>` +
		`<summary><h2>Free models (2)</h2></summary>` +
		`<div class="panel rows">` + rows + `</div></details></div>`
}

func modelRow(id, dot, title, label string) string {
	w := ""
	if label != "" {
		w = `<span class="w">` + label + `</span>`
	}
	return `<div class="mrow" data-id="` + id + `" data-q="` + id + `">` +
		`<span class="mid">` + id + `</span>` +
		`<span class="st" title="` + title + `"><i class="dot ` + dot + `" aria-hidden="true"></i>` + w + `</span>` +
		`<div class="strip"></div></div>`
}

func TestKenariReadsThePage(t *testing.T) {
	adapter, url, query := serve(t, fixture(t, "page.html"), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "kenari", URL: url, Endpoint: "/", Kind: KindKenari,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if *query != "lang=en" {
		t.Errorf("request query = %q, want lang=en", *query)
	}
	if rep.PageID != pageID {
		t.Errorf("PageID = %q, want %q", rep.PageID, pageID)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok from the hero", rep.Global)
	}
	if !rep.SourceUpdatedAt.IsZero() {
		t.Errorf("SourceUpdatedAt = %v, want zero: the page has no usable timestamp", rep.SourceUpdatedAt)
	}
	if len(rep.Raw) == 0 {
		t.Error("Raw is empty")
	}

	if len(rep.Components) != 125 {
		t.Fatalf("components = %d, want 117 paid plus 8 free", len(rep.Components))
	}
	groups := make(map[string]int)
	statuses := make(map[adapters.Health]int)
	for _, component := range rep.Components {
		groups[component.Group]++
		statuses[component.Status]++
	}
	if len(groups) != 24 {
		t.Errorf("groups = %d, want 23 provider groups plus Free models", len(groups))
	}
	if groups["Free models"] != 8 {
		t.Errorf("Free models = %d, want 8", groups["Free models"])
	}
	if groups["DeepSeek"] != 6 {
		t.Errorf("DeepSeek = %d, want 6", groups["DeepSeek"])
	}
	if statuses[adapters.HealthOK] != 115 || statuses[adapters.HealthPartial] != 8 ||
		statuses[adapters.HealthDegraded] != 1 || statuses[adapters.HealthMajor] != 1 {
		t.Errorf("statuses = %v, want 115 ok, 8 partial, 1 degraded and 1 major", statuses)
	}

	want := []struct {
		id     string
		group  string
		status adapters.Health
		note   string
	}{
		{"deepseek-v4-1-flash-1017", "DeepSeek", adapters.HealthOK, "normal"},
		{"claude-opus-4-7", "Anthropic", adapters.HealthOK, "low traffic is not a fault"},
		{"qwen3-8-flash", "Qwen", adapters.HealthPartial, "some requests fail"},
		{"deepseek-v4-flash-0731", "DeepSeek", adapters.HealthDegraded, "slow"},
		{"glm-4-7-flash:free", "Free models", adapters.HealthMajor, "outage in the free group"},
	}
	for _, expected := range want {
		component, ok := componentByID(rep.Components, expected.id)
		if !ok {
			t.Errorf("component %q is missing (%s)", expected.id, expected.note)
			continue
		}
		if component.Group != expected.group || component.Status != expected.status {
			t.Errorf("component %q = %q/%q, want %q/%q (%s)", expected.id,
				component.Group, component.Status, expected.group, expected.status, expected.note)
		}
	}
	if rep.Components[0].Position != 1 || rep.Components[len(rep.Components)-1].Position != 125 {
		t.Errorf("positions = %d..%d, want 1..125",
			rep.Components[0].Position, rep.Components[len(rep.Components)-1].Position)
	}
}

func TestKenariOverallComesFromTheHero(t *testing.T) {
	for _, tc := range []struct {
		hero string
		want adapters.Health
	}{
		{"g", adapters.HealthOK},
		{"a", adapters.HealthDegraded},
		{"r", adapters.HealthMajor},
		{"x", adapters.HealthUnknown},
	} {
		t.Run(tc.hero, func(t *testing.T) {
			page := pageWith(tc.hero, modelRow("model", "g", "Operational", ""), "")
			adapter, url, _ := serve(t, page, http.StatusOK, "")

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

func TestKenariFreeModelsDoNotChangeTheOverall(t *testing.T) {
	page := pageWith("g", modelRow("paid-model", "g", "Operational", ""),
		freeGroup(modelRow("free-a:free", "a", "Some requests fail", "Partly failing")+
			modelRow("free-b:free", "r", "Most requests fail", "Outage")))

	adapter, url, _ := serve(t, page, http.StatusOK, "")
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok from the hero even with failing free models", rep.Global)
	}
	component, ok := componentByID(rep.Components, "free-b:free")
	if !ok || component.Group != "Free models" || component.Status != adapters.HealthMajor {
		t.Errorf("free model = %+v, want a major component in Free models", component)
	}
}

func TestKenariStatusVocabulary(t *testing.T) {
	rows := []string{
		modelRow("green", "g", "Operational", ""),
		modelRow("low-traffic", "n", "Low traffic in the last hour", ""),
		modelRow("slow-en", "a", "Slower than usual", "Slow"),
		modelRow("slow-id", "a", "Lebih lambat dari biasanya", "Lambat"),
		modelRow("failing-en", "a", "Some requests fail", "Partly failing"),
		modelRow("failing-id", "a", "Sebagian permintaan gagal", "Sebagian gagal"),
		modelRow("outage", "r", "Most requests fail", "Outage"),
		modelRow("odd", "z", "Something else", ""),
	}
	page := pageWith("g", strings.Join(rows, ""), "")
	adapter, url, _ := serve(t, page, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	want := map[string]adapters.Health{
		"green":       adapters.HealthOK,
		"low-traffic": adapters.HealthOK,
		"slow-en":     adapters.HealthDegraded,
		"slow-id":     adapters.HealthDegraded,
		"failing-en":  adapters.HealthPartial,
		"failing-id":  adapters.HealthPartial,
		"outage":      adapters.HealthMajor,
		"odd":         adapters.HealthUnknown,
	}
	for id, health := range want {
		component, ok := componentByID(rep.Components, id)
		if !ok {
			t.Errorf("component %q is missing", id)
			continue
		}
		if component.Status != health {
			t.Errorf("component %q status = %q, want %q", id, component.Status, health)
		}
	}
}

func TestKenariStalePageIsUnknown(t *testing.T) {
	rows := modelRow("ok", "g", "Operational", "") +
		modelRow("down", "r", "Most requests fail", "Outage")
	page := pageWith("g", rows, "")
	page = strings.Replace(page, `<div class="wrap">`, `<div class="wrap" data-stale>`, 1)

	adapter, url, _ := serve(t, page, http.StatusOK, "")
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthUnknown {
		t.Errorf("Global = %q, want unknown while the page is stale", rep.Global)
	}
	for _, component := range rep.Components {
		if component.Status != adapters.HealthUnknown {
			t.Errorf("component %q = %q, want unknown while the page is stale",
				component.SourceID, component.Status)
		}
	}
}

func TestKenariFiltersComponentsButKeepsTheOverall(t *testing.T) {
	adapter, url, _ := serve(t, fixture(t, "page.html"), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: url, Include: []string{"deepseek-v4-pro"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].SourceID != "deepseek-v4-pro" {
		t.Fatalf("components = %+v, want only deepseek-v4-pro", rep.Components)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want the hero status", rep.Global)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL: url, Include: []string{"not-a-model"},
	})
	if err != nil {
		t.Fatalf("Fetch with no matching include: %v", err)
	}
	if len(rep.Components) != 0 {
		t.Errorf("components = %+v, want none", rep.Components)
	}
}

func TestKenariReadsPartialRowsAsUnknown(t *testing.T) {
	rows := modelRow("good", "g", "Operational", "") +
		`<div class="mrow" data-id="without-dot"><span class="mid">without-dot</span>` +
		`<span class="st" title="No state"></span></div>` +
		`<div class="mrow"><span class="mid">without-id</span></div>`
	page := pageWith("g", rows, "")
	adapter, url, _ := serve(t, page, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %+v, want the two rows with an id", rep.Components)
	}
	component, ok := componentByID(rep.Components, "without-dot")
	if !ok || component.Status != adapters.HealthUnknown {
		t.Errorf("row without a dot = %+v, want unknown", component)
	}
}

func TestKenariReadsIncidentsWhenPresent(t *testing.T) {
	page := pageWith("g", modelRow("model", "g", "Operational", ""),
		`<section><h2 class="sec">Incident history</h2>`+
			`<div class="irow"><div class="itop"><div class="ititle">Elevated errors</div>`+
			`<span class="ist open">Investigating</span></div>`+
			`<p class="ibody">Some requests fail.</p>`+
			`<div class="imeta"><time datetime="2027-01-02T03:04:05Z">2 Jan</time></div></div>`+
			`<div class="irow"><div class="itop"><div class="ititle">Slow responses</div>`+
			`<span class="ist">Resolved</span></div>`+
			`<div class="imeta"><time datetime="2027-01-01T01:00:00Z">1 Jan</time>`+
			`<time datetime="2027-01-01T02:00:00Z">1 Jan</time></div></div></section>`)

	adapter, url, _ := serve(t, page, http.StatusOK, "")
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want two", rep.Incidents)
	}
	open := rep.Incidents[0]
	if open.Name != "Elevated errors" || open.Status != "investigating" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v", open)
	}
	if want := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC); !open.StartedAt.Equal(want) {
		t.Errorf("open incident started = %v, want %v", open.StartedAt, want)
	}
	resolved := rep.Incidents[1]
	if resolved.Status != "resolved" || resolved.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if want := time.Date(2027, 1, 1, 2, 0, 0, 0, time.UTC); resolved.ResolvedAt == nil || !resolved.ResolvedAt.Equal(want) {
		t.Errorf("resolved incident end = %v, want %v", resolved.ResolvedAt, want)
	}
}

func TestKenariIgnoresAnEmptyIncidentSection(t *testing.T) {
	page := pageWith("g", modelRow("model", "g", "Operational", ""),
		`<section><h2 class="sec">Incident history</h2><p class="empty">No incidents in the last 30 days.</p></section>`)
	adapter, url, _ := serve(t, page, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none", rep.Incidents)
	}
}

func TestKenariRejectsAPageWithoutAnOverall(t *testing.T) {
	page := `<html><body><details class="group" data-group><summary><b>Provider</b></summary>` +
		`<div class="rows">` + modelRow("model", "g", "Operational", "") + `</div></details></body></html>`
	adapter, url, _ := serve(t, page, http.StatusOK, "")

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: url}); err == nil {
		t.Fatal("Fetch returned no error for a page without a hero")
	}
}

func TestKenariRejectsAPageWithoutModels(t *testing.T) {
	page := `<html><body><section class="hero b-g"><h1>kenari API status</h1></section></body></html>`
	adapter, url, _ := serve(t, page, http.StatusOK, "")

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: url}); err == nil {
		t.Fatal("Fetch returned no error for a page without models")
	}
}

func TestKenariReportsHTTPErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		retryAfter string
		wantWait   time.Duration
	}{
		{"forbidden", http.StatusForbidden, "", 0},
		{"rate limited", http.StatusTooManyRequests, "90", 90 * time.Second},
		{"unavailable", http.StatusServiceUnavailable, "120", 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter, url, _ := serve(t, "busy", tc.status, tc.retryAfter)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: url})
			if err == nil {
				t.Fatal("Fetch returned no error")
			}
			if rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
			if rep.RetryAfter != tc.wantWait {
				t.Errorf("RetryAfter = %v, want %v", rep.RetryAfter, tc.wantWait)
			}
		})
	}
}

func TestKenariBuildsThePageURL(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target adapters.Target
		want   string
	}{
		{
			name:   "vendor url and default endpoint",
			target: adapters.Target{URL: "https://status.kenari.id"},
			want:   "https://status.kenari.id/?lang=en",
		},
		{
			name:   "endpoint path",
			target: adapters.Target{URL: "https://status.kenari.id/", Endpoint: "/status"},
			want:   "https://status.kenari.id/status?lang=en",
		},
		{
			name:   "absolute endpoint wins",
			target: adapters.Target{URL: "https://example.test", Endpoint: "https://status.kenari.id/?lang=id"},
			want:   "https://status.kenari.id/?lang=id",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pageURL(tc.target)
			if err != nil {
				t.Fatalf("pageURL: %v", err)
			}
			if got != tc.want {
				t.Errorf("pageURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func componentByID(components []adapters.ComponentStatus, id string) (adapters.ComponentStatus, bool) {
	for _, component := range components {
		if component.SourceID == id {
			return component, true
		}
	}
	return adapters.ComponentStatus{}, false
}
