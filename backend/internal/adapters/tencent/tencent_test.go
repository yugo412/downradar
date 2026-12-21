package tencent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func serve(t *testing.T, body string) (*httptest.Server, *Tencent) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/api/status/DescribeProductEventForRegionInPeriod" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("BelongSite") != "1" || r.URL.Query().Get("RegionId") == "" {
			http.Error(w, "missing region", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, NewTencent(srv.Client())
}

func TestTencentFetchNormalRegion(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "jakarta_normal.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-jakarta",
		Endpoint: "ap-jakarta",
		Kind:     KindTencent,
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
	if rep.PageID != "status.tencentcloud.com/ap-jakarta" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 36 {
		t.Fatalf("components = %d, want 36", len(rep.Components))
	}
	first := rep.Components[0]
	if first.SourceID != "cvm" || first.Name != "Cloud Virtual Machine" || first.Group != "Compute" || first.Position != 1 || first.Status != adapters.HealthOK {
		t.Errorf("first component = %+v", first)
	}
	// Tencent's product names sometimes carry leading whitespace.
	for _, c := range rep.Components {
		if strings.TrimSpace(c.Name) != c.Name {
			t.Errorf("component name has outer spaces: %q", c.Name)
		}
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none for a normal region", rep.Incidents)
	}
}

func TestTencentFetchRecentEvents(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "guangzhou_history.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-guangzhou",
		Endpoint: "ap-guangzhou",
		Kind:     KindTencent,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok: the events are historical", rep.Global)
	}
	if len(rep.Incidents) == 0 {
		t.Fatal("no incidents were built from the event history")
	}
	byProduct := map[string]int{}
	for _, inc := range rep.Incidents {
		if inc.SourceID == "" || inc.Name == "" || inc.StartedAt.IsZero() {
			t.Errorf("incident is incomplete: %+v", inc)
		}
		if inc.ResolvedAt == nil || inc.Status != "resolved" {
			t.Errorf("historical incident = %+v, want resolved with an end time", inc)
		}
		if strings.Contains(inc.SourceID, "tokenhub") {
			byProduct["tokenhub"]++
		}
		if !strings.Contains(strings.ToLower(inc.Name), "guangzhou") && !strings.Contains(strings.ToLower(inc.SourceID), "ap-guangzhou") {
			t.Errorf("incident lacks region text: %+v", inc)
		}
	}
	if byProduct["tokenhub"] == 0 {
		t.Errorf("incidents = %+v, want TokenHub events", rep.Incidents)
	}
}

func TestTencentFetchActiveRegion(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "seoul_active.json"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-seoul",
		Endpoint: "ap-seoul",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	want := []struct {
		id, name, group string
		health          adapters.Health
	}{
		{"cvm", "Cloud Virtual Machine", "Compute", adapters.HealthMajor},
		{"lighthouse", "Tencent Cloud Lighthouse", "Compute", adapters.HealthDegraded},
		{"cbs", "Cloud Block Storage", "Compute", adapters.HealthOK},
		{"cdb", "TencentDB for MySQL", "Database", adapters.HealthOK},
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %+v, want %d", rep.Components, len(want))
	}
	for i, tc := range want {
		c := rep.Components[i]
		if c.SourceID != tc.id || c.Name != tc.name || c.Group != tc.group || c.Status != tc.health || c.Position != i+1 {
			t.Errorf("component %d = %+v, want %+v", i, c, tc)
		}
	}
	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want one abnormal and one notice", rep.Incidents)
	}
	byID := map[string]adapters.Incident{}
	for _, inc := range rep.Incidents {
		byID[inc.SourceID] = inc
	}
	var abnormal, notify *adapters.Incident
	for i := range rep.Incidents {
		switch {
		case strings.Contains(rep.Incidents[i].SourceID, ":cvm:"):
			abnormal = &rep.Incidents[i]
		case strings.Contains(rep.Incidents[i].SourceID, ":lighthouse:"):
			notify = &rep.Incidents[i]
		}
	}
	if abnormal == nil || notify == nil {
		t.Fatalf("incidents = %+v, want cvm and lighthouse", rep.Incidents)
	}
	if abnormal.Status != "investigating" || abnormal.Impact != "major" || abnormal.ResolvedAt != nil {
		t.Errorf("abnormal incident = %+v", *abnormal)
	}
	if abnormal.Name != "[Issue detected] Cloud Virtual Machine in Seoul (Seoul Zone 2)" {
		t.Errorf("abnormal name = %q", abnormal.Name)
	}
	if !strings.Contains(strings.ToLower(abnormal.SourceID), "seoul zone 2") {
		t.Errorf("abnormal id = %q, want the zone in it", abnormal.SourceID)
	}
	if notify.Status != "monitoring" || notify.Impact != "degraded" || notify.ResolvedAt != nil {
		t.Errorf("notify incident = %+v", *notify)
	}
	if notify.Name != "[Notice] Tencent Cloud Lighthouse in Seoul (Seoul Zone 1)" {
		t.Errorf("notify name = %q", notify.Name)
	}
	if len(byID) != 2 {
		t.Errorf("incident ids = %v, want the duplicate current/day event deduplicated", byID)
	}
}

func TestTencentNotifyMapping(t *testing.T) {
	body := `{"Response":{"Data":{"CategoryList":[{"CategoryName":"Compute","ProductList":[{"ProductId":"cvm","ProductName":"Cloud Virtual Machine","CurrentStatus":"NOTIFY","CurrentEvent":null,"EventListGroupByZoneAndDate":[]}]}]}}}`
	srv, adapter := serve(t, body)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=ap-jakarta"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthDegraded || rep.Components[0].Status != adapters.HealthDegraded {
		t.Errorf("status = %q / %q, want degraded", rep.Global, rep.Components[0].Status)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none when there is no event", rep.Incidents)
	}
}

func TestTencentRegionFromURLAndEndpoint(t *testing.T) {
	body := fixture(t, "jakarta_normal.json")
	srv, adapter := serve(t, body)

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=ap-jakarta"})
	if err != nil {
		t.Fatalf("Fetch from URL region: %v", err)
	}
	if rep.PageID != "status.tencentcloud.com/ap-jakarta" {
		t.Errorf("PageID = %q, want region from URL query", rep.PageID)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=ap-jakarta", Endpoint: "ap-beijing"})
	if err != nil {
		t.Fatalf("Fetch from endpoint: %v", err)
	}
	if rep.PageID != "status.tencentcloud.com/ap-beijing" {
		t.Errorf("PageID = %q, want endpoint to win over URL", rep.PageID)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/"})
	if err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("error = %v, want a clear missing-region error", err)
	}
}

func TestTencentFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"non-200", http.StatusBadGateway, "upstream", "HTTP 502"},
		{"non-json", http.StatusOK, "<html>not json</html>", "decode"},
		{"api error", http.StatusOK, `{"Response":{"Error":{"Code":"InvalidParameter","Message":"bad date"}}}`, "InvalidParameter"},
		{"empty region", http.StatusOK, `{"Response":{"Data":{"CategoryList":[]}}}`, "no products"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			_, err := NewTencent(srv.Client()).Fetch(context.Background(), adapters.Target{
				URL:      srv.URL + "/?region=ap-jakarta",
				Endpoint: "ap-jakarta",
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestTencentRequestsTheShanghaiDate(t *testing.T) {
	body := fixture(t, "jakarta_normal.json")
	queries := make(chan url.Values, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries <- r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	before := todayInShanghai(time.Now())
	_, err := NewTencent(srv.Client()).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-jakarta",
		Endpoint: "ap-jakarta",
	})
	after := todayInShanghai(time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	query := <-queries
	if query.Get("BelongSite") != "1" || query.Get("RegionId") != "ap-jakarta" || query.Get("NumOfDay") != "7" {
		t.Errorf("query = %v", query)
	}
	endDate := query.Get("EndDate")
	if endDate != before && endDate != after {
		t.Errorf("EndDate = %q, want today in Shanghai (%q)", endDate, before)
	}
}

func TestTencentTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	t.Cleanup(srv.Close)

	client := &http.Client{Timeout: 30 * time.Millisecond}
	_, err := NewTencent(client).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-jakarta",
		Endpoint: "ap-jakarta",
	})
	if err == nil || !strings.Contains(err.Error(), "tencent: request") {
		t.Errorf("error = %v, want a request timeout", err)
	}
}

func TestTencentUsesShanghaiDate(t *testing.T) {
	// 2026-12-21 17:30 UTC is already 2026-12-22 in Shanghai.
	now := time.Date(2026, 12, 21, 17, 30, 0, 0, time.UTC)
	if got := todayInShanghai(now); got != "2026-12-22" {
		t.Errorf("todayInShanghai = %q, want 2026-12-22", got)
	}
}
