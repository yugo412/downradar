package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

// A live event carries the same row the catalogue list would show. Reading it
// by id is what keeps a poll from listing the whole site to publish one vendor.
func TestVendorSummaryByIDMatchesTheCatalogueRow(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("live")
	id := testService(t, st, slug)
	if _, err := st.pool.Exec(ctx,
		`update services set region = 'sgp' where id = $1`, id); err != nil {
		t.Fatalf("set the region: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, reportWith(adapters.HealthDegraded)); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	got, err := st.VendorSummaryByID(ctx, id)
	if err != nil {
		t.Fatalf("VendorSummaryByID: %v", err)
	}

	vendors, err := st.ListVendors(ctx)
	if err != nil {
		t.Fatalf("ListVendors: %v", err)
	}
	var listed *VendorSummary
	for i := range vendors {
		if vendors[i].Slug == slug {
			listed = &vendors[i]
		}
	}
	if listed == nil {
		t.Fatalf("%s is missing from the catalogue list", slug)
	}
	if got.Slug != listed.Slug || got.Status != listed.Status ||
		got.Components != listed.Components || got.Degraded != listed.Degraded ||
		got.Region != listed.Region {
		t.Errorf("live row = %+v, catalogue row = %+v", *got, *listed)
	}
	if got.Region != "sgp" {
		t.Errorf("live row region = %q, want sgp", got.Region)
	}
	if got.LastPolledAt == nil {
		t.Error("the live row carries no last poll")
	}
}

// A row that is not on the public catalogue has nothing to push.
func TestVendorSummaryByIDSkipsAPrivateRow(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("live-private")
	id := testService(t, st, slug)
	if _, err := st.pool.Exec(ctx,
		`update services set visibility = 'private' where id = $1`, id); err != nil {
		t.Fatalf("make the row private: %v", err)
	}

	if _, err := st.VendorSummaryByID(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("VendorSummaryByID on a private row = %v, want ErrNotFound", err)
	}
}

// A page draws the latest incident rows from the change feed, and a resolved
// incident is not a status change. A poll that touched only an incident has to
// count as a change or the incident list would never update.
func TestApplyReportCountsAnIncidentAsAChange(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("incident-change")
	id := testService(t, st, slug)

	base := reportWith(adapters.HealthOK)
	base.Incidents = []adapters.Incident{{
		SourceID:  "inc-1",
		Name:      "API latency",
		Status:    "investigating",
		StartedAt: time.Now().UTC().Add(-time.Hour),
	}}
	if _, err := st.ApplyReport(ctx, id, base); err != nil {
		t.Fatalf("ApplyReport baseline: %v", err)
	}

	// Same service and component status, but the incident is now resolved.
	resolvedAt := time.Now().UTC()
	resolved := base
	resolved.Incidents = []adapters.Incident{{
		SourceID:   "inc-1",
		Name:       "API latency",
		Status:     "resolved",
		StartedAt:  base.Incidents[0].StartedAt,
		ResolvedAt: &resolvedAt,
	}}
	changed, err := st.ApplyReport(ctx, id, resolved)
	if err != nil {
		t.Fatalf("ApplyReport resolved: %v", err)
	}
	if !changed {
		t.Fatal("resolving an incident reported no change")
	}
}

// A poll that brings back the same state and the same incidents is not a change.
func TestApplyReportIsQuietWhenNothingMoved(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("incident-quiet")
	id := testService(t, st, slug)

	rep := reportWith(adapters.HealthOK)
	rep.Incidents = []adapters.Incident{{
		SourceID:  "inc-1",
		Name:      "API latency",
		Status:    "investigating",
		StartedAt: time.Now().UTC().Add(-time.Hour),
	}}
	if _, err := st.ApplyReport(ctx, id, rep); err != nil {
		t.Fatalf("ApplyReport baseline: %v", err)
	}
	changed, err := st.ApplyReport(ctx, id, rep)
	if err != nil {
		t.Fatalf("ApplyReport repeat: %v", err)
	}
	if changed {
		t.Fatal("an unchanged poll reported a change")
	}
}
