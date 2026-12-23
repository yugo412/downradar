package navercloud

import (
	"context"
	"encoding/json"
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

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return body
}

type testServer struct {
	*httptest.Server
	hits map[string]*atomic.Int32
}

func newTestServer(t *testing.T, products, catalog, active, resolved []byte) (*testServer, *NaverCloud) {
	t.Helper()
	hits := map[string]*atomic.Int32{
		statusProductsPath: {},
		catalogPath:        {},
		"active":           {},
		"resolved":         {},
	}
	ts := &testServer{hits: hits}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/serviceStatus") {
		case statusProductsPath:
			hits[statusProductsPath].Add(1)
			_, _ = w.Write(products)
		case catalogPath:
			hits[catalogPath].Add(1)
			_, _ = w.Write(catalog)
		case troublePath:
			codes := r.URL.Query()["treatmentTypeCodeList"]
			activeQuery := false
			for _, code := range codes {
				if code == "RESOLVED" {
					activeQuery = false
					break
				}
				activeQuery = true
			}
			if activeQuery {
				hits["active"].Add(1)
				_, _ = w.Write(active)
			} else {
				hits["resolved"].Add(1)
				_, _ = w.Write(resolved)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	adapter := &NaverCloud{
		client:     ts.Client(),
		eventTTL:   time.Minute,
		catalogTTL: 10 * time.Minute,
		now:        time.Now,
		cache:      map[string]cachedResponse{},
	}
	return ts, adapter
}

func TestNaverCloudFetchRegionFromEndpoint(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "products.json"),
		fixture(t, "catalog.json"),
		fixture(t, "trouble_active.json"),
		fixture(t, "trouble_resolved.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      ts.URL + "/serviceStatus",
		Endpoint: "KR",
		Kind:     KindNaverCloud,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.PageID != "www.ncloud.com/serviceStatus/KR" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 13 {
		t.Fatalf("components = %d, want 13", len(rep.Components))
	}
	byName := map[string]adapters.ComponentStatus{}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %s position = %d, want %d", c.Name, c.Position, i+1)
		}
		if strings.TrimSpace(c.Name) != c.Name || strings.TrimSpace(c.Group) != c.Group {
			t.Errorf("component has outer spaces: %+v", c)
		}
		byName[c.Name] = c
	}
	server := byName["Server"]
	if server.Group != "Compute" || server.Status != adapters.HealthMajor {
		t.Errorf("server = %+v", server)
	}
	vpc := byName["VPC (Virtual Private Cloud)"]
	if vpc.Group != "Networking" || vpc.Status != adapters.HealthPartial {
		t.Errorf("vpc = %+v", vpc)
	}
	if nas := byName["NAS"]; nas.Status != adapters.HealthOK || nas.Group != "Storage" {
		t.Errorf("nas = %+v, want ok in Storage", nas)
	}
	if portal := byName["Portal"]; portal.Group != "Portal" || portal.SourceID != "service-121" {
		t.Errorf("portal = %+v", portal)
	}
	if tibero := byName["Tibero"]; tibero.Group != "Database" {
		t.Errorf("tibero = %+v", tibero)
	}

	if len(rep.Incidents) != 4 {
		t.Fatalf("incidents = %+v, want two active and two resolved", rep.Incidents)
	}
	byID := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		byID[inc.SourceID] = inc
	}
	vm, ok := byID["naver-cloud:109"]
	if !ok {
		t.Fatalf("active incident missing: %+v", rep.Incidents)
	}
	if vm.Status != "investigating" || vm.Impact != "major" {
		t.Errorf("vm incident = %+v", vm)
	}
	// Naver's naked dashboard times are Korea Standard Time.
	if want := time.Date(2026, 12, 23, 2, 37, 0, 0, time.UTC); !vm.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", vm.StartedAt, want)
	}
	if vm.ResolvedAt != nil {
		t.Errorf("ResolvedAt = %v, want nil for an active incident", vm.ResolvedAt)
	}
	vpcIncident, ok := byID["naver-cloud:108"]
	if !ok || vpcIncident.Status != "monitoring" || vpcIncident.Impact != "partial" {
		t.Errorf("vpc incident = %+v", vpcIncident)
	}
	resolved, ok := byID["naver-cloud:7"]
	if !ok {
		t.Fatalf("resolved incident missing: %+v", rep.Incidents)
	}
	if resolved.Status != "resolved" || resolved.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if want := time.Date(2026, 11, 24, 10, 29, 0, 0, time.UTC); resolved.ResolvedAt == nil || !resolved.ResolvedAt.Equal(want) {
		t.Errorf("ResolvedAt = %v, want %v", resolved.ResolvedAt, want)
	}
	if resolved.URL != ts.URL+"/serviceStatus" {
		t.Errorf("URL = %q", resolved.URL)
	}
}

func TestNaverCloudRegionsFilterCatalog(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "products.json"),
		fixture(t, "catalog.json"),
		[]byte(`{"code":"SUCCESS","message":"ok","content":[],"success":true}`),
		[]byte(`{"code":"SUCCESS","message":"ok","content":[],"success":true}`),
	)

	cases := []struct {
		region  string
		want    int
		absent  string
		present string
	}{
		{"JP", 11, "SourceCommit", "CLOVA Chatbot"},
		{"SGN", 11, "CLOVA Chatbot", "SourceCommit"},
		{"USWN", 8, "GPU Server", "SSD Server"},
		{"HK", 4, "NAS", "Server"},
		{"DEN", 8, "VPC (Virtual Private Cloud)", "NAS"},
		{"SG", 11, "CLOVA Chatbot", "SourceCommit"},
		{"us", 8, "GPU Server", "SSD Server"},
	}
	for _, tc := range cases {
		t.Run(tc.region, func(t *testing.T) {
			rep, err := adapter.Fetch(context.Background(), adapters.Target{
				URL:      ts.URL + "/serviceStatus",
				Endpoint: tc.region,
			})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if len(rep.Components) != tc.want {
				t.Fatalf("components = %d, want %d", len(rep.Components), tc.want)
			}
			names := map[string]bool{}
			for _, c := range rep.Components {
				names[c.Name] = true
			}
			if names[tc.absent] {
				t.Errorf("%q should not be in %s", tc.absent, tc.region)
			}
			if !names[tc.present] {
				t.Errorf("%q should be in %s", tc.present, tc.region)
			}
			if rep.Global != adapters.HealthOK {
				t.Errorf("Global = %q, want ok", rep.Global)
			}
		})
	}
}

func TestNaverCloudHonoursIncludeAndURLRegion(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "products.json"),
		fixture(t, "catalog.json"),
		fixture(t, "trouble_active.json"),
		fixture(t, "trouble_resolved.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:     ts.URL + "/serviceStatus?region=JP",
		Include: []string{"  server ", "VPC (Virtual Private Cloud)"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %+v, want 2", rep.Components)
	}
	for _, c := range rep.Components {
		if c.Name != "Server" && c.Name != "VPC (Virtual Private Cloud)" {
			t.Errorf("unexpected component %q", c.Name)
		}
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if rep.PageID != "www.ncloud.com/serviceStatus/JP" {
		t.Errorf("PageID = %q", rep.PageID)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL: ts.URL + "/serviceStatus#KR",
	})
	if err != nil {
		t.Fatalf("Fetch from fragment: %v", err)
	}
	if rep.PageID != "www.ncloud.com/serviceStatus/KR" {
		t.Errorf("PageID = %q", rep.PageID)
	}
}

func TestNaverCloudRegionSelectionErrors(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "products.json"),
		fixture(t, "catalog.json"),
		fixture(t, "trouble_active.json"),
		fixture(t, "trouble_resolved.json"),
	)

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/serviceStatus"}); err == nil {
		t.Error("Fetch without a region should fail")
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      ts.URL + "/serviceStatus",
		Endpoint: "MARS",
	}); err == nil {
		t.Error("Fetch with an unknown region should fail")
	}
}

func TestNaverCloudErrors(t *testing.T) {
	ok := []byte(`{"code":"SUCCESS","message":"ok","content":[],"success":true}`)

	t.Run("non 200", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer server.Close()
		adapter := &NaverCloud{
			client: server.Client(), eventTTL: time.Minute, catalogTTL: time.Minute,
			now: time.Now, cache: map[string]cachedResponse{},
		}
		rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: server.URL + "/serviceStatus", Endpoint: "KR"})
		if err == nil {
			t.Fatal("Fetch should fail on 429")
		}
		if rep.HTTPStatus != http.StatusTooManyRequests || rep.RetryAfter != 120*time.Second {
			t.Errorf("report = %+v", rep)
		}
	})

	t.Run("api failure code", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"code":"UNKNOWN_EXCEPTION","content":null,"message":null,"success":false}`))
		}))
		defer server.Close()
		adapter := &NaverCloud{
			client: server.Client(), eventTTL: time.Minute, catalogTTL: time.Minute,
			now: time.Now, cache: map[string]cachedResponse{},
		}
		if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: server.URL + "/serviceStatus", Endpoint: "KR"}); err == nil {
			t.Fatal("Fetch should fail on a failure code")
		}
	})

	t.Run("bad json", func(t *testing.T) {
		ts, adapter := newTestServer(t, []byte("not json"), fixture(t, "catalog.json"), ok, ok)
		if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/serviceStatus", Endpoint: "KR"}); err == nil {
			t.Fatal("Fetch should fail on invalid json")
		}
	})

	t.Run("empty products", func(t *testing.T) {
		ts, adapter := newTestServer(t, ok, fixture(t, "catalog.json"), ok, ok)
		if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/serviceStatus", Endpoint: "KR"}); err == nil {
			t.Fatal("Fetch should fail on an empty product list")
		}
	})

	t.Run("empty catalog", func(t *testing.T) {
		ts, adapter := newTestServer(t, fixture(t, "products.json"), []byte("[]"), ok, ok)
		if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ts.URL + "/serviceStatus", Endpoint: "KR"}); err == nil {
			t.Fatal("Fetch should fail on an empty catalog")
		}
	})

	t.Run("missing scheme", func(t *testing.T) {
		adapter := &NaverCloud{client: http.DefaultClient, now: time.Now, cache: map[string]cachedResponse{}}
		if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "ncloud.com/serviceStatus", Endpoint: "KR"}); err == nil {
			t.Fatal("Fetch should fail on a URL without a scheme")
		}
	})
}

func TestNaverCloudCacheSharedAndSingleflight(t *testing.T) {
	var productsHits atomic.Int32
	var catalogHits atomic.Int32
	var troubleHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(10 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/serviceStatus") {
		case statusProductsPath:
			productsHits.Add(1)
			_, _ = w.Write(fixture(t, "products.json"))
		case catalogPath:
			catalogHits.Add(1)
			_, _ = w.Write(fixture(t, "catalog.json"))
		case troublePath:
			troubleHits.Add(1)
			_, _ = w.Write([]byte(`{"code":"SUCCESS","message":"ok","content":[],"success":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	now := time.Now()
	adapter := &NaverCloud{
		client: server.Client(), eventTTL: time.Minute, catalogTTL: 10 * time.Minute,
		now: func() time.Time { return now }, cache: map[string]cachedResponse{},
	}

	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for _, region := range []string{"KR", "JP", "SGN", "USWN", "HK", "DEN"} {
		wg.Add(1)
		go func(region string) {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{
				URL: server.URL + "/serviceStatus", Endpoint: region,
			}); err != nil {
				errs <- err
			}
		}(region)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Fetch: %v", err)
	}
	if got := productsHits.Load(); got != 1 {
		t.Errorf("product hits = %d, want 1 shared download", got)
	}
	if got := catalogHits.Load(); got != 1 {
		t.Errorf("catalog hits = %d, want 1 shared download", got)
	}
	if got := troubleHits.Load(); got != 12 {
		t.Errorf("trouble hits = %d, want 12 (two per region)", got)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: server.URL + "/serviceStatus", Endpoint: "KR",
	}); err != nil {
		t.Fatalf("Fetch within TTL: %v", err)
	}
	if got := productsHits.Load(); got != 1 {
		t.Errorf("product hits within TTL = %d, want 1", got)
	}
	if got := troubleHits.Load(); got != 12 {
		t.Errorf("trouble hits within TTL = %d, want 12", got)
	}

	now = now.Add(2 * time.Minute)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: server.URL + "/serviceStatus", Endpoint: "KR",
	}); err != nil {
		t.Fatalf("Fetch after event TTL: %v", err)
	}
	if got := productsHits.Load(); got != 1 {
		t.Errorf("product hits after event TTL = %d, want 1 catalog still cached", got)
	}
	if got := troubleHits.Load(); got != 14 {
		t.Errorf("trouble hits after event TTL = %d, want 14", got)
	}
}

func TestNaverCloudHealthMapping(t *testing.T) {
	if h, live := troubleState(trouble{TroubleTypeCode: "FATAL", Timelines: []timeline{{TreatmentTypeCode: "DETECTED"}}}); !live || h != adapters.HealthMajor {
		t.Errorf("FATAL = %q live=%t", h, live)
	}
	if h, live := troubleState(trouble{TroubleTypeCode: "PARTIAL", Timelines: []timeline{{TreatmentTypeCode: "IN_RECOVERY"}}}); !live || h != adapters.HealthPartial {
		t.Errorf("PARTIAL = %q live=%t", h, live)
	}
	if h, live := troubleState(trouble{TroubleTypeCode: "PARTIAL", Timelines: []timeline{{TreatmentTypeCode: "RESOLVED"}}}); live || h != adapters.HealthOK {
		t.Errorf("RESOLVED = %q live=%t", h, live)
	}
	if h, live := troubleState(trouble{TroubleTypeCode: "OTHER", Timelines: []timeline{{TreatmentTypeCode: "DETECTED"}}}); !live || h != adapters.HealthUnknown {
		t.Errorf("unknown type = %q live=%t", h, live)
	}
}

func TestNaverCloudResponseEnvelopeShape(t *testing.T) {
	// The live trouble endpoint answers with success:true and a code string;
	// the product envelope does too. Guard the fixture shape stays honest.
	var page envelope[product]
	if err := json.Unmarshal(fixture(t, "products.json"), &page); err != nil {
		t.Fatalf("products fixture is not a wrapped envelope: %v", err)
	}
}
