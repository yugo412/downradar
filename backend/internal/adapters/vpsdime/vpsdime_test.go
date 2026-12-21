package vpsdime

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

func serve(t *testing.T, page string) (*httptest.Server, *VPSDime) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, page)
	}))
	t.Cleanup(srv.Close)
	return srv, NewVPSDime(srv.Client())
}

func TestVPSDimeFetchLivePage(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "vpsdime_status.html"))

	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		Slug: "vpsdime", URL: srv.URL + "/service-status",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if rep.PageID != pageID {
		t.Errorf("PageID = %q, want %q", rep.PageID, pageID)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if len(rep.Components) != 8 {
		t.Fatalf("components = %d, want 8 locations", len(rep.Components))
	}
	wantLocations := []struct {
		id   string
		name string
	}{
		{"dallas-us", "Dallas, US"},
		{"los-angeles-us", "Los Angeles, US"},
		{"new-jersey-us", "New Jersey, US"},
		{"seattle-us", "Seattle, US"},
		{"amsterdam-nl", "Amsterdam, NL"},
		{"coventry-uk-legacy", "Coventry, UK (legacy)"},
		{"london-uk", "London, UK"},
		{"maidenhead-uk-legacy", "Maidenhead, UK (legacy)"},
	}
	for i, want := range wantLocations {
		c := rep.Components[i]
		if c.SourceID != want.id || c.Name != want.name || c.Status != adapters.HealthOK || c.Position != i+1 {
			t.Errorf("component %d = %+v, want %+v", i, c, want)
		}
	}

	if len(rep.Incidents) != 10 {
		t.Fatalf("incidents = %d, want 10 on the first page", len(rep.Incidents))
	}
	first := rep.Incidents[0]
	if first.SourceID != "incident-18" || first.Name != "Some nodes are rebooted due to a kernel bug causing deadlocks" {
		t.Errorf("first incident = %+v", first)
	}
	if first.Status != "resolved" || first.ResolvedAt == nil {
		t.Errorf("first incident status/resolved = %q/%v, want resolved with an end", first.Status, first.ResolvedAt)
	}
	if !strings.Contains(first.Impact, "Dallas, US: Linux VPS") {
		t.Errorf("first incident impact = %q, want the affected locations", first.Impact)
	}
	if want := time.Date(2026, 12, 3, 8, 3, 0, 0, time.UTC); !first.StartedAt.Equal(want) {
		t.Errorf("first incident started = %v, want %v", first.StartedAt, want)
	}
	if want := time.Date(2026, 12, 3, 16, 2, 0, 0, time.UTC); !first.ResolvedAt.Equal(want) {
		t.Errorf("first incident resolved = %v, want %v", *first.ResolvedAt, want)
	}
	if first.URL != srv.URL+"/service-status#incident-18" {
		t.Errorf("first incident URL = %q", first.URL)
	}
}

func TestVPSDimeFetchActiveStates(t *testing.T) {
	page := `<html><body>
<div class="status-overall" id="status-overall"><div class="status-overall-copy"><strong>Some systems are experiencing issues</strong></div></div>
<table class="status-table" id="status-table"><tbody>
<tr><th scope="row">Dallas, US</th><td>Linux VPS</td><td><strong class="record-state record-state--investigating">Open incident</strong></td></tr>
<tr><th scope="row">Amsterdam, NL</th><td>Linux VPS</td><td><strong class="record-state record-state--in-progress">Maintenance in progress</strong></td></tr>
<tr><th scope="row">Seattle, US</th><td>Linux VPS</td><td><strong class="record-state record-state--scheduled">Maintenance scheduled</strong></td></tr>
<tr><th scope="row">London, UK</th><td>Linux VPS</td><td><strong class="record-state record-state--completed">Operational</strong></td></tr>
</tbody></table>
<section class="status-record-section" id="incidents">
<details class="record-row" id="incident-19"><summary><time datetime="2026-12-20T08:00">20 DEC 2026</time><h3>Dallas node offline</h3><span class="record-meta"><span>Dallas, US</span><span aria-hidden="true">·</span><strong class="record-state record-state--monitoring">Monitoring</strong></span><span class="record-summary">Lasted 1 hour. Affected: Dallas, US: Linux VPS.</span><i class="record-toggle" aria-hidden="true"></i></summary>
<div class="record-detail"><ol class="incident-timeline">
<li class="incident-update is-investigating"><strong>Investigating</strong><time datetime="2026-12-20T08:00">20 Dec 2026, 08:00 CST</time><div class="incident-update-body"><p>Looking into a node.</p></div></li>
<li class="incident-update is-monitoring"><strong>Monitoring</strong><time datetime="2026-12-20T09:00">20 Dec 2026, 09:00 CST</time><div class="incident-update-body"><p>The node is back, watching it.</p></div></li>
</ol></div>
</details>
<details class="record-row" id="incident-20"><summary><time datetime="2026-12-21T01:30">21 DEC 2026</time><h3>Amsterdam network maintenance</h3><span class="record-meta"><span>Amsterdam, NL</span><span aria-hidden="true">·</span><strong class="record-state record-state--resolved">Resolved</strong></span><span class="record-summary">Lasted 30 minutes. Affected: Amsterdam, NL: Linux VPS.</span><i class="record-toggle" aria-hidden="true"></i></summary>
<div class="record-detail"><ol class="incident-timeline">
<li class="incident-update is-investigating"><strong>Investigating</strong><time datetime="2026-12-21T01:30">21 Dec 2026, 01:30 CST</time><div class="incident-update-body"><p>Work started.</p></div></li>
<li class="incident-update is-resolution"><strong>Resolved</strong><time datetime="2026-12-21T02:00">21 Dec 2026, 02:00 CST</time><div class="incident-update-body"><p>Work finished.</p></div></li>
</ol></div>
</details>
</section>
</body></html>`

	srv, adapter := serve(t, page)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/service-status"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major from the open incident", rep.Global)
	}
	want := []adapters.Health{
		adapters.HealthMajor,
		adapters.HealthDegraded,
		adapters.HealthMaintenance,
		adapters.HealthOK,
	}
	if len(rep.Components) != len(want) {
		t.Fatalf("components = %+v, want %d", rep.Components, len(want))
	}
	for i, health := range want {
		if rep.Components[i].Status != health {
			t.Errorf("component %s = %q, want %q", rep.Components[i].Name, rep.Components[i].Status, health)
		}
	}

	if len(rep.Incidents) != 2 {
		t.Fatalf("incidents = %+v, want two", rep.Incidents)
	}
	open := rep.Incidents[0]
	if open.SourceID != "incident-19" || open.Status != "monitoring" || open.ResolvedAt != nil {
		t.Errorf("open incident = %+v, want monitoring and unresolved", open)
	}
	if open.Impact != "Dallas, US: Linux VPS" {
		t.Errorf("open incident impact = %q", open.Impact)
	}
	if wantStart := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC); !open.StartedAt.Equal(wantStart) {
		t.Errorf("open incident started = %v, want %v", open.StartedAt, wantStart)
	}
	resolved := rep.Incidents[1]
	if resolved.Status != "resolved" || resolved.ResolvedAt == nil {
		t.Errorf("resolved incident = %+v", resolved)
	}
	if wantEnd := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC); resolved.ResolvedAt == nil || !resolved.ResolvedAt.Equal(wantEnd) {
		t.Errorf("resolved incident end = %v, want %v", resolved.ResolvedAt, wantEnd)
	}
}

func TestVPSDimeKeepsOnlyChosenLocations(t *testing.T) {
	srv, adapter := serve(t, fixture(t, "vpsdime_status.html"))
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/service-status", Include: []string{"london, uk"},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "London, UK" {
		t.Errorf("components = %+v, want only London, UK", rep.Components)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
}

func TestVPSDimeRejectsAnotherPage(t *testing.T) {
	srv, adapter := serve(t, `<html><body>not here</body></html>`)
	if _, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL}); err == nil {
		t.Error("Fetch accepted a page with no location table")
	}
}

func TestVPSDimeReadsWinterAndSummerTimes(t *testing.T) {
	cases := map[string]time.Time{
		"2026-12-03T02:03": time.Date(2026, 12, 3, 8, 3, 0, 0, time.UTC),
		"2026-07-03T02:03": time.Date(2026, 7, 3, 7, 3, 0, 0, time.UTC),
		"2026-03-18T12:02": time.Date(2026, 3, 18, 17, 2, 0, 0, time.UTC),
		"2026-03-01T12:02": time.Date(2026, 3, 1, 18, 2, 0, 0, time.UTC),
		"":                 {},
	}
	for input, want := range cases {
		if got := pageTime(input); !got.Equal(want) {
			t.Errorf("pageTime(%q) = %v, want %v", input, got, want)
		}
	}
}
