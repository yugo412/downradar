package vmwarecloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

type portal struct {
	t        *testing.T
	rows     []apiComponent
	notices  []apiNotice
	details  map[int64][]byte
	pageSize int

	srv *httptest.Server
	mu  sync.Mutex
	// hits counts requests per path, so cache tests can see what was fetched.
	hits map[string]int
	// fail makes a path answer with an HTTP error instead of its fixture.
	fail map[string]int
	// retryAfter is sent with every failure.
	retryAfter string
	// delay holds every answer open for a moment, to overlap concurrent polls.
	delay time.Duration
	// queries keeps the notice list query strings that were asked for.
	queries []string
}

func newPortal(t *testing.T) *portal {
	t.Helper()

	var components struct {
		Components []apiComponent `json:"components"`
	}
	if err := json.Unmarshal(fixture(t, "components.json"), &components); err != nil {
		t.Fatalf("decode components fixture: %v", err)
	}
	var notices noticesPage
	if err := json.Unmarshal(fixture(t, "notices.json"), &notices); err != nil {
		t.Fatalf("decode notices fixture: %v", err)
	}

	p := &portal{
		t:        t,
		rows:     components.Components,
		notices:  notices.Notices,
		details:  map[int64][]byte{},
		pageSize: 10,
		hits:     map[string]int{},
		fail:     map[string]int{},
	}
	for _, id := range []int64{517370, 516857, 512934} {
		p.details[id] = fixture(t, "notice_"+strconv.FormatInt(id, 10)+".json")
	}

	p.srv = httptest.NewServer(http.HandlerFunc(p.handle))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *portal) handle(w http.ResponseWriter, r *http.Request) {
	if p.delay > 0 {
		time.Sleep(p.delay)
	}

	p.mu.Lock()
	p.hits[r.URL.Path]++
	status := p.fail[r.URL.Path]
	p.mu.Unlock()

	if status != 0 {
		if p.retryAfter != "" {
			w.Header().Set("Retry-After", p.retryAfter)
		}
		http.Error(w, "failed", status)
		return
	}
	if got := r.Header.Get("User-Agent"); got == "" {
		p.t.Error("empty User-Agent")
	}
	if got := r.Header.Get("Accept"); !strings.Contains(got, "application/json") {
		p.t.Errorf("Accept = %q, want json", got)
	}

	switch {
	case r.URL.Path == "/api/v1/components":
		p.serveComponents(w, r)
	case r.URL.Path == "/api/v1/notices":
		p.mu.Lock()
		p.queries = append(p.queries, r.URL.RawQuery)
		p.mu.Unlock()
		p.serveNotices(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/notices/"):
		id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/v1/notices/"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		body, ok := p.details[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

func (p *portal) serveComponents(w http.ResponseWriter, r *http.Request) {
	parents := map[int64]bool{}
	for _, raw := range r.URL.Query()["filter[parent_id_in][]"] {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			continue
		}
		parents[id] = true
	}
	var rows []apiComponent
	for _, row := range p.rows {
		if row.ParentID != nil && parents[*row.ParentID] {
			rows = append(rows, row)
		}
	}
	start, end, next := pageRange(r, len(rows), p.pageSize)
	resp := apiComponents{Components: rows[start:end]}
	resp.Meta.NextPage = next
	writeJSON(w, resp)
}

func (p *portal) serveNotices(w http.ResponseWriter, r *http.Request) {
	start, end, next := pageRange(r, len(p.notices), 2)
	resp := noticesPage{Notices: p.notices[start:end]}
	resp.Meta.NextPage = next
	writeJSON(w, resp)
}

func pageRange(r *http.Request, total, size int) (int, int, string) {
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			page = parsed
		}
	}
	start := (page - 1) * size
	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}
	next := ""
	if end < total {
		query := r.URL.Query()
		query.Set("page", strconv.Itoa(page+1))
		next = r.URL.Path + "?" + query.Encode()
	}
	return start, end, next
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (p *portal) hitsFor(path string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits[path]
}

func (p *portal) hitsUnder(prefix string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := 0
	for path, count := range p.hits {
		if strings.HasPrefix(path, prefix) {
			total += count
		}
	}
	return total
}

func (p *portal) fetch(t *testing.T, adapter *VMwareCloud, endpoint string) adapters.Report {
	t.Helper()
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      p.srv.URL + "/services/vmware-cloud-services",
		Endpoint: endpoint,
		Kind:     KindVMwareCloud,
	})
	if err != nil {
		t.Fatalf("Fetch(%q): %v", endpoint, err)
	}
	return rep
}

func TestFetchProductGroup(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())

	rep := p.fetch(t, adapter, "VMware Cloud on AWS / AWS SDDC")

	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if rep.PageID != pageIDBase+"/62274" {
		t.Errorf("PageID = %q, want the product identity", rep.PageID)
	}
	if len(rep.Components) != 10 {
		t.Fatalf("components = %d, want 10", len(rep.Components))
	}

	want := []struct {
		name  string
		group string
	}{
		{"VMware Cloud on AWS", ""},
		{"VMware Cloud on AWS SDDC", "VMware Cloud on AWS"},
		{"US West (Oregon)", "VMware Cloud on AWS SDDC"},
		{"US West (N. California)", "VMware Cloud on AWS SDDC"},
		{"US East (Ohio)", "VMware Cloud on AWS SDDC"},
		{"US East (N. Virginia)", "VMware Cloud on AWS SDDC"},
		{"Middle East (Bahrain)", "VMware Cloud on AWS SDDC"},
		{"HCX", ""},
		{"VMware Cloud Flex Storage", ""},
		{"VMware Cloud on AWS Outposts", ""},
	}
	for i, expected := range want {
		got := rep.Components[i]
		if got.Name != expected.name || got.Group != expected.group {
			t.Errorf("component %d = %q (group %q), want %q (group %q)", i, got.Name, got.Group, expected.name, expected.group)
		}
		if got.Position != i+1 {
			t.Errorf("component %d position = %d, want %d", i, got.Position, i+1)
		}
	}
	if got := rep.Components[6].Status; got != adapters.HealthDegraded {
		t.Errorf("Bahrain status = %q, want degraded", got)
	}

	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want only the Bahrain notice", rep.Incidents)
	}
	incident := rep.Incidents[0]
	if incident.SourceID != "512934" || incident.Status != "identified" || incident.Impact != "incident" {
		t.Errorf("incident = %+v", incident)
	}
	if incident.StartedAt.Format(time.RFC3339) != "2026-10-30T14:22:00Z" {
		t.Errorf("incident started = %v", incident.StartedAt)
	}
	if incident.ResolvedAt != nil {
		t.Errorf("incident resolved = %v, want nil", incident.ResolvedAt)
	}
	if !strings.Contains(incident.URL, "service-disruption-in-bahrain-region") {
		t.Errorf("incident URL = %q", incident.URL)
	}
}

func TestFetchByComponentID(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())

	rep := p.fetch(t, adapter, "62146")
	if rep.PageID != pageIDBase+"/62146" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 0 {
		t.Errorf("components = %+v, want none under a single region", rep.Components)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
	if len(rep.Incidents) != 1 || rep.Incidents[0].SourceID != "512934" {
		t.Errorf("incidents = %+v, want the Bahrain notice", rep.Incidents)
	}

	avi := p.fetch(t, adapter, "62247")
	if avi.Global != adapters.HealthOK {
		t.Errorf("Avi Global = %q, want ok", avi.Global)
	}
	if len(avi.Incidents) != 1 {
		t.Fatalf("Avi incidents = %+v, want the scheduled maintenance", avi.Incidents)
	}
	maintenance := avi.Incidents[0]
	if maintenance.Status != "scheduled" || maintenance.Impact != "maintenance" {
		t.Errorf("maintenance = %+v", maintenance)
	}
	if maintenance.ResolvedAt != nil {
		t.Errorf("scheduled maintenance resolved = %v, want nil", maintenance.ResolvedAt)
	}
	if maintenance.StartedAt.Format(time.RFC3339) != "2026-12-23T06:00:00Z" {
		t.Errorf("maintenance started = %v", maintenance.StartedAt)
	}
}

func TestFetchResolvedIncident(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())

	rep := p.fetch(t, adapter, "VMware Live Recovery")
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want the completed maintenance", rep.Incidents)
	}
	incident := rep.Incidents[0]
	if incident.Status != "complete" || incident.ResolvedAt == nil {
		t.Fatalf("incident = %+v, want complete with a resolved time", incident)
	}
	if incident.ResolvedAt.Format(time.RFC3339) != "2026-12-21T07:00:04Z" {
		t.Errorf("resolved = %v", incident.ResolvedAt)
	}
	if len(rep.Components) != 2 || rep.Components[0].Name != "VMware Live Cyber Recovery" {
		t.Errorf("components = %+v", rep.Components)
	}
}

func TestFetchWholePage(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())

	rep := p.fetch(t, adapter, "")
	if rep.PageID != pageIDBase {
		t.Errorf("PageID = %q, want the page identity", rep.PageID)
	}
	if len(rep.Components) != len(p.rows) {
		t.Fatalf("components = %d, want all %d", len(rep.Components), len(p.rows))
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded", rep.Global)
	}
	if len(rep.Incidents) != 3 {
		t.Errorf("incidents = %d, want the three notices", len(rep.Incidents))
	}
}

func TestFetchRegionGroup(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())

	rep := p.fetch(t, adapter, "VMware Cloud Logs")
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %+v, want the two Cloud Logs regions", rep.Components)
	}
	for _, component := range rep.Components {
		if component.Group != "" {
			t.Errorf("component %q group = %q, want none", component.Name, component.Group)
		}
	}
}

func TestFetchByUniqueNameAndInclude(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      p.srv.URL + "/services/vmware-cloud-services",
		Endpoint: "VMware Cloud on AWS SDDC",
		Include:  []string{"middle east (bahrain)"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 {
		t.Fatalf("components = %+v, want the included region only", rep.Components)
	}
	if rep.Components[0].Name != "Middle East (Bahrain)" {
		t.Errorf("component = %q", rep.Components[0].Name)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want degraded from the whole selection", rep.Global)
	}
}

func TestSelectionErrors(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())

	for _, endpoint := range []string{"Nonexistent", "VMware Cloud on AWS / Nope", "99999"} {
		if _, err := adapter.Fetch(context.Background(), adapters.Target{
			URL:      p.srv.URL + "/services/vmware-cloud-services",
			Endpoint: endpoint,
		}); err == nil {
			t.Errorf("Fetch(%q) = nil error, want a selection error", endpoint)
		}
	}

	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: "not a url"}); err == nil {
		t.Error("Fetch without a scheme = nil error, want an error")
	}
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: ""}); err == nil {
		t.Error("Fetch without a url = nil error, want an error")
	}
}

func TestStatusMapping(t *testing.T) {
	cases := map[string]adapters.Health{
		"operational":           adapters.HealthOK,
		"Operational":           adapters.HealthOK,
		"degraded":              adapters.HealthDegraded,
		" degraded performance": adapters.HealthDegraded,
		"partial_outage":        adapters.HealthPartial,
		"major-outage":          adapters.HealthMajor,
		"outage":                adapters.HealthMajor,
		"under maintenance":     adapters.HealthMaintenance,
		"scheduled-maintenance": adapters.HealthMaintenance,
		"something new":         adapters.HealthUnknown,
		"":                      adapters.HealthUnknown,
	}
	for state, want := range cases {
		if got := healthOf(state); got != want {
			t.Errorf("healthOf(%q) = %q, want %q", state, got, want)
		}
	}
}

func TestAPIError(t *testing.T) {
	p := newPortal(t)
	p.fail["/api/v1/components"] = http.StatusServiceUnavailable
	p.retryAfter = "120"
	adapter := NewVMwareCloud(p.srv.Client())

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      p.srv.URL + "/services/vmware-cloud-services",
		Endpoint: "VMware Cloud Logs",
	})
	if err == nil {
		t.Fatal("Fetch = nil error, want the HTTP failure")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}

func TestMalformedComponents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not json</html>"))
	}))
	t.Cleanup(srv.Close)

	adapter := NewVMwareCloud(srv.Client())
	_, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/services/vmware-cloud-services",
		Endpoint: "VMware Cloud Logs",
	})
	if err == nil || !strings.Contains(err.Error(), "decode components") {
		t.Fatalf("Fetch error = %v, want a decode error", err)
	}
}

func TestNoticeListFilters(t *testing.T) {
	p := newPortal(t)
	adapter := NewVMwareCloud(p.srv.Client())
	p.fetch(t, adapter, "VMware Cloud Logs")

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queries) == 0 {
		t.Fatal("no notice request was made")
	}
	query := p.queries[0]
	if !strings.Contains(query, "filter%5Bcomponents_id_eq%5D=61198") {
		t.Errorf("notice query = %q, want the page component filter", query)
	}
	for _, state := range []string{"present", "future", "past_recent"} {
		if !strings.Contains(query, state) {
			t.Errorf("notice query = %q, want timeline state %q", query, state)
		}
	}
}

func TestDetailFailureSkipsTheNotice(t *testing.T) {
	p := newPortal(t)
	p.fail["/api/v1/notices/512934"] = http.StatusInternalServerError
	adapter := NewVMwareCloud(p.srv.Client())

	rep := p.fetch(t, adapter, "VMware Cloud on AWS / AWS SDDC")
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want the unreadable notice left out", rep.Incidents)
	}
	if len(rep.Components) == 0 {
		t.Error("component report should survive an incident detail failure")
	}
}

func TestCacheServesOneFetchPerTTL(t *testing.T) {
	p := newPortal(t)
	now := time.Now()
	adapter := newVMwareCloud(p.srv.Client(), time.Minute, func() time.Time { return now })

	p.fetch(t, adapter, "VMware Cloud on AWS / AWS SDDC")
	first := p.hitsFor("/api/v1/components")
	if first == 0 {
		t.Fatal("no component requests were made")
	}

	p.fetch(t, adapter, "VMware Cloud Logs")
	if got := p.hitsFor("/api/v1/components"); got != first {
		t.Errorf("component requests = %d after a cached fetch, want %d", got, first)
	}
	if got := p.hitsFor("/api/v1/notices"); got == 0 {
		t.Error("notice requests were not cached")
	}
	detailHits := p.hitsUnder("/api/v1/notices/")

	now = now.Add(2 * time.Minute)
	p.fetch(t, adapter, "VMware Cloud on AWS / AWS SDDC")
	if got := p.hitsFor("/api/v1/components"); got <= first {
		t.Errorf("component requests = %d after the TTL, want more than %d", got, first)
	}
	if got := p.hitsUnder("/api/v1/notices/"); got <= detailHits {
		t.Errorf("notice detail requests = %d after the TTL, want more than %d", got, detailHits)
	}
}

func TestConcurrentFetchesShareOneTree(t *testing.T) {
	p := newPortal(t)
	p.delay = 20 * time.Millisecond
	adapter := NewVMwareCloud(p.srv.Client())

	endpoints := []string{
		"VMware Cloud on AWS / AWS SDDC",
		"VMware Cloud Logs",
		"VMware Live Recovery",
		"VMware HCX",
	}

	var wg sync.WaitGroup
	for _, endpoint := range endpoints {
		wg.Add(1)
		go func(endpoint string) {
			defer wg.Done()
			if _, err := adapter.Fetch(context.Background(), adapters.Target{
				URL:      p.srv.URL + "/services/vmware-cloud-services",
				Endpoint: endpoint,
			}); err != nil {
				t.Errorf("Fetch(%q): %v", endpoint, err)
			}
		}(endpoint)
	}
	wg.Wait()

	// Four tree levels, one request per level because each page fits: the
	// concurrent polls must not multiply them.
	if got := p.hitsFor("/api/v1/components"); got != 4 {
		t.Errorf("component requests = %d, want 4 shared by all polls", got)
	}
	if got := p.hitsFor("/api/v1/notices"); got != 2 {
		t.Errorf("notice list requests = %d, want 2 pages shared by all polls", got)
	}
}

func TestCachedErrorIsRetried(t *testing.T) {
	p := newPortal(t)
	p.fail["/api/v1/components"] = http.StatusServiceUnavailable
	adapter := NewVMwareCloud(p.srv.Client())

	if _, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      p.srv.URL + "/services/vmware-cloud-services",
		Endpoint: "VMware Cloud Logs",
	}); err == nil {
		t.Fatal("first Fetch = nil error, want the failure")
	}

	delete(p.fail, "/api/v1/components")
	rep := p.fetch(t, adapter, "VMware Cloud Logs")
	if len(rep.Components) == 0 {
		t.Error("second Fetch should read the recovered API")
	}
}
