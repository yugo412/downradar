package ibm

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

func fixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

func serve(t *testing.T, body string) (*httptest.Server, *IBM, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != enhancedStatusPath {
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
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, NewIBM(srv.Client()), &hits
}

func TestIBMFetchRegionFromEndpoint(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "enhanced_status.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/status",
		Endpoint: "us-south",
		Kind:     KindIBM,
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
	if rep.PageID != "cloud.ibm.com/status/us-south" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 162 {
		t.Fatalf("components = %d, want 162", len(rep.Components))
	}
	first := rep.Components[0]
	if first.SourceID != "atracker" || first.Name != "Activity Tracker Event Routing" || first.Position != 1 {
		t.Errorf("first component = %+v", first)
	}
	if first.Status != adapters.HealthOK {
		t.Errorf("first status = %q, want ok", first.Status)
	}
	for i, c := range rep.Components {
		if c.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, c.Position, i+1)
		}
		if c.SourceID == "" || c.Name == "" {
			t.Errorf("component has empty field: %+v", c)
		}
		if strings.TrimSpace(c.Name) != c.Name {
			t.Errorf("component name has outer spaces: %q", c.Name)
		}
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want two resolved incidents for us-south", rep.Incidents)
	}
	byID := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		byID[inc.SourceID] = inc
	}
	inc, ok := byID["ibm:INC12259399"]
	if !ok {
		t.Fatalf("INC12259399 missing: %+v", rep.Incidents)
	}
	if inc.Status != "resolved" || inc.ResolvedAt == nil {
		t.Errorf("incident = %+v, want resolved", inc)
	}
	if want := time.UnixMilli(1792681200000).UTC(); !inc.ResolvedAt.Equal(want) {
		t.Errorf("ResolvedAt = %v, want %v", inc.ResolvedAt, want)
	}
	if want := time.UnixMilli(1792595100000).UTC(); !inc.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", inc.StartedAt, want)
	}
	if inc.Impact != "critical" {
		t.Errorf("Impact = %q, want critical", inc.Impact)
	}
	if !strings.Contains(inc.URL, "query=INC12259399") || !strings.Contains(inc.URL, "selected=history") {
		t.Errorf("URL = %q", inc.URL)
	}
}

func TestIBMGlobalRegionUsesGlobalResourcesOnly(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "enhanced_status.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/status",
		Endpoint: "global",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 5 {
		t.Fatalf("components = %d, want 5 global resources", len(rep.Components))
	}
	if rep.PageID != "cloud.ibm.com/status/global" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	names := map[string]bool{}
	for _, c := range rep.Components {
		names[c.Name] = true
	}
	for _, want := range []string{"Container Registry", "HA and DR Automation for PowerVS", "IBM Cloud Projects", "OpenPages", "VMware Solutions"} {
		if !names[want] {
			t.Errorf("global component %q missing", want)
		}
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none for global when incidents name regions", rep.Incidents)
	}
}

func TestIBMRegionFromURLAndEndpoint(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "enhanced_status.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status?region=ams03"})
	if err != nil {
		t.Fatalf("Fetch from URL region: %v", err)
	}
	if rep.PageID != "cloud.ibm.com/status/ams03" || len(rep.Components) != 103 {
		t.Errorf("PageID/components = %q/%d, want ams03/103", rep.PageID, len(rep.Components))
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/status?region=ams03",
		Endpoint: "jp-tok",
	})
	if err != nil {
		t.Fatalf("Fetch from endpoint: %v", err)
	}
	if rep.PageID != "cloud.ibm.com/status/jp-tok" {
		t.Errorf("PageID = %q, want endpoint to win over URL", rep.PageID)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status"})
	if err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("error = %v, want a clear missing-region error", err)
	}
}

func TestIBMUnknownRegionFails(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "enhanced_status.json"))

	_, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/status",
		Endpoint: "xx-nowhere-1",
	})
	if err == nil || !strings.Contains(err.Error(), "not in the status document") {
		t.Errorf("error = %v, want unknown region", err)
	}
}

func TestIBMStatusMapping(t *testing.T) {
	cases := map[string]adapters.Health{
		"":                  adapters.HealthOK,
		"Normal":            adapters.HealthOK,
		"Operational":       adapters.HealthOK,
		"degraded":          adapters.HealthDegraded,
		"warning":           adapters.HealthDegraded,
		"partial":           adapters.HealthPartial,
		"partial_outage":    adapters.HealthPartial,
		"major":             adapters.HealthMajor,
		"outage":            adapters.HealthMajor,
		"critical":          adapters.HealthMajor,
		"maintenance":       adapters.HealthMaintenance,
		"under_maintenance": adapters.HealthMaintenance,
		"Mystery":           adapters.HealthUnknown,
	}
	for raw, want := range cases {
		if got := statusHealth(raw); got != want {
			t.Errorf("statusHealth(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestIBMActiveIncidentsAffectComponents(t *testing.T) {
	doc := map[string]any{
		"regions": map[string]any{
			"na": map[string]any{
				"children":      []string{"us-south"},
				"regionLocales": map[string]any{"us-south": map[string]any{"display_name": "Dallas (us-south)"}},
			},
		},
		"resources": []any{
			map[string]any{"resourceID": "is-vpc", "displayName": "Virtual Private Cloud", "regions": []any{map[string]any{"regionId": "us-south", "status": ""}}},
			map[string]any{"resourceID": "is-instance", "displayName": "Virtual Server for VPC", "regions": []any{map[string]any{"regionId": "us-south", "status": ""}}},
			map[string]any{"resourceID": "kms", "displayName": "Key Protect", "regions": []any{map[string]any{"regionId": "us-south", "status": ""}}},
			map[string]any{"resourceID": "is-load-balancer", "displayName": "Load Balancer for VPC", "regions": []any{map[string]any{"regionId": "us-south", "status": ""}}},
			map[string]any{"resourceID": "container-registry", "displayName": "Container Registry", "regions": []any{map[string]any{"regionId": "global", "status": ""}}},
		},
		"statusItems": []any{
			map[string]any{
				"id": "INC1", "type": "incident", "state": "investigating", "sev": 1, "classification": "confirmed-cie",
				"name": "Virtual Server for VPC", "regions": []string{"us-south"}, "resourceIDs": []string{"is-instance"},
				"outageStart": 1792595100000, "outageEnd": 0, "updateTime": 1792595200000,
			},
			map[string]any{
				"id": "INC2", "type": "incident", "state": "identified", "sev": 2, "classification": "confirmed-cie",
				"name": "Virtual Private Cloud", "regions": []string{"us-south"}, "resourceIDs": []string{"is-vpc"},
				"outageStart": 1792595300000, "outageEnd": 0, "updateTime": 1792595400000,
			},
			map[string]any{
				"id": "INC3", "type": "incident", "state": "investigating", "sev": 2, "classification": "potential-cie",
				"name": "Load Balancer for VPC", "regions": []string{"us-south"}, "resourceIDs": []string{"is-load-balancer"},
				"outageStart": 1792595500000, "outageEnd": 0, "updateTime": 1792595600000,
			},
			map[string]any{
				"id": "MNT1", "type": "maintenance", "state": "in-progress", "sev": 0, "name": "Key Protect",
				"regions": []string{"us-south"}, "resourceIDs": []string{"kms"},
				"outageStart": 1792595700000, "outageEnd": 0, "updateTime": 1792595800000,
			},
			map[string]any{
				"id": "INC9", "type": "incident", "state": "resolved", "sev": 1, "name": "Old incident",
				"regions": []string{"us-south"}, "resourceIDs": []string{"is-vpc"},
				"outageStart": 1792000000000, "outageEnd": 1792100000000, "updateTime": 1792100000000,
			},
			map[string]any{
				"id": "PUB1", "type": "announcement", "state": "", "name": "Virtual Private Cloud",
				"regions": []string{"us-south"}, "resourceIDs": []string{"is-vpc"},
				"dateRaw": 1792595900000, "updateTime": 1792595900000,
			},
		},
	}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	srv, adapter, _ := serve(t, string(body))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status", Endpoint: "us-south"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 4 {
		t.Fatalf("components = %d, want 4", len(rep.Components))
	}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	if got := byID["is-instance"].Status; got != adapters.HealthMajor {
		t.Errorf("is-instance = %q, want major", got)
	}
	if got := byID["is-vpc"].Status; got != adapters.HealthPartial {
		t.Errorf("is-vpc = %q, want partial", got)
	}
	if got := byID["is-load-balancer"].Status; got != adapters.HealthDegraded {
		t.Errorf("is-load-balancer = %q, want degraded", got)
	}
	if got := byID["kms"].Status; got != adapters.HealthMaintenance {
		t.Errorf("kms = %q, want maintenance", got)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}

	if len(rep.Incidents) != 5 {
		t.Fatalf("incidents = %+v, want the 3 active incidents, maintenance and resolved incident", rep.Incidents)
	}
	bySource := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		bySource[inc.SourceID] = inc
	}
	active, ok := bySource["ibm:INC1"]
	if !ok {
		t.Fatalf("INC1 missing: %+v", rep.Incidents)
	}
	if active.Status != "investigating" || active.Impact != "critical" || active.ResolvedAt != nil {
		t.Errorf("active incident = %+v", active)
	}
	if want := time.UnixMilli(1792595100000).UTC(); !active.StartedAt.Equal(want) {
		t.Errorf("StartedAt = %v, want %v", active.StartedAt, want)
	}
	if active.Name != "ISSUE: Virtual Server for VPC" {
		t.Errorf("Name = %q", active.Name)
	}
	if mnt := bySource["ibm:MNT1"]; mnt.Status != "in-progress" || mnt.Impact != "maintenance" {
		t.Errorf("maintenance incident = %+v", mnt)
	}
	if old := bySource["ibm:INC9"]; old.Status != "resolved" || old.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", old)
	}
	if _, exists := bySource["ibm:PUB1"]; exists {
		t.Error("announcement leaked into incidents")
	}
}

func TestIBMGlobalEventMatchesRegionsButNotGlobal(t *testing.T) {
	doc := map[string]any{
		"regions": map[string]any{},
		"resources": []any{
			map[string]any{"resourceID": "is-vpc", "displayName": "Virtual Private Cloud", "regions": []any{
				map[string]any{"regionId": "us-south", "status": ""},
				map[string]any{"regionId": "eu-de", "status": ""},
			}},
			map[string]any{"resourceID": "project", "displayName": "IBM Cloud Projects", "regions": []any{map[string]any{"regionId": "global", "status": ""}}},
		},
		"statusItems": []any{
			map[string]any{
				"id": "INC7", "type": "incident", "state": "investigating", "sev": 2,
				"name": "IBM Cloud", "regions": []string{"global"}, "resourceIDs": []string{"is-vpc"},
				"outageStart": 1792595100000, "updateTime": 1792595200000,
			},
			map[string]any{
				"id": "INC8", "type": "incident", "state": "investigating", "sev": 2,
				"name": "Virtual Private Cloud", "regions": []string{"us-south"}, "resourceIDs": []string{"is-vpc"},
				"outageStart": 1792595100000, "updateTime": 1792595200000,
			},
		},
	}
	body, _ := json.Marshal(doc)
	srv, adapter, _ := serve(t, string(body))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status", Endpoint: "eu-de"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].SourceID != "ibm:INC7" {
		t.Errorf("eu-de incidents = %+v, want only the global INC7", rep.Incidents)
	}
	if rep.Components[0].Status != adapters.HealthPartial {
		t.Errorf("eu-de component = %q, want partial from global event", rep.Components[0].Status)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status", Endpoint: "global"})
	if err != nil {
		t.Fatalf("Fetch global: %v", err)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].SourceID != "ibm:INC7" {
		t.Errorf("global incidents = %+v, want only global INC7", rep.Incidents)
	}
	if rep.Components[0].Status != adapters.HealthOK {
		t.Errorf("global component = %q, want ok (INC7 names is-vpc, not the global project resource)", rep.Components[0].Status)
	}
}

func TestIBMHonoursInclude(t *testing.T) {
	srv, adapter, _ := serve(t, fixture(t, "enhanced_status.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/status",
		Endpoint: "global",
		Include:  []string{"container registry"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Container Registry" {
		t.Fatalf("components = %+v, want only Container Registry", rep.Components)
	}
	if rep.Components[0].Position != 1 {
		t.Errorf("Position = %d, want 1", rep.Components[0].Position)
	}
}

func TestIBMSharedCache(t *testing.T) {
	srv, adapter, hits := serve(t, fixture(t, "enhanced_status.json"))

	var wg sync.WaitGroup
	for _, region := range []string{"us-south", "ams03", "eu-de", "global"} {
		region := region
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status", Endpoint: region}); err != nil {
				t.Errorf("Fetch %s: %v", region, err)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Errorf("document fetched %d times, want 1 shared download", got)
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status", Endpoint: "us-south"}); err != nil {
		t.Fatalf("Fetch cached: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("document fetched %d times after cached fetch, want 1", got)
	}
}

func TestIBMCacheExpires(t *testing.T) {
	srv, _, hits := serve(t, fixture(t, "enhanced_status.json"))

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	adapter := newIBM(srv.Client(), 60*time.Second, func() time.Time { return now })
	target := adapters.Target{URL: srv.URL + "/status", Endpoint: "us-south"}

	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := adapter.Fetch(context.Background(), target); err != nil {
		t.Fatalf("Fetch after expiry: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("document fetched %d times, want 2 after TTL expiry", got)
	}
}

func TestIBMFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"non-200", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"non-json", http.StatusOK, "<html>not json</html>", "decode"},
		{"no regions", http.StatusOK, `{"regions":{},"resources":[],"statusItems":[]}`, "not in the status document"},
		{"empty region", http.StatusOK, `{"regions":{"na":{"children":["us-south"]}},"resources":[],"statusItems":[]}`, "lists no services"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			rep, err := NewIBM(srv.Client()).Fetch(context.Background(), adapters.Target{
				URL:      srv.URL + "/status?region=us-south",
				Endpoint: "us-south",
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
			if tc.status != http.StatusOK && rep.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus = %d, want %d", rep.HTTPStatus, tc.status)
			}
		})
	}
}

func TestIBMRetryAfterAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	rep, err := NewIBM(srv.Client()).Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status", Endpoint: "us-south"})
	if err == nil {
		t.Fatal("expected an error for 503")
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	t.Cleanup(slow.Close)
	client := &http.Client{Timeout: 20 * time.Millisecond}
	_, err = NewIBM(client).Fetch(context.Background(), adapters.Target{URL: slow.URL + "/status", Endpoint: "us-south"})
	if err == nil || !strings.Contains(err.Error(), "ibm: request") {
		t.Errorf("error = %v, want a request timeout", err)
	}
}

func TestIBMFlexInt64AndEventState(t *testing.T) {
	var value flexInt64
	if err := value.UnmarshalJSON([]byte(`"1792595100000"`)); err != nil || int64(value) != 1792595100000 {
		t.Errorf("string number = %d, %v", value, err)
	}
	if err := value.UnmarshalJSON([]byte(`1792595100000`)); err != nil || int64(value) != 1792595100000 {
		t.Errorf("plain number = %d, %v", value, err)
	}
	if err := value.UnmarshalJSON([]byte(`""`)); err != nil || value != 0 {
		t.Errorf("empty string = %d, %v", value, err)
	}
	if err := value.UnmarshalJSON([]byte(`null`)); err != nil || value != 0 {
		t.Errorf("null = %d, %v", value, err)
	}
	if err := value.UnmarshalJSON([]byte(`"nope"`)); err == nil {
		t.Error("bad number should fail")
	}

	// A completed maintenance item is resolved, not active.
	item := statusItem{ID: "M1", Type: "maintenance", State: "complete", OutageStart: 1792595700000, OutageEnd: 1792595800000, CompletionCode: "successful"}
	if _, active := activeEffect(item); active {
		t.Error("complete maintenance should not be active")
	}
	inc, ok := incidentOf(item, 0, "us-south")
	if !ok || inc.Status != "resolved" || inc.ResolvedAt == nil || inc.Impact != "maintenance" {
		t.Errorf("maintenance incident = %+v", inc)
	}

	// An empty id falls back to recordID/rssId or a synthetic id.
	anon := statusItem{Type: "incident", State: "investigating", OutageStart: 1792595100000, Name: "Something", RecordID: "rec-1"}
	inc, ok = incidentOf(anon, 3, "us-south")
	if !ok || inc.SourceID != "ibm:rec-1" || inc.Name != "ISSUE: Something" || inc.Impact != "minor" {
		t.Errorf("anonymous incident = %+v", inc)
	}
}
