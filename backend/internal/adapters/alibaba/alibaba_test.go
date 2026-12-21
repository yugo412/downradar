package alibaba

import (
	"context"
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

type fixtureServer struct {
	products   string
	status     string
	inprogress string
	detail     string
}

func serve(t *testing.T, fixtures fixtureServer) (*httptest.Server, *Alibaba) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.URL.Path {
		case "/api/status/listProductForAllTypeInRegion":
			if r.URL.Query().Get("regionId") == "" {
				http.Error(w, "missing region", http.StatusBadRequest)
				return
			}
			body = fixtures.products
		case "/api/status/listCurrentProductStatus":
			if r.URL.Query().Get("regionId") == "" {
				http.Error(w, "missing region", http.StatusBadRequest)
				return
			}
			body = fixtures.status
		case "/api/status/listEventInProgress":
			body = fixtures.inprogress
		case "/api/status/getEventDetail":
			if r.URL.Query().Get("eventId") == "" {
				http.Error(w, "missing event id", http.StatusBadRequest)
				return
			}
			body = fixtures.detail
		default:
			http.NotFound(w, r)
			return
		}
		if body == "" {
			body = `{"code":200,"success":true,"data":[]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, NewAlibaba(srv.Client())
}

func TestAlibabaFetchNormalRegion(t *testing.T) {
	srv, adapter := serve(t, fixtureServer{
		products:   fixture(t, "products_ap_southeast_5.json"),
		status:     fixture(t, "status_ap_southeast_5_normal.json"),
		inprogress: fixture(t, "inprogress_empty.json"),
	})

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-5",
		Endpoint: "ap-southeast-5",
		Kind:     KindAlibaba,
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
	if rep.PageID != "status.alibabacloud.com/ap-southeast-5" {
		t.Errorf("PageID = %q", rep.PageID)
	}
	if len(rep.Components) != 90 {
		t.Fatalf("components = %d, want 90", len(rep.Components))
	}

	groups := map[string]int{}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		groups[c.Group]++
		byID[c.SourceID] = c
		if strings.TrimSpace(c.Name) != c.Name || strings.TrimSpace(c.Group) != c.Group {
			t.Errorf("component has outer spaces: %+v", c)
		}
		if c.Status != adapters.HealthOK {
			t.Errorf("component %q status = %q, want ok", c.Name, c.Status)
		}
	}
	if len(groups) != 12 {
		t.Errorf("groups = %d (%v), want 12", len(groups), groups)
	}
	if groups["Computing"] == 0 || groups["Database"] != 16 {
		t.Errorf("group counts = %v", groups)
	}

	first := rep.Components[0]
	if first.SourceID != "learn" || first.Name != "Platform for AI" || first.Group != "AI & Machine Learning" || first.Position != 1 {
		t.Errorf("first component = %+v", first)
	}
	if ecs := byID["ecs"]; ecs.Name != "Elastic Compute Service" || ecs.Group != "Computing" || ecs.Position != 3 {
		t.Errorf("ecs component = %+v", ecs)
	}
	if last := rep.Components[len(rep.Components)-1]; last.Position != 90 {
		t.Errorf("last position = %d, want 90", last.Position)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none for a normal region", rep.Incidents)
	}
}

func TestAlibabaFetchSingaporeRegion(t *testing.T) {
	srv, adapter := serve(t, fixtureServer{
		products:   fixture(t, "products_ap_southeast_1.json"),
		status:     fixture(t, "status_ap_southeast_1_normal.json"),
		inprogress: fixture(t, "inprogress_empty.json"),
	})

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-1",
		Endpoint: "ap-southeast-1",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 114 {
		t.Fatalf("components = %d, want 114", len(rep.Components))
	}
	groups := map[string]struct{}{}
	for _, c := range rep.Components {
		groups[c.Group] = struct{}{}
	}
	if len(groups) != 13 {
		t.Errorf("groups = %d, want 13", len(groups))
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
}

func TestAlibabaFetchActiveIncident(t *testing.T) {
	srv, adapter := serve(t, fixtureServer{
		products:   fixture(t, "products_ap_southeast_5.json"),
		status:     fixture(t, "status_ap_southeast_5_active.json"),
		inprogress: fixture(t, "inprogress_jakarta.json"),
	})

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-5",
		Endpoint: "ap-southeast-5",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if len(rep.Components) != 90 {
		t.Fatalf("components = %d, want 90", len(rep.Components))
	}
	byID := map[string]adapters.ComponentStatus{}
	for _, c := range rep.Components {
		byID[c.SourceID] = c
	}
	if got := byID["ecs"].Status; got != adapters.HealthMajor {
		t.Errorf("ecs status = %q, want major", got)
	}
	if got := byID["mysql"].Status; got != adapters.HealthDegraded {
		t.Errorf("mysql status = %q, want degraded", got)
	}
	if got := byID["learn"].Status; got != adapters.HealthOK {
		t.Errorf("learn status = %q, want ok when absent from productStatus", got)
	}

	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want one active event", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.SourceID != "alibaba:ap-southeast-5:35" {
		t.Errorf("SourceID = %q", inc.SourceID)
	}
	if inc.Name != "[Incident] Network Access Abnormality for Some Cloud Products in Zone B, Indonesia (Jakarta) Region" {
		t.Errorf("Name = %q", inc.Name)
	}
	if inc.Status != "investigating" || inc.Impact != "major" {
		t.Errorf("incident status/impact = %q/%q, want investigating/major", inc.Status, inc.Impact)
	}
	if !inc.StartedAt.Equal(time.UnixMilli(1785214500000).UTC()) {
		t.Errorf("StartedAt = %v", inc.StartedAt)
	}
	if inc.ResolvedAt != nil {
		t.Errorf("ResolvedAt = %v, want nil for an active event", inc.ResolvedAt)
	}
	if inc.URL != "https://status.alibabacloud.com/#/eventDetail?eventId=35" {
		t.Errorf("URL = %q", inc.URL)
	}
}

func TestAlibabaImpactMapping(t *testing.T) {
	body := `{"code":200,"success":true,"data":[{"type":{"typeId":"computing","typeName":"Computing"},"productList":[{"productId":"a","productName":"A"},{"productId":"b","productName":"B"},{"productId":"c","productName":"C"},{"productId":"d","productName":"D"}]}]}`
	status := `{"code":200,"success":true,"data":[{"eventDetails":{},"productStatus":{"a":[{"eventId":1,"impactLevel":"ALARM"},{"eventId":2,"impactLevel":"NOTIFICATION"}],"b":[{"eventId":2,"impactLevel":"NOTIFICATION"}],"c":[{"eventId":3,"impactLevel":"NORMAL"}]}}]}`
	srv, adapter := serve(t, fixtureServer{
		products: body,
		status:   status,
	})

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-5",
		Endpoint: "ap-southeast-5",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := map[string]adapters.Health{
		"a": adapters.HealthMajor,
		"b": adapters.HealthDegraded,
		"c": adapters.HealthOK,
		"d": adapters.HealthOK,
	}
	for _, c := range rep.Components {
		if c.Status != want[c.SourceID] {
			t.Errorf("%s status = %q, want %q", c.SourceID, c.Status, want[c.SourceID])
		}
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
}

func TestAlibabaResolvedEventFromInProgressIDs(t *testing.T) {
	srv, adapter := serve(t, fixtureServer{
		products:   fixture(t, "products_ap_southeast_5.json"),
		status:     fixture(t, "status_ap_southeast_5_normal.json"),
		inprogress: fixture(t, "inprogress_ids.json"),
		detail:     fixture(t, "event_35.json"),
	})

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-5",
		Endpoint: "ap-southeast-5",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want one resolved event", rep.Incidents)
	}
	inc := rep.Incidents[0]
	if inc.Status != "resolved" || inc.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", inc)
	}
	if !inc.ResolvedAt.Equal(time.UnixMilli(1785230700000).UTC()) {
		t.Errorf("ResolvedAt = %v", inc.ResolvedAt)
	}
	if !strings.HasPrefix(inc.Name, "[Incident (Recovered)]") {
		t.Errorf("Name = %q", inc.Name)
	}
}

func TestAlibabaFallbackIncidentName(t *testing.T) {
	event := alibabaEvent{
		ID:        "7",
		EventType: "NOTIFICATION",
		StartTime: 1785214500000,
		Products:  []alibabaEventProduct{{ProductID: "ecs", ProductName: "Elastic Compute Service"}, {ProductID: "mysql", ProductName: "ApsaraDB RDS for MySQL"}},
		Regions:   []alibabaEventRegion{{RegionID: "ap-southeast-5", RegionName: "Indonesia (Jakarta)"}},
	}
	inc, ok := incidentOf(event, "7", "ap-southeast-5")
	if !ok {
		t.Fatal("incidentOf returned false")
	}
	if inc.Name != "Elastic Compute Service, ApsaraDB RDS for MySQL in Indonesia (Jakarta)" {
		t.Errorf("Name = %q", inc.Name)
	}
	if inc.Status != "monitoring" || inc.Impact != "degraded" || inc.ResolvedAt != nil {
		t.Errorf("incident = %+v", inc)
	}
}

func TestAlibabaRegionFromURLAndEndpoint(t *testing.T) {
	srv, adapter := serve(t, fixtureServer{
		products:   fixture(t, "products_ap_southeast_5.json"),
		status:     fixture(t, "status_ap_southeast_5_normal.json"),
		inprogress: fixture(t, "inprogress_empty.json"),
	})

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=ap-southeast-5"})
	if err != nil {
		t.Fatalf("Fetch from URL region: %v", err)
	}
	if rep.PageID != "status.alibabacloud.com/ap-southeast-5" {
		t.Errorf("PageID = %q, want region from URL query", rep.PageID)
	}

	rep, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/?region=ap-southeast-5", Endpoint: "cn-hangzhou"})
	if err != nil {
		t.Fatalf("Fetch from endpoint: %v", err)
	}
	if rep.PageID != "status.alibabacloud.com/cn-hangzhou" {
		t.Errorf("PageID = %q, want endpoint to win over URL", rep.PageID)
	}

	_, err = adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/"})
	if err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("error = %v, want a clear missing-region error", err)
	}
}

func TestAlibabaFailures(t *testing.T) {
	cases := []struct {
		name     string
		products string
		status   string
		code     int
		want     string
	}{
		{"non-200 products", "upstream", "", http.StatusBadGateway, "HTTP 502"},
		{"non-json products", "<html>not json</html>", "", http.StatusOK, "decode"},
		{"api code error", `{"code":400,"success":false,"info":"bad region","data":null}`, "", http.StatusOK, "bad region"},
		{"unsuccessful", `{"code":200,"success":false,"info":"denied","data":[]}`, "", http.StatusOK, "denied"},
		{"empty region", `{"code":200,"success":true,"data":[]}`, fixture(t, "status_ap_southeast_5_normal.json"), http.StatusOK, "no products"},
		{"non-200 status", fixture(t, "products_ap_southeast_5.json"), "upstream", http.StatusBadGateway, "HTTP 502"},
		{"bad status json", fixture(t, "products_ap_southeast_5.json"), "<html>not json</html>", http.StatusOK, "decode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body string
				status := http.StatusOK
				if strings.Contains(r.URL.Path, "listProductForAllTypeInRegion") {
					body = tc.products
					if tc.code != http.StatusOK {
						status = tc.code
					}
				} else if strings.Contains(r.URL.Path, "listCurrentProductStatus") {
					body = tc.status
					if tc.status == "upstream" {
						status = http.StatusBadGateway
					}
				} else {
					body = `{"code":200,"success":true,"data":[]}`
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(srv.Close)

			_, err := NewAlibaba(srv.Client()).Fetch(context.Background(), adapters.Target{
				URL:      srv.URL + "/?region=ap-southeast-5",
				Endpoint: "ap-southeast-5",
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestAlibabaHeaders(t *testing.T) {
	headers := make(chan http.Header, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/status/listProductForAllTypeInRegion":
			_, _ = w.Write([]byte(fixture(t, "products_ap_southeast_5.json")))
		case "/api/status/listCurrentProductStatus":
			_, _ = w.Write([]byte(fixture(t, "status_ap_southeast_5_normal.json")))
		default:
			_, _ = w.Write([]byte(`{"code":200,"success":true,"data":[]}`))
		}
	}))
	t.Cleanup(srv.Close)

	_, err := NewAlibaba(srv.Client()).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-5",
		Endpoint: "ap-southeast-5",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	for i := 0; i < 3; i++ {
		h := <-headers
		if h.Get("User-Agent") == "" {
			t.Error("User-Agent header is empty")
		}
		if h.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q", h.Get("Accept"))
		}
		if h.Get("Accept-Language") != "en-US" {
			t.Errorf("Accept-Language = %q, want en-US", h.Get("Accept-Language"))
		}
		if h.Get("Referer") != "https://status.alibabacloud.com/" {
			t.Errorf("Referer = %q", h.Get("Referer"))
		}
	}
}

func TestAlibabaTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	t.Cleanup(srv.Close)

	client := &http.Client{Timeout: 20 * time.Millisecond}
	_, err := NewAlibaba(client).Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-5",
		Endpoint: "ap-southeast-5",
	})
	if err == nil || !strings.Contains(err.Error(), "alibaba: request") {
		t.Errorf("error = %v, want a request timeout", err)
	}
}

func TestAlibabaEventsDeduped(t *testing.T) {
	event := `{"id":10,"title":"Event ten","eventType":"ALARM","startTime":1785214500000,"endTime":0,"products":[],"regions":[{"regionId":"ap-southeast-5"}]}`
	details := `{"code":200,"success":true,"data":[{"eventDetails":{"10":` + event + `},"productStatus":{"ecs":[{"eventId":10,"impactLevel":"ALARM"}]}}]}`
	body := `{"code":200,"success":true,"data":[{"type":{"typeId":"computing","typeName":"Computing"},"productList":[{"productId":"ecs","productName":"Elastic Compute Service"}]}]}`
	srv, adapter := serve(t, fixtureServer{
		products:   body,
		status:     details,
		inprogress: `{"code":200,"success":true,"data":[` + event + `]}`,
	})

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL:      srv.URL + "/?region=ap-southeast-5",
		Endpoint: "ap-southeast-5",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want the same event once", rep.Incidents)
	}
	if got := rep.Incidents[0].SourceID; got != "alibaba:ap-southeast-5:10" {
		t.Errorf("SourceID = %q", got)
	}
}
