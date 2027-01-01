package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/store"
)

func TestHomeAPIReturnsBoundedIssuesAndAggregates(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()

	mk := func(name string, comps []adapters.ComponentStatus, pinned bool, incident *adapters.Incident) {
		slug, err := st.CreateService(ctx, store.NewService{
			Name: name, URL: "https://status.example.com/" + name, Profile: "statusiq",
		})
		if err != nil {
			t.Fatalf("CreateService %s: %v", name, err)
		}
		t.Cleanup(func() { _, _ = st.DeleteService(context.Background(), slug) })
		id, _, err := st.PublicService(ctx, slug)
		if err != nil {
			t.Fatalf("PublicService %s: %v", name, err)
		}
		rep := adapters.Report{
			Kind: "statusiq", FetchedAt: time.Now().UTC(), Components: comps,
		}
		if incident != nil {
			rep.Incidents = []adapters.Incident{*incident}
		}
		if _, err := st.ApplyReport(ctx, id, rep); err != nil {
			t.Fatalf("ApplyReport %s: %v", name, err)
		}
		if pinned {
			if err := st.SetServicePinned(ctx, slug, true); err != nil {
				t.Fatalf("SetServicePinned %s: %v", name, err)
			}
		}
	}
	mk(fmt.Sprintf("Home Major %d", time.Now().UnixNano()), []adapters.ComponentStatus{
		{SourceID: "a", Name: "A", Position: 1, Status: adapters.HealthMajor},
		{SourceID: "b", Name: "B", Position: 2, Status: adapters.HealthMajor},
		{SourceID: "c", Name: "C", Position: 3, Status: adapters.HealthOK},
	}, true, &adapters.Incident{
		SourceID: "inc", Name: "Major incident", Status: "investigating",
		Impact: "major", StartedAt: time.Now().UTC(),
	})
	mk(fmt.Sprintf("Home Partial %d", time.Now().UnixNano()), []adapters.ComponentStatus{
		{SourceID: "a", Name: "A", Position: 1, Status: adapters.HealthPartial},
		{SourceID: "b", Name: "B", Position: 2, Status: adapters.HealthPartial},
		{SourceID: "c", Name: "C", Position: 3, Status: adapters.HealthOK},
	}, false, nil)

	rec := call(t, router, http.MethodGet, "/api/v1/home?limit=1&offset=0", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("home = %d: %s", rec.Code, rec.Body.String())
	}
	var home struct {
		Stats struct {
			Total         int `json:"total"`
			Operational   int `json:"operational"`
			Degraded      int `json:"degraded"`
			Major         int `json:"major"`
			ProviderCount int `json:"providerCount"`
			IssueCount    int `json:"issueCount"`
		} `json:"stats"`
		Pinned          []store.VendorSummary `json:"pinned"`
		Issues          []store.VendorSummary `json:"issues"`
		IssueTotal      int                   `json:"issueTotal"`
		Limit           int                   `json:"limit"`
		Offset          int                   `json:"offset"`
		RecentIncidents []store.HomeIncident  `json:"recentIncidents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &home); err != nil {
		t.Fatalf("decode home: %v", err)
	}
	if len(home.Issues) != 1 || home.Limit != 1 || home.IssueTotal < 2 {
		t.Errorf("issues page = %d (limit %d, total %d), want one of at least two", len(home.Issues), home.Limit, home.IssueTotal)
	}
	if len(home.Pinned) != 1 || !home.Pinned[0].Pinned {
		t.Errorf("pinned = %+v, want one pinned row", home.Pinned)
	}
	if home.Stats.Total < 2 || home.Stats.Major < 1 || home.Stats.IssueCount < 2 || home.Stats.ProviderCount < 1 {
		t.Errorf("stats = %+v", home.Stats)
	}
	if len(home.RecentIncidents) != 1 || home.RecentIncidents[0].Name != "Major incident" {
		t.Errorf("recent incidents = %+v", home.RecentIncidents)
	}
	if len(home.RecentIncidents) == 1 && home.RecentIncidents[0].DegradedComponents != 2 {
		t.Errorf("recent incident affected = %d, want 2", home.RecentIncidents[0].DegradedComponents)
	}
	body := rec.Body.String()
	if strings.Contains(body, "componentsList") {
		t.Error("home payload carries component lists")
	}
	if len(body) > 20000 {
		t.Errorf("home payload is unexpectedly large: %d bytes", len(body))
	}

	rec = call(t, router, http.MethodGet, "/api/v1/home?limit=1&offset=1", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("home offset = %d: %s", rec.Code, rec.Body.String())
	}
	var page2 struct {
		Issues []store.VendorSummary `json:"issues"`
		Offset int                   `json:"offset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(page2.Issues) != 1 || page2.Offset != 1 {
		t.Errorf("page2 = %d issues offset %d", len(page2.Issues), page2.Offset)
	}

	rec = call(t, router, http.MethodGet, "/api/v1/home?limit=0", "", "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("limit 0 status = %d, want 400", rec.Code)
	}
}
