package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/catalog"
	"downradar.info/backend/internal/store"
)

func TestVendorAPIExposesVendorReportedScopeAndStaleness(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.Catalog = catalog.Catalog{Profiles: catalog.Profiles{
			"statusio": {Kind: "statusio"},
		}}
	})
	ctx := context.Background()
	name := fmt.Sprintf("DRB Test %d", time.Now().UnixNano())
	slug, err := st.CreateService(ctx, store.NewService{
		Name: name, URL: "https://status.example.com", Profile: "statusio",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.DeleteService(context.Background(), slug)
	})
	serviceID, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}

	seen := time.Date(2026, 12, 31, 8, 57, 0, 0, time.UTC)
	components := make([]adapters.ComponentStatus, 0, 15)
	for i := 0; i < 15; i++ {
		status := adapters.HealthOK
		group := "Core"
		switch i {
		case 0, 1:
			status = adapters.HealthMajor
			group = "Washify"
		}
		components = append(components, adapters.ComponentStatus{
			SourceID: fmt.Sprintf("c%d", i), Name: fmt.Sprintf("Component %d", i),
			Group: group, Position: i + 1, Status: status, ChangedAt: seen,
		})
	}
	if _, err := st.ApplyReport(ctx, serviceID, adapters.Report{
		Kind:            "statusio",
		Global:          adapters.HealthMajor,
		FetchedAt:       seen,
		SourceUpdatedAt: time.Date(2026, 12, 27, 21, 18, 0, 0, time.UTC),
		Components:      components,
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail = %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Status             string            `json:"status"`
		StatusSource       string            `json:"statusSource"`
		ReportedStatus     string            `json:"reportedStatus"`
		DerivedStatus      string            `json:"derivedStatus"`
		StatusInconsistent bool              `json:"statusInconsistent"`
		StatusStale        bool              `json:"statusStale"`
		Scope              store.StatusScope `json:"scope"`
		SupportsIncidents  bool              `json:"supportsIncidents"`
		Incidents          []json.RawMessage `json:"incidents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Status != "ok" || detail.StatusSource != "derived" || detail.ReportedStatus != "major" ||
		detail.DerivedStatus != "ok" {
		t.Errorf("status fields = %+v", detail)
	}
	if !detail.StatusInconsistent || !detail.StatusStale {
		t.Errorf("inconsistent/stale = %v/%v, want both true", detail.StatusInconsistent, detail.StatusStale)
	}
	if detail.Scope.Affected != 2 || detail.Scope.Total != 15 || len(detail.Scope.Groups) != 1 ||
		detail.Scope.Groups[0] != "Washify" {
		t.Errorf("scope = %+v", detail.Scope)
	}
	if !detail.SupportsIncidents {
		t.Error("statusio profile should expose supportsIncidents")
	}
	if len(detail.Incidents) != 0 {
		t.Errorf("incidents = %d, want none", len(detail.Incidents))
	}

	rec = call(t, router, http.MethodGet, "/api/v1/vendors", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Vendors []store.VendorSummary `json:"vendors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	listed := vendorInList(list.Vendors, slug)
	if listed == nil {
		t.Fatalf("%s missing from list", slug)
	}
	if listed.Status != "ok" || listed.StatusSource != "derived" || !listed.StatusInconsistent ||
		!listed.StatusStale || listed.Scope.Affected != 2 || listed.Scope.Total != 15 {
		t.Errorf("listed = %+v", *listed)
	}
}

func TestEidoVendorAPIResolvesOperational(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.Catalog = catalog.Catalog{Profiles: catalog.Profiles{
			"instatus": {Kind: "instatus"},
		}}
	})
	ctx := context.Background()
	name := fmt.Sprintf("EIDO Test %d", time.Now().UnixNano())
	slug, err := st.CreateService(ctx, store.NewService{
		Name: name, URL: "https://eido-systems.instatus.com/", Profile: "instatus",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { _, _ = st.DeleteService(context.Background(), slug) })
	serviceID, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	components := make([]adapters.ComponentStatus, 0, 11)
	for i := 0; i < 11; i++ {
		status := adapters.HealthOK
		name := fmt.Sprintf("Component %d", i)
		if i == 0 {
			status = adapters.HealthMajor
			name = "Educate"
		}
		components = append(components, adapters.ComponentStatus{
			SourceID: fmt.Sprintf("c%d", i), Name: name, Position: i + 1, Status: status,
		})
	}
	if _, err := st.ApplyReport(ctx, serviceID, adapters.Report{
		Kind:       "instatus",
		Global:     adapters.HealthMajor,
		FetchedAt:  time.Now().UTC(),
		Components: components,
		Incidents: []adapters.Incident{{
			SourceID: "educate", Name: "Educate outage", Status: "investigating",
			Impact: "major", StartedAt: time.Now().UTC(),
		}},
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail = %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Status             string               `json:"status"`
		StatusSource       string               `json:"statusSource"`
		ReportedStatus     string               `json:"reportedStatus"`
		DerivedStatus      string               `json:"derivedStatus"`
		StatusInconsistent bool                 `json:"statusInconsistent"`
		Scope              store.StatusScope    `json:"scope"`
		Incidents          []store.IncidentView `json:"incidents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Status != "ok" || detail.StatusSource != "derived" || detail.ReportedStatus != "major" ||
		detail.DerivedStatus != "ok" || !detail.StatusInconsistent {
		t.Errorf("eido status fields = %+v", detail)
	}
	if detail.Scope.Affected != 1 || detail.Scope.Total != 11 {
		t.Errorf("eido scope = %+v, want 1 of 11", detail.Scope)
	}
	if len(detail.Incidents) != 1 || detail.Incidents[0].Impact != "major" {
		t.Errorf("eido incidents = %+v", detail.Incidents)
	}
	rec = call(t, router, http.MethodGet, "/api/v1/vendors", "", "")
	var list struct {
		Vendors []store.VendorSummary `json:"vendors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	listed := vendorInList(list.Vendors, slug)
	if listed == nil || listed.Status != "ok" {
		t.Errorf("eido listed = %+v", listed)
	}
}
