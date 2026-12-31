package googleaistudio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func responseOf(incidents ...[]any) []byte {
	list := make([]any, 0, len(incidents))
	for _, incident := range incidents {
		list = append(list, incident)
	}
	body, err := json.Marshal([]any{[]any{list}})
	if err != nil {
		panic(err)
	}
	return body
}

func updateAt(status byte, seconds string) []any {
	return []any{int(status), "2026-12-31 00:00", []any{seconds}, "update"}
}

func serve(t *testing.T, incidents []byte, status int, retryAfter string, seen *http.Request, body *string) (*GoogleAIStudio, string) {
	t.Helper()
	page := fixture(t, "status.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/status":
			rendered := strings.ReplaceAll(string(page), "https://alkalimakersuite-pa.clients6.google.com", "http://"+r.Host)
			if body != nil {
				*body = rendered
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(rendered))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "MakerSuiteService/ListIncidentsHistory"):
			if seen != nil {
				*seen = *r
				if b, err := io.ReadAll(r.Body); err == nil {
					seen.Body = io.NopCloser(strings.NewReader(string(b)))
					seen.Header.Set("X-Test-Body", string(b))
				}
			}
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.Header().Set("Content-Type", "application/json+protobuf")
			w.WriteHeader(status)
			_, _ = w.Write(incidents)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return NewGoogleAIStudio(srv.Client()), srv.URL
}

func componentByID(list []adapters.ComponentStatus, id string) (adapters.ComponentStatus, bool) {
	for _, component := range list {
		if component.SourceID == id {
			return component, true
		}
	}
	return adapters.ComponentStatus{}, false
}

func incidentByID(list []adapters.Incident, id string) (adapters.Incident, bool) {
	for _, incident := range list {
		if incident.SourceID == id {
			return incident, true
		}
	}
	return adapters.Incident{}, false
}

func TestGoogleAIStudioReadsTheStatusPage(t *testing.T) {
	var request http.Request
	body := ""
	adapter, base := serve(t, fixture(t, "incidents.json"), http.StatusOK, "", &request, &body)
	page := base + "/status"

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "google-ai-studio", URL: page, Kind: KindGoogleAIStudio,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if !strings.HasSuffix(request.URL.Path, "MakerSuiteService/ListIncidentsHistory") {
		t.Errorf("RPC path = %q", request.URL.Path)
	}
	if got := request.Header.Get("Content-Type"); got != "application/json+protobuf" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := request.Header.Get("X-Goog-Api-Key"); got != "AIzaSyTEST_DUMMY_KEY_000000000000000000" {
		t.Errorf("X-Goog-Api-Key = %q", got)
	}
	if got := request.Header.Get("Origin"); got != base {
		t.Errorf("Origin = %q, want %q", got, base)
	}
	if got := request.Header.Get("X-Test-Body"); got != "[]" {
		t.Errorf("RPC body = %q, want []", got)
	}
	if rep.PageID != pageID {
		t.Errorf("PageID = %q, want %q", rep.PageID, pageID)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 3 {
		t.Fatalf("components = %d, want 3", len(rep.Components))
	}
	wantNames := []string{"Gemini API", "Multimodal Live API", "Google AI Studio"}
	for i, component := range rep.Components {
		if component.Name != wantNames[i] || component.Status != adapters.HealthOK || component.Position != i+1 {
			t.Errorf("component %d = %+v", i, component)
		}
	}
	if len(rep.Incidents) != 65 {
		t.Fatalf("incidents = %d, want 65", len(rep.Incidents))
	}
	first, ok := incidentByID(rep.Incidents, "AIStudio-api-keys-outage-20261030")
	if !ok {
		t.Fatal("the newest incident is missing")
	}
	if first.Name != "Major outage affecting API key traffic in AI Studio" ||
		first.Status != "resolved" || first.Impact != "major" ||
		first.URL != page {
		t.Errorf("first incident = %+v", first)
	}
	wantStart := time.Date(2026, 10, 30, 11, 42, 0, 0, time.UTC)
	if !first.StartedAt.Equal(wantStart) {
		t.Errorf("started = %v, want %v", first.StartedAt, wantStart)
	}
	if first.ResolvedAt == nil || !first.ResolvedAt.Equal(time.Date(2026, 10, 30, 14, 18, 0, 0, time.UTC)) {
		t.Errorf("resolved = %v, want 2026-10-30 14:18 UTC", first.ResolvedAt)
	}
	if i := rep.Incidents[0]; i.StartedAt.Before(rep.Incidents[1].StartedAt) {
		t.Error("incidents are not newest first")
	}
	if want := time.Date(2026, 10, 30, 14, 18, 0, 0, time.UTC); !rep.SourceUpdatedAt.Equal(want) {
		t.Errorf("SourceUpdatedAt = %v, want %v", rep.SourceUpdatedAt, want)
	}
}

func TestGoogleAIStudioOpenIncidentsAndComponents(t *testing.T) {
	incidents := responseOf(
		[]any{"major-1", "API outage", 2, []any{updateAt(1, "1793500000")}, 1, []any{1, 3}},
		[]any{"minor-1", "Slow Build", 1, []any{
			updateAt(1, "1793490000"),
			updateAt(2, "1793493600"),
		}, 3, []any{3}},
		[]any{"done-1", "Old outage", 2, []any{
			updateAt(1, "1793400000"),
			updateAt(4, "1793403600"),
		}, 1, []any{1}},
	)
	adapter, base := serve(t, incidents, http.StatusOK, "", nil, nil)
	page := base + "/status"

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: page})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	want := map[string]adapters.Health{
		"gemini-api":          adapters.HealthMajor,
		"multimodal-live-api": adapters.HealthOK,
		"google-ai-studio":    adapters.HealthMajor,
	}
	for id, health := range want {
		component, ok := componentByID(rep.Components, id)
		if !ok || component.Status != health {
			t.Errorf("%s = %+v (found %v), want %q", id, component, ok, health)
		}
	}
	if len(rep.Incidents) != 3 {
		t.Fatalf("incidents = %d, want 3", len(rep.Incidents))
	}
	major, _ := incidentByID(rep.Incidents, "major-1")
	if major.Status != "investigating" || major.Impact != "major" || major.ResolvedAt != nil {
		t.Errorf("open major incident = %+v", major)
	}
	minor, _ := incidentByID(rep.Incidents, "minor-1")
	if minor.Status != "identified" || minor.Impact != "degraded" || minor.ResolvedAt != nil {
		t.Errorf("open minor incident = %+v", minor)
	}
	done, _ := incidentByID(rep.Incidents, "done-1")
	if done.Status != "resolved" || done.ResolvedAt == nil ||
		!done.ResolvedAt.Equal(time.Unix(1793403600, 0).UTC()) {
		t.Errorf("resolved incident = %+v", done)
	}
}

func TestGoogleAIStudioModerateOnlyIncidentIsPartial(t *testing.T) {
	incidents := responseOf(
		[]any{"moderate-1", "Build errors", 1, []any{
			updateAt(1, "1793490000"),
			updateAt(3, "1793493600"),
			[]any{5, "2026-12-31 01:00", []any{"1793497200"}, "still working"},
		}, 3, []any{3}},
	)
	adapter, base := serve(t, incidents, http.StatusOK, "", nil, nil)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base + "/status"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial", rep.Global)
	}
	studio, _ := componentByID(rep.Components, "google-ai-studio")
	if studio.Status != adapters.HealthPartial {
		t.Errorf("google-ai-studio = %q, want partial", studio.Status)
	}
	api, _ := componentByID(rep.Components, "gemini-api")
	if api.Status != adapters.HealthOK {
		t.Errorf("gemini-api = %q, want ok", api.Status)
	}
	incident := rep.Incidents[0]
	if incident.Status != "monitoring" || incident.Impact != "degraded" {
		t.Errorf("incident = %+v, want monitoring/degraded", incident)
	}
}

func TestGoogleAIStudioEmptyAndResolvedIncidents(t *testing.T) {
	for name, body := range map[string][]byte{
		"empty array":     []byte(`[]`),
		"empty wrapper":   []byte(`[[]]`),
		"empty incidents": []byte(`[[[]]]`),
		"null incidents":  []byte(`[[null]]`),
	} {
		t.Run(name, func(t *testing.T) {
			adapter, base := serve(t, body, http.StatusOK, "", nil, nil)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base + "/status"})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.Global != adapters.HealthOK || len(rep.Components) != 3 || len(rep.Incidents) != 0 {
				t.Errorf("report = %+v", rep)
			}
		})
	}

	incidents := responseOf(
		[]any{"done-1", "Old outage", 2, []any{
			updateAt(1, "1793400000"),
			updateAt(4, "1793403600"),
		}, 1, []any{1}},
	)
	adapter, base := serve(t, incidents, http.StatusOK, "", nil, nil)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base + "/status"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	for _, component := range rep.Components {
		if component.Status != adapters.HealthOK {
			t.Errorf("%s = %q, want ok", component.SourceID, component.Status)
		}
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].Status != "resolved" || rep.Incidents[0].ResolvedAt == nil {
		t.Errorf("incidents = %+v", rep.Incidents)
	}
}

func TestGoogleAIStudioUpdateWithoutStateAndMissingFields(t *testing.T) {
	incidents := responseOf(
		[]any{"update-1", "", 1, []any{
			updateAt(2, "1793490000"),
			updateAt(5, "1793493600"),
		}, 93, []any{93}},
		[]any{"bare", "No updates", 1, nil, 3, nil},
	)
	adapter, base := serve(t, incidents, http.StatusOK, "", nil, nil)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base + "/status"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial", rep.Global)
	}
	first, ok := incidentByID(rep.Incidents, "update-1")
	if !ok || first.Name != "Google AI Studio incident" || first.Status != "identified" {
		t.Errorf("update-1 = %+v (found %v)", first, ok)
	}
	bare, ok := incidentByID(rep.Incidents, "bare")
	if !ok || bare.Status != "investigating" {
		t.Errorf("bare = %+v (found %v)", bare, ok)
	}
	studio, _ := componentByID(rep.Components, "google-ai-studio")
	if studio.Status != adapters.HealthPartial {
		t.Errorf("google-ai-studio = %q, want partial from the incident without a service list", studio.Status)
	}
}

func TestGoogleAIStudioInclude(t *testing.T) {
	incidents := responseOf(
		[]any{"major-1", "API outage", 2, []any{updateAt(1, "1793500000")}, 1, []any{1}},
	)
	adapter, base := serve(t, incidents, http.StatusOK, "", nil, nil)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: base + "/status", Include: []string{"Google AI Studio"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].SourceID != "google-ai-studio" {
		t.Errorf("components = %+v", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the page's overall status", rep.Global)
	}
}

func fakePage(base, key string) string {
	config, _ := json.Marshal(map[string]string{"CoJqbf": base, "WIu0Nc": key})
	return `<html><head><script type="application/json" id="cfg">` + string(config) + `</script></head></html>`
}

func TestGoogleAIStudioCachesConfigForTTL(t *testing.T) {
	var mu sync.Mutex
	pageHits := 0
	pageBase := ""
	pageKey := ""
	rpcHits := map[string]int{}
	rpcKeys := map[string]string{}

	makeRPC := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			rpcHits[name]++
			rpcKeys[name] = r.Header.Get("X-Goog-Api-Key")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json+protobuf")
			_, _ = w.Write([]byte(`[[[]]]`))
		}))
	}
	rpcOne := makeRPC("one")
	t.Cleanup(rpcOne.Close)
	rpcTwo := makeRPC("two")
	t.Cleanup(rpcTwo.Close)

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pageHits++
		base, key := pageBase, pageKey
		mu.Unlock()
		_, _ = w.Write([]byte(fakePage(base, key)))
	}))
	t.Cleanup(pageSrv.Close)

	mu.Lock()
	pageBase, pageKey = rpcOne.URL, "key-one"
	mu.Unlock()

	adapter := NewGoogleAIStudio(pageSrv.Client())
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	adapter.now = func() time.Time { return now }
	target := adapters.Target{URL: pageSrv.URL + "/status"}

	for i := 0; i < 2; i++ {
		if _, err := adapter.Fetch(context.Background(), target); err != nil {
			t.Fatalf("Fetch %d: %v", i+1, err)
		}
	}
	mu.Lock()
	if pageHits != 1 || rpcHits["one"] != 2 || rpcKeys["one"] != "key-one" || rpcHits["two"] != 0 {
		t.Errorf("within TTL: page hits %d, rpc %v keys %v", pageHits, rpcHits, rpcKeys)
	}
	mu.Unlock()

	now = now.Add(23*time.Hour + 59*time.Minute)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch before expiry: %v", err)
	}
	mu.Lock()
	if pageHits != 1 || rpcHits["one"] != 3 {
		t.Errorf("before expiry: page hits %d, rpc %v", pageHits, rpcHits)
	}
	mu.Unlock()

	now = now.Add(2 * time.Minute)
	mu.Lock()
	pageBase, pageKey = rpcTwo.URL, "key-two"
	mu.Unlock()
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	mu.Lock()
	if pageHits != 2 || rpcHits["two"] != 1 || rpcKeys["two"] != "key-two" || rpcHits["one"] != 3 {
		t.Errorf("after expiry: page hits %d, rpc %v keys %v", pageHits, rpcHits, rpcKeys)
	}
	mu.Unlock()

	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch with refreshed config: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if pageHits != 2 || rpcHits["two"] != 2 {
		t.Errorf("after refreshed config: page hits %d, rpc %v", pageHits, rpcHits)
	}
}

func TestGoogleAIStudioStaleConfigGraceAndExpiryFailure(t *testing.T) {
	var mu sync.Mutex
	pageHits := 0
	failPage := false
	rpcHits := 0

	rpcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rpcHits++
		mu.Unlock()
		_, _ = w.Write([]byte(`[[[]]]`))
	}))
	t.Cleanup(rpcSrv.Close)

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pageHits++
		fail := failPage
		mu.Unlock()
		if fail {
			http.Error(w, "upstream error", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(fakePage(rpcSrv.URL, "key-one")))
	}))
	t.Cleanup(pageSrv.Close)

	target := adapters.Target{URL: pageSrv.URL + "/status"}
	adapter := NewGoogleAIStudio(pageSrv.Client())
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	adapter.now = func() time.Time { return now }

	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	mu.Lock()
	failPage = true
	mu.Unlock()

	now = now.Add(configTTL + time.Minute)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch within stale grace should use the cached config: %v", err)
	}
	mu.Lock()
	if pageHits != 2 || rpcHits != 2 {
		t.Errorf("within grace: page hits %d, rpc hits %d", pageHits, rpcHits)
	}
	mu.Unlock()

	now = now.Add(configStaleGrace + time.Second)
	rep, err := adapter.Fetch(context.Background(), target)
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("expired stale config error = %v, want HTTP 500", err)
	}
	if rep.HTTPStatus != http.StatusInternalServerError {
		t.Errorf("HTTPStatus = %d, want 500", rep.HTTPStatus)
	}

	fresh := NewGoogleAIStudio(pageSrv.Client())
	if _, err := fresh.Fetch(context.Background(), target); err == nil {
		t.Error("a fresh adapter should fail when the page cannot be read")
	}
}

func TestGoogleAIStudioRefetchesConfigOnAuthFailure(t *testing.T) {
	var mu sync.Mutex
	pageHits := 0
	pageKey := "key-one"
	rpcKey := "key-one"
	var seenKeys []string

	rpcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		key := r.Header.Get("X-Goog-Api-Key")
		seenKeys = append(seenKeys, key)
		want := rpcKey
		mu.Unlock()
		if key != want {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`[7,"Permission denied"]`))
			return
		}
		_, _ = w.Write([]byte(`[[[]]]`))
	}))
	t.Cleanup(rpcSrv.Close)

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pageHits++
		key := pageKey
		mu.Unlock()
		_, _ = w.Write([]byte(fakePage(rpcSrv.URL, key)))
	}))
	t.Cleanup(pageSrv.Close)

	adapter := NewGoogleAIStudio(pageSrv.Client())
	adapter.now = func() time.Time { return time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC) }
	target := adapters.Target{URL: pageSrv.URL + "/status"}

	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	mu.Lock()
	pageKey, rpcKey = "key-two", "key-two"
	mu.Unlock()

	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch with rotated key: %v", err)
	}
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch with refreshed key: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if pageHits != 2 {
		t.Errorf("page hits = %d, want 2", pageHits)
	}
	want := []string{"key-one", "key-one", "key-two", "key-two"}
	if len(seenKeys) != len(want) {
		t.Fatalf("RPC keys = %v, want %v", seenKeys, want)
	}
	for i := range want {
		if seenKeys[i] != want[i] {
			t.Errorf("RPC key %d = %q, want %q", i, seenKeys[i], want[i])
		}
	}
}

func TestGoogleAIStudioErrors(t *testing.T) {
	adapter, base := serve(t, []byte(`{}`), http.StatusOK, "", nil, nil)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: base + "/status"})
	if err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("malformed RPC body error = %v", err)
	}
	if rep.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
	}

	limited, limitedBase := serve(t, []byte(`{}`), http.StatusTooManyRequests, "45", nil, nil)
	rep, err = limited.Fetch(context.Background(), adapters.Target{URL: limitedBase + "/status"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Errorf("429 error = %v", err)
	}
	if rep.HTTPStatus != http.StatusTooManyRequests || rep.RetryAfter != 45*time.Second {
		t.Errorf("429 report = %+v, want status 429 and 45s retry", rep)
	}

	denied, deniedBase := serve(t, []byte(`[7,"Permission denied"]`), http.StatusForbidden, "", nil, nil)
	rep, err = denied.Fetch(context.Background(), adapters.Target{URL: deniedBase + "/status"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || rep.HTTPStatus != http.StatusForbidden {
		t.Errorf("403 = report %+v error %v", rep, err)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "example.com/status"}); err == nil {
		t.Error("a target without scheme or host should fail")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`<html><body>no config</body></html>`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	noConfig := NewGoogleAIStudio(srv.Client())
	if _, err := noConfig.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status"}); err == nil ||
		!strings.Contains(err.Error(), "no RPC config") {
		t.Errorf("missing config error = %v", err)
	}
}
