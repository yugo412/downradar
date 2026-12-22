package aws

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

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

func newTestServer(t *testing.T, services, current, history []byte) (*testServer, *AWS) {
	t.Helper()
	hits := map[string]*atomic.Int32{
		"/services.json":      {},
		"/currentevents":      {},
		"/historyevents.json": {},
	}
	ts := &testServer{hits: hits}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counter, ok := hits[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		counter.Add(1)
		if r.Header.Get("User-Agent") == "" {
			t.Error("empty User-Agent")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/services.json":
			_, _ = w.Write(services)
		case "/currentevents":
			_, _ = w.Write(current)
		case "/historyevents.json":
			_, _ = w.Write(history)
		}
	}))
	t.Cleanup(ts.Close)
	adapter := &AWS{
		client:      ts.Client(),
		url:         ts.URL + "/currentevents",
		servicesURL: ts.URL + "/services.json",
		historyURL:  ts.URL + "/historyevents.json",
		ttl:         time.Minute,
		catalogTTL:  10 * time.Minute,
		historyTTL:  10 * time.Minute,
		now:         time.Now,
		cache:       map[string]cachedResponse{},
	}
	return ts, adapter
}

func TestAWSReadsRegionCatalogAndCurrentEvents(t *testing.T) {
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "currentevents_utf16.json"),
		fixture(t, "historyevents.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      "https://health.aws.amazon.com/health/status",
		Endpoint: "me-central-1",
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
	if len(rep.Components) != 130 {
		t.Fatalf("components = %d, want 130", len(rep.Components))
	}
	byID := map[string]adapters.ComponentStatus{}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %s position = %d, want %d", c.Name, c.Position, i+1)
		}
		if c.Name == "" || c.SourceID == "" || c.Group == "" {
			t.Errorf("component has empty field: %+v", c)
		}
		if strings.TrimSpace(c.Name) != c.Name {
			t.Errorf("component name has outer spaces: %q", c.Name)
		}
		byID[c.SourceID] = c
	}
	ec2, ok := byID["ec2-me-central-1"]
	if !ok {
		t.Fatal("ec2-me-central-1 missing")
	}
	if ec2.Name != "Amazon Elastic Compute Cloud" || ec2.Group != "Compute" || ec2.Status != adapters.HealthMajor {
		t.Errorf("ec2 component = %+v", ec2)
	}
	// The live event lists a few services as current 0 even though they are
	// in the impacted map; they must stay ok.
	if c, ok := byID["healthlake-me-central-1"]; ok && c.Status != adapters.HealthOK {
		t.Errorf("healthlake-me-central-1 = %q, want ok (current 0)", c.Status)
	}
	active := 0
	for _, inc := range rep.Incidents {
		if inc.Status == "active" {
			active++
			if !strings.Contains(inc.SourceID, "me-central-1") {
				t.Errorf("active incident for another region leaked: %+v", inc)
			}
			if inc.Impact != "UAE" {
				t.Errorf("impact = %q, want UAE", inc.Impact)
			}
			if inc.URL != incidentPage {
				t.Errorf("url = %q", inc.URL)
			}
		}
	}
	if active != 1 {
		t.Errorf("active incidents = %d, want 1", active)
	}
	if got := ts.hits["/services.json"].Load(); got != 1 {
		t.Errorf("services hits = %d, want 1", got)
	}
}

func TestAWSGlobalSelectionUsesGlobalRowsOnly(t *testing.T) {
	_, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "currentevents_utf16.json"),
		fixture(t, "historyevents.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "global"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 26 {
		t.Fatalf("components = %d, want 26", len(rep.Components))
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok while only regional events are open", rep.Global)
	}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	if c := byID["route53"]; c.Name != "Amazon Route 53" || c.Group != "Networking" || c.Status != adapters.HealthOK {
		t.Errorf("route53 = %+v", c)
	}
	// Global history events are included for the global selection.
	foundHistory := false
	for _, inc := range rep.Incidents {
		if strings.Contains(inc.SourceID, ":global:") {
			foundHistory = true
			if inc.Status != "resolved" {
				t.Errorf("global incident %s status = %q, want resolved", inc.SourceID, inc.Status)
			}
			if inc.ResolvedAt == nil {
				t.Errorf("global incident %s has no resolved time", inc.SourceID)
			}
		}
	}
	if !foundHistory {
		t.Error("no global history incidents returned")
	}
}

func TestAWSStatusMappingFromCurrentField(t *testing.T) {
	_, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "currentevents_synthetic.json"),
		[]byte(`{}`),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "us-east-1"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 238 {
		t.Fatalf("components = %d, want 238", len(rep.Components))
	}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	cases := map[string]adapters.Health{
		"ec2-us-east-1":        adapters.HealthPartial,
		"s3-us-east-1":         adapters.HealthDegraded,
		"cloudwatch-us-east-1": adapters.HealthOK,
		"lambda-us-east-1":     adapters.HealthOK,
	}
	for id, want := range cases {
		c, ok := byID[id]
		if !ok {
			t.Errorf("missing component %s", id)
			continue
		}
		if c.Status != want {
			t.Errorf("%s status = %q, want %q", id, c.Status, want)
		}
	}
	if rep.Global != adapters.HealthPartial {
		t.Errorf("Global = %q, want partial", rep.Global)
	}

	// The same synthetic event gives the global service a major status.
	globalRep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "global"})
	if err != nil {
		t.Fatalf("Fetch global: %v", err)
	}
	if globalRep.Global != adapters.HealthMajor {
		t.Errorf("global Global = %q, want major from route53", globalRep.Global)
	}
	for _, c := range globalRep.Components {
		if c.SourceID == "route53" && c.Status != adapters.HealthMajor {
			t.Errorf("route53 status = %q, want major", c.Status)
		}
	}
}

func TestAWSEndpointSelectionAndErrors(t *testing.T) {
	_, adapter := newTestServer(t,
		fixture(t, "services.json"),
		[]byte(`[]`),
		[]byte(`{}`),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "ap-southeast-3"})
	if err != nil {
		t.Fatalf("Fetch Jakarta: %v", err)
	}
	if len(rep.Components) != 130 {
		t.Errorf("Jakarta components = %d, want 130", len(rep.Components))
	}
	first := rep.Components[0]
	if first.Name != "AWS Certificate Manager" || first.SourceID != "certificatemanager-ap-southeast-3" || first.Position != 1 {
		t.Errorf("first Jakarta component = %+v", first)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://health.aws.amazon.com/health/status"}); err == nil || !strings.Contains(err.Error(), "no region") {
		t.Errorf("missing endpoint error = %v, want clear no-region error", err)
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "xx-nowhere-1"}); err == nil || !strings.Contains(err.Error(), "not in the service catalog") {
		t.Errorf("unknown endpoint error = %v, want not-in-catalog error", err)
	}
}

func TestAWSHealthMapping(t *testing.T) {
	cases := map[string]adapters.Health{
		"0": adapters.HealthOK,
		"1": adapters.HealthDegraded,
		"2": adapters.HealthPartial,
		"3": adapters.HealthMajor,
		"":  adapters.HealthUnknown,
		"9": adapters.HealthUnknown,
	}
	for raw, want := range cases {
		if got := statusHealth(raw); got != want {
			t.Errorf("statusHealth(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestAWSDecodesUTF16(t *testing.T) {
	body := []byte(`[{"date":"1772369485"}]`)
	units := utf16.Encode([]rune(string(body)))
	encoded := make([]byte, 2+len(units)*2)
	encoded[0], encoded[1] = 0xff, 0xfe
	for i, unit := range units {
		binary.LittleEndian.PutUint16(encoded[2+i*2:], unit)
	}

	decoded, err := decodeUTF16(encoded)
	if err != nil {
		t.Fatalf("decodeUTF16: %v", err)
	}
	var events []awsEvent
	if err := json.Unmarshal(decoded, &events); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if len(events) != 1 || events[0].Date != "1772369485" {
		t.Errorf("events = %+v", events)
	}

	big := make([]byte, 2+len(units)*2)
	big[0], big[1] = 0xfe, 0xff
	for i, unit := range units {
		binary.BigEndian.PutUint16(big[2+i*2:], unit)
	}
	decoded, err = decodeUTF16(big)
	if err != nil || string(decoded) != string(body) {
		t.Errorf("big endian decode = %q, %v", decoded, err)
	}
}

func TestAWSIncidentFiltering(t *testing.T) {
	_, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "currentevents_utf16.json"),
		fixture(t, "historyevents.json"),
	)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "us-east-1"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("us-east-1 Global = %q, want ok", rep.Global)
	}
	seen := map[string]bool{}
	for _, inc := range rep.Incidents {
		seen[inc.SourceID] = true
		if !strings.Contains(inc.SourceID, ":us-east-1:") {
			t.Errorf("incident for another region leaked: %+v", inc)
		}
		if inc.Status != "resolved" {
			t.Errorf("history incident status = %q, want resolved", inc.Status)
		}
		if inc.StartedAt.IsZero() {
			t.Errorf("history incident %s has zero start", inc.SourceID)
		}
		if inc.ResolvedAt == nil {
			t.Errorf("history incident %s has no resolved time", inc.SourceID)
		}
	}
	if len(rep.Incidents) == 0 {
		t.Fatal("no resolved us-east-1 history incidents returned")
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{Endpoint: "me-south-1"})
	if err != nil {
		t.Fatalf("Fetch me-south-1: %v", err)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].Status != "active" || rep.Incidents[0].Impact != "Bahrain" {
		t.Errorf("me-south-1 incidents = %+v", rep.Incidents)
	}
}

func TestAWSApiError(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/services.json" {
			_, _ = w.Write(fixture(t, "services.json"))
			return
		}
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`busy`))
	}))
	t.Cleanup(srv.Close)
	adapter := &AWS{
		client:      srv.Client(),
		url:         srv.URL + "/currentevents",
		servicesURL: srv.URL + "/services.json",
		historyURL:  srv.URL + "/historyevents.json",
		ttl:         time.Minute,
		catalogTTL:  time.Minute,
		historyTTL:  time.Minute,
		now:         time.Now,
		cache:       map[string]cachedResponse{},
	}

	rep, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "us-east-1"})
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

func TestAWSCacheSharesDownloadsAcrossRegions(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	ts, adapter := newTestServer(t,
		fixture(t, "services.json"),
		fixture(t, "currentevents_utf16.json"),
		fixture(t, "historyevents.json"),
	)
	adapter.now = func() time.Time { return now }

	for _, endpoint := range []string{"us-east-1", "ap-southeast-3", "global"} {
		if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: endpoint}); err != nil {
			t.Fatalf("Fetch %s: %v", endpoint, err)
		}
	}
	for path, want := range map[string]int32{
		"/services.json":      1,
		"/currentevents":      1,
		"/historyevents.json": 1,
	} {
		if got := ts.hits[path].Load(); got != want {
			t.Errorf("%s hits = %d, want %d", path, got, want)
		}
	}

	// Current events expire on their own TTL; catalog and history stay cached.
	now = now.Add(2 * time.Minute)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{Endpoint: "us-east-1"}); err != nil {
		t.Fatalf("Fetch after ttl: %v", err)
	}
	if got := ts.hits["/currentevents"].Load(); got != 2 {
		t.Errorf("currentevents hits = %d, want 2 after ttl", got)
	}
	if got := ts.hits["/services.json"].Load(); got != 1 {
		t.Errorf("services hits = %d, want 1", got)
	}
	if got := ts.hits["/historyevents.json"].Load(); got != 1 {
		t.Errorf("history hits = %d, want 1", got)
	}
}

func TestAWSCatalogServiceGroupsCoverEveryService(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "service_names.txt"))
	if err != nil {
		t.Fatalf("read service_names: %v", err)
	}
	names := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(names) != 270 {
		t.Fatalf("service names = %d, want 270", len(names))
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if _, ok := serviceGroups[name]; !ok {
			t.Errorf("service %q has no group", name)
		}
		if serviceGroup(name) == "Other" && name != "Multiple services" {
			t.Errorf("service %q fell into Other", name)
		}
	}
	if serviceGroup("A New Unseen AWS Service") != "Other" {
		t.Error("unknown future service did not fall back to Other")
	}
}
