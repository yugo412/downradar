package store

import (
	"context"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func statusComponents(major, ok int, group string) []adapters.ComponentStatus {
	out := make([]adapters.ComponentStatus, 0, major+ok)
	for i := 0; i < major; i++ {
		out = append(out, adapters.ComponentStatus{
			SourceID: "major-" + string(rune('a'+i)), Name: "Major", Group: group,
			Position: i + 1, Status: adapters.HealthMajor,
		})
	}
	for i := 0; i < ok; i++ {
		out = append(out, adapters.ComponentStatus{
			SourceID: "ok-" + string(rune('a'+i)), Name: "OK", Group: "Core",
			Position: major + i + 1, Status: adapters.HealthOK,
		})
	}
	return out
}

func TestApplyReportVendorMajorBecomesMetadata(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("drb-status")
	id := testService(t, st, slug)
	if _, err := st.pool.Exec(ctx, `
		update services set status = 'published', visibility = 'public' where id = $1`, id); err != nil {
		t.Fatalf("publish service: %v", err)
	}

	components := statusComponents(2, 13, "Washify")
	seen := time.Date(2026, 12, 31, 8, 57, 0, 0, time.UTC)
	for i := range components {
		components[i].ChangedAt = seen
	}
	rep := adapters.Report{
		Kind:            "statusio",
		Global:          adapters.HealthMajor,
		FetchedAt:       seen,
		SourceUpdatedAt: time.Date(2026, 12, 27, 21, 18, 0, 0, time.UTC),
		Components:      components,
	}
	if _, err := st.ApplyReport(ctx, id, rep); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	var status, source, reported, derived string
	var sourceUpdated time.Time
	if err := st.pool.QueryRow(ctx, `
		select status, status_source, reported_status, derived_status, source_updated_at
		from service_state where service_id = $1`, id).Scan(
		&status, &source, &reported, &derived, &sourceUpdated); err != nil {
		t.Fatalf("read service_state: %v", err)
	}
	if status != "ok" || source != "derived" || reported != "major" || derived != "ok" {
		t.Errorf("service_state = (%q, %q, %q, %q), want (ok, derived, major, ok)", status, source, reported, derived)
	}
	wantSourceUpdated := time.Date(2026, 12, 27, 21, 18, 0, 0, time.UTC)
	if !sourceUpdated.Equal(wantSourceUpdated) {
		t.Errorf("source_updated_at = %s, want %s", sourceUpdated, wantSourceUpdated)
	}

	detail, err := st.GetVendor(ctx, slug, Viewer{})
	if err != nil {
		t.Fatalf("GetVendor: %v", err)
	}
	if detail.Status != "ok" || detail.StatusSource != "derived" || detail.ReportedStatus != "major" ||
		detail.DerivedStatus != "ok" {
		t.Errorf("detail status fields = %+v", detail.VendorSummary)
	}
	if !detail.StatusInconsistent || !detail.StatusStale {
		t.Errorf("detail inconsistent/stale = %v/%v, want both true", detail.StatusInconsistent, detail.StatusStale)
	}
	if detail.Scope.Affected != 2 || detail.Scope.Total != 15 || len(detail.Scope.Groups) != 1 || detail.Scope.Groups[0] != "Washify" {
		t.Errorf("detail scope = %+v, want 2 of 15 in Washify", detail.Scope)
	}
	if detail.StatusSourceUpdatedAt == nil || !detail.StatusSourceUpdatedAt.Equal(wantSourceUpdated) {
		t.Errorf("detail statusSourceUpdatedAt = %v, want %s", detail.StatusSourceUpdatedAt, wantSourceUpdated)
	}

	list, err := st.ListVendors(ctx)
	if err != nil {
		t.Fatalf("ListVendors: %v", err)
	}
	var listed *VendorSummary
	for i := range list {
		if list[i].Slug == slug {
			listed = &list[i]
		}
	}
	if listed == nil {
		t.Fatalf("%s missing from list", slug)
	}
	if listed.Status != "ok" || listed.StatusSource != "derived" || listed.ReportedStatus != "major" ||
		!listed.StatusInconsistent || !listed.StatusStale || listed.Scope.Affected != 2 || listed.Scope.Total != 15 {
		t.Errorf("list status metadata = %+v", *listed)
	}
}

func TestApplyReportEidoLikeInstatusResolvesOperational(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("eido-status")
	id := testService(t, st, slug)
	if _, err := st.pool.Exec(ctx, `
		update services set status = 'published', visibility = 'public' where id = $1`, id); err != nil {
		t.Fatalf("publish service: %v", err)
	}

	components := statusComponents(1, 10, "")
	components[0].Name = "Educate"
	rep := adapters.Report{
		Kind:       "instatus",
		Global:     adapters.HealthMajor,
		FetchedAt:  time.Now().UTC(),
		Components: components,
		Incidents: []adapters.Incident{{
			SourceID: "educate-outage", Name: "Educate outage", Status: "investigating",
			Impact: "major", StartedAt: time.Now().UTC().Add(-time.Hour),
		}},
	}
	if _, err := st.ApplyReport(ctx, id, rep); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	var status, source, reported, derived string
	if err := st.pool.QueryRow(ctx, `
		select status, status_source, reported_status, derived_status
		from service_state where service_id = $1`, id).Scan(
		&status, &source, &reported, &derived); err != nil {
		t.Fatalf("read service_state: %v", err)
	}
	if status != "ok" || source != "derived" || reported != "major" || derived != "ok" {
		t.Errorf("eido state = (%q, %q, %q, %q), want (ok, derived, major, ok)", status, source, reported, derived)
	}
	detail, err := st.GetVendor(ctx, slug, Viewer{})
	if err != nil {
		t.Fatalf("GetVendor: %v", err)
	}
	if detail.Status != "ok" || !detail.StatusInconsistent || detail.Scope.Affected != 1 || detail.Scope.Total != 11 {
		t.Errorf("eido detail = %+v", detail.VendorSummary)
	}
	if len(detail.Incidents) != 1 || detail.Incidents[0].Impact != "major" {
		t.Errorf("eido incidents = %+v", detail.Incidents)
	}
}

func TestApplyReportComponentMajorityAndMaintenanceIgnored(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("derived-minority")
	id := testService(t, st, slug)

	components := statusComponents(1, 66, "API")
	rep := adapters.Report{
		Kind:       "statusiq",
		Global:     adapters.HealthMajor,
		FetchedAt:  time.Now().UTC(),
		Components: components,
	}
	if _, err := st.ApplyReport(ctx, id, rep); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	var status, source, derived string
	if err := st.pool.QueryRow(ctx, `
		select status, status_source, derived_status from service_state where service_id = $1`, id).Scan(
		&status, &source, &derived); err != nil {
		t.Fatalf("read service_state: %v", err)
	}
	if status != "ok" || source != "derived" || derived != "ok" {
		t.Errorf("minority derived = (%q, %q, %q), want (ok, derived, ok)", status, source, derived)
	}

	maintenance := adapters.Report{
		Kind:      "statusiq",
		FetchedAt: time.Now().UTC().Add(time.Minute),
		Components: []adapters.ComponentStatus{
			{SourceID: "degraded", Name: "Degraded", Position: 1, Status: adapters.HealthDegraded},
			{SourceID: "maint", Name: "Maintenance", Position: 2, Status: adapters.HealthMaintenance},
			{SourceID: "unknown", Name: "Unknown", Position: 3, Status: adapters.HealthUnknown},
		},
	}
	if _, err := st.ApplyReport(ctx, id, maintenance); err != nil {
		t.Fatalf("ApplyReport maintenance: %v", err)
	}
	if err := st.pool.QueryRow(ctx, `select status from service_state where service_id = $1`, id).Scan(&status); err != nil {
		t.Fatalf("read maintenance status: %v", err)
	}
	if status != "degraded" {
		t.Errorf("status with maintenance/unknown = %q, want degraded", status)
	}

	single := adapters.Report{
		Kind:      "statusiq",
		FetchedAt: time.Now().UTC().Add(2 * time.Minute),
		Components: []adapters.ComponentStatus{{
			SourceID: "only", Name: "Only", Position: 1, Status: adapters.HealthMaintenance,
		}},
	}
	if _, err := st.ApplyReport(ctx, id, single); err != nil {
		t.Fatalf("ApplyReport single maintenance: %v", err)
	}
	if err := st.pool.QueryRow(ctx, `select status from service_state where service_id = $1`, id).Scan(&status); err != nil {
		t.Fatalf("read single status: %v", err)
	}
	if status != "maintenance" {
		t.Errorf("single maintenance status = %q, want maintenance", status)
	}
}

func TestApplyReportMajorityOutageAndSingleComponentStayMajor(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name       string
		components []adapters.ComponentStatus
		want       string
	}{
		{"wide", statusComponents(24, 24, "Cloud"), "major"},
		{"single", statusComponents(1, 0, "API"), "major"},
		{"half", statusComponents(1, 1, "API"), "major"},
		{"minority", statusComponents(1, 3, "API"), "ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := testService(t, st, uniqueName("derived-major-"+tc.name))
			if _, err := st.ApplyReport(ctx, id, adapters.Report{
				Kind:       "aws",
				FetchedAt:  time.Now().UTC(),
				Components: tc.components,
			}); err != nil {
				t.Fatalf("ApplyReport: %v", err)
			}
			var status, source string
			if err := st.pool.QueryRow(ctx, `
				select status, coalesce(status_source, '') from service_state where service_id = $1`, id).Scan(
				&status, &source); err != nil {
				t.Fatalf("read service_state: %v", err)
			}
			if status != tc.want || source != "derived" {
				t.Errorf("status = (%q, %q), want (%q, derived)", status, source, tc.want)
			}
		})
	}
}

func TestApplyReportIncludeFilterDerivesFromWatchedComponents(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	id := testService(t, st, uniqueName("include-status"))
	if _, err := st.pool.Exec(ctx,
		`update services set include_components = array['watched'] where id = $1`, id); err != nil {
		t.Fatalf("set include filter: %v", err)
	}

	rep := adapters.Report{
		Kind:      "statuspage",
		Global:    adapters.HealthMajor,
		FetchedAt: time.Now().UTC(),
		Components: []adapters.ComponentStatus{{
			SourceID: "w", Name: "watched", Position: 1, Status: adapters.HealthOK,
		}},
	}
	if _, err := st.ApplyReport(ctx, id, rep); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	var status, source, reported string
	if err := st.pool.QueryRow(ctx, `
		select status, status_source, reported_status from service_state where service_id = $1`, id).Scan(&status, &source, &reported); err != nil {
		t.Fatalf("read service_state: %v", err)
	}
	if status != "ok" || source != "derived" || reported != "major" {
		t.Errorf("include-filtered status = (%q, %q, %q), want (ok, derived, major)", status, source, reported)
	}
}

func TestApplyReportLegacyDerivedDowngradeDoesNotEnqueueAlert(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	id := alertService(t, st, uniqueName("legacy-downgrade"))
	if err := st.SubscribeAlert(ctx, id, nil, EmailOnly("legacy@example.com", "token-legacy", WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}

	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Kind:       "statusiq",
		Global:     adapters.HealthMajor,
		FetchedAt:  time.Now().UTC().Add(-time.Hour),
		Components: statusComponents(1, 66, "API"),
	}); err != nil {
		t.Fatalf("baseline ApplyReport: %v", err)
	}
	if queuedFor(t, st, id) != 0 {
		t.Fatalf("baseline queued an alert")
	}
	if _, err := st.pool.Exec(ctx, `
		update service_state
		set status = 'major', status_source = null, reported_status = null, derived_status = null
		where service_id = $1`, id); err != nil {
		t.Fatalf("simulate legacy row: %v", err)
	}

	if _, err := st.ApplyReport(ctx, id, adapters.Report{
		Kind:       "statusiq",
		Global:     adapters.HealthMajor,
		FetchedAt:  time.Now().UTC(),
		Components: statusComponents(1, 66, "API"),
	}); err != nil {
		t.Fatalf("first poll after migration: %v", err)
	}
	if n := queuedFor(t, st, id); n != 0 {
		t.Errorf("legacy downgrade queued %d alerts, want none", n)
	}
	var status, source string
	if err := st.pool.QueryRow(ctx, `
		select status, status_source from service_state where service_id = $1`, id).Scan(&status, &source); err != nil {
		t.Fatalf("read corrected state: %v", err)
	}
	if status != "ok" || source != "derived" {
		t.Errorf("corrected state = (%q, %q), want (ok, derived)", status, source)
	}
}
