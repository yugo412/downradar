package azure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func serve(t *testing.T, page, feed string, failFeed bool) (*httptest.Server, *Azure) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/en-us/status":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(page))
		case "/feed":
			if failFeed {
				http.Error(w, "no feed", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte(feed))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewAzure(srv.Client())
}

func target(srv *httptest.Server, include ...string) adapters.Target {
	return adapters.Target{
		URL:     srv.URL + "/en-us/status",
		Kind:    KindAzure,
		Include: include,
		Spec:    map[string]any{"feed": srv.URL + "/feed"},
	}
}

func TestAzureFetchParsesTheMatrix(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "azure_status.html"), fixture(t, "azure_feed.xml"), false)

	rep, err := adapter.Fetch(context.Background(), target(srv))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major", rep.Global)
	}
	if rep.PageID != "azure.status.microsoft" {
		t.Errorf("PageID = %q, want the site identity", rep.PageID)
	}

	// The retired service is only ever "Not available", so it is not a row.
	if len(rep.Components) != 3 {
		t.Fatalf("components = %+v, want three", rep.Components)
	}
	want := []struct {
		name   string
		group  string
		status adapters.Health
	}{
		{"Azure Functions", "Compute", adapters.HealthDegraded},
		{"Virtual Machines", "Compute", adapters.HealthMajor},
		{"Virtual Network", "Networking", adapters.HealthMajor},
	}
	for i, tc := range want {
		c := rep.Components[i]
		if c.Name != tc.name || c.Group != tc.group || c.Status != tc.status {
			t.Errorf("component %d = %+v, want %+v", i, c, tc)
		}
	}

	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %+v, want the one from the feed", rep.Incidents)
	}
	item := rep.Incidents[0]
	if item.SourceID != "incident-1" || item.Name != "Azure incident" || item.Status != "investigating" {
		t.Errorf("incident = %+v", item)
	}
	if item.URL != "https://azure.status.microsoft/en-us/status/incident/1" {
		t.Errorf("incident URL = %q", item.URL)
	}
	if want := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC); !item.StartedAt.Equal(want) {
		t.Errorf("incident started = %v, want %v", item.StartedAt, want)
	}
}

func TestAzureKeepsOnlyTheChosenComponents(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "azure_status.html"), fixture(t, "azure_feed.xml"), false)

	rep, err := adapter.Fetch(context.Background(), target(srv, "virtual network"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "Virtual Network" {
		t.Errorf("components = %+v, want only Virtual Network", rep.Components)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want the worst service", rep.Global)
	}
}

func TestAzureFeedFailureKeepsTheMatrix(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "azure_status.html"), "", true)

	rep, err := adapter.Fetch(context.Background(), target(srv))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none when the feed fails", rep.Incidents)
	}
	if len(rep.Components) != 3 || rep.Global != adapters.HealthMajor {
		t.Errorf("the matrix was lost with the feed: %+v", rep)
	}
}

func TestAzureRejectsPagesItCannotRead(t *testing.T) {
	srv, adapter := serve(t, `<html><body>not the Azure status page</body></html>`, "", false)
	if _, err := adapter.Fetch(context.Background(), target(srv)); err == nil {
		t.Error("Fetch accepted a page that is not the Azure matrix")
	}
}
