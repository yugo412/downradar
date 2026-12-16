package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

func vendorInList(vendors []store.VendorSummary, slug string) *store.VendorSummary {
	for i := range vendors {
		if vendors[i].Slug == slug {
			return &vendors[i]
		}
	}
	return nil
}

// A public monitor is part of the public catalogue just like a status page, with
// its check URLs, owner display name and cadence in the detail answer.
func TestPublicMonitorDetailCarriesMonitorMetadata(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	ownerCookie := sessionFor(t, st, owner)

	created := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-public-pages",
		"visibility":"public",
		"pollIntervalSeconds":1800,
		"components":[
			{"name":"Home","url":"https://pages-home.example.com/"},
			{"name":"API","url":"https://pages-api.example.com/health"}
		]
	}`)
	slug := created.Slug

	rec := call(t, router, http.MethodGet, "/api/v1/vendors", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list vendors = %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Vendors []store.VendorSummary `json:"vendors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode vendors: %v", err)
	}
	listed := vendorInList(list.Vendors, slug)
	if listed == nil {
		t.Fatalf("public monitor %s is missing from /api/v1/vendors", slug)
	}
	if listed.Kind != store.ServiceKindMonitor {
		t.Errorf("list kind = %q, want monitor", listed.Kind)
	}
	if listed.OwnerName != owner.Name {
		t.Errorf("list ownerName = %q, want %q", listed.OwnerName, owner.Name)
	}
	if listed.PollIntervalSeconds != 1800 {
		t.Errorf("list pollIntervalSeconds = %d, want 1800", listed.PollIntervalSeconds)
	}
	if strings.Contains(rec.Body.String(), owner.Email) {
		t.Error("public vendor list exposes the owner's email address")
	}

	rec = call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public monitor detail = %d: %s", rec.Code, rec.Body.String())
	}
	var detail store.VendorDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Kind != store.ServiceKindMonitor {
		t.Errorf("detail kind = %q, want monitor", detail.Kind)
	}
	if detail.OwnerName != owner.Name {
		t.Errorf("detail ownerName = %q, want %q", detail.OwnerName, owner.Name)
	}
	if detail.PollIntervalSeconds != 1800 {
		t.Errorf("detail pollIntervalSeconds = %d, want 1800", detail.PollIntervalSeconds)
	}
	if detail.Components != 2 || len(detail.ComponentsList) != 2 {
		t.Fatalf("detail components = %d/%d, want two", detail.Components, len(detail.ComponentsList))
	}
	wantURLs := map[string]string{
		"Home": "https://pages-home.example.com/",
		"API":  "https://pages-api.example.com/health",
	}
	for _, component := range detail.ComponentsList {
		if wantURLs[component.Name] != component.URL {
			t.Errorf("%s url = %q, want %q", component.Name, component.URL, wantURLs[component.Name])
		}
	}
	if len(detail.Incidents) != 0 {
		t.Errorf("monitor incidents = %+v, want none", detail.Incidents)
	}
	if detail.GeneratedSummary != nil {
		t.Errorf("monitor generatedSummary = %+v, want none", detail.GeneratedSummary)
	}
	if strings.Contains(rec.Body.String(), owner.Email) {
		t.Error("public monitor detail exposes the owner's email address")
	}
}

// Hiding a monitor component only removes it from the public answer; staff still
// read it, with its check URL, from the components route.
func TestHiddenMonitorComponentIsStaffOnly(t *testing.T) {
	st, router := testRouter(t)
	owner := testUser(t, st, auth.RoleSubscriber)
	moderator := testUser(t, st, auth.RoleModerator)
	ownerCookie := sessionFor(t, st, owner)
	modCookie := sessionFor(t, st, moderator)

	created := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-hidden-pages",
		"visibility":"public",
		"components":[
			{"name":"Home","url":"https://hidden-home.example.com/"},
			{"name":"Secret","url":"https://hidden-secret.example.com/"}
		]
	}`)
	slug := created.Slug

	rec := call(t, router, http.MethodPatch, "/api/v1/services/"+slug+"/components",
		`{"sourceId":"c2","hidden":true}`, modCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("hide component = %d: %s", rec.Code, rec.Body.String())
	}

	rec = call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public monitor detail = %d: %s", rec.Code, rec.Body.String())
	}
	var detail store.VendorDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.ComponentsList) != 1 || detail.ComponentsList[0].SourceID != "c1" {
		t.Errorf("public components = %+v, want only c1", detail.ComponentsList)
	}
	if strings.Contains(rec.Body.String(), "Secret") || strings.Contains(rec.Body.String(), "hidden-secret") {
		t.Error("public monitor detail exposes the hidden component")
	}

	rec = call(t, router, http.MethodGet, "/api/v1/services/"+slug+"/components", "", modCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff components = %d: %s", rec.Code, rec.Body.String())
	}
	var staff struct {
		Components []store.ComponentView `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &staff); err != nil {
		t.Fatalf("decode components: %v", err)
	}
	var hidden *store.ComponentView
	for i := range staff.Components {
		if staff.Components[i].SourceID == "c2" {
			hidden = &staff.Components[i]
		}
	}
	if hidden == nil {
		t.Fatalf("staff components = %+v, want hidden c2", staff.Components)
	}
	if !hidden.Hidden || hidden.URL != "https://hidden-secret.example.com/" {
		t.Errorf("hidden staff component = %+v", hidden)
	}
}

// A private monitor stays out of the public list (which the sitemap and MCP
// read), the public detail, and other subscribers' views; its owner and staff
// still see it through the management routes.
func TestPrivateMonitorIsAbsentPubliclyAndPresentForOwner(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()
	owner := testUser(t, st, auth.RoleSubscriber)
	other := testUser(t, st, auth.RoleSubscriber)
	moderator := testUser(t, st, auth.RoleModerator)
	ownerCookie := sessionFor(t, st, owner)
	otherCookie := sessionFor(t, st, other)
	modCookie := sessionFor(t, st, moderator)

	created := createMonitorRequest(t, st, router, ownerCookie, `{
		"name":"zz-private-pages",
		"visibility":"private",
		"components":[{"name":"Home","url":"https://private-pages.example.com/"}]
	}`)
	slug := created.Slug

	rec := call(t, router, http.MethodGet, "/api/v1/vendors", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public vendor list = %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Vendors []store.VendorSummary `json:"vendors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode vendors: %v", err)
	}
	if vendorInList(list.Vendors, slug) != nil {
		t.Errorf("private monitor %s is in the public list", slug)
	}

	if rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("public private monitor detail = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug, "", otherCookie); rec.Code != http.StatusNotFound {
		t.Errorf("other subscriber reading private monitor = %d, want 404", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug+"/status", "", otherCookie); rec.Code != http.StatusNotFound {
		t.Errorf("other subscriber reading private monitor status = %d, want 404", rec.Code)
	}

	// The owner's dashboard list and detail include it.
	rec = call(t, router, http.MethodGet, "/api/v1/services", "", ownerCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner list = %d: %s", rec.Code, rec.Body.String())
	}
	var mine struct {
		Services []store.AdminService `json:"services"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mine); err != nil {
		t.Fatalf("decode owner list: %v", err)
	}
	found := false
	for _, service := range mine.Services {
		if service.Slug == slug && service.Kind == store.ServiceKindMonitor {
			found = true
		}
	}
	if !found {
		t.Errorf("owner list %+v is missing private monitor %s", mine.Services, slug)
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug, "", ownerCookie); rec.Code != http.StatusOK {
		t.Errorf("owner reading private monitor = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodGet, "/api/v1/services/"+slug+"/status", "", ownerCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reading private monitor status = %d: %s", rec.Code, rec.Body.String())
	}
	var detail store.VendorDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode private detail: %v", err)
	}
	if detail.Kind != store.ServiceKindMonitor || detail.OwnerName != owner.Name {
		t.Errorf("private monitor detail = %+v", detail.VendorSummary)
	}

	// Staff see it in the management list and can read its detail.
	rec = call(t, router, http.MethodGet, "/api/v1/services", "", modCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff list = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &mine); err != nil {
		t.Fatalf("decode staff list: %v", err)
	}
	found = false
	for _, service := range mine.Services {
		if service.Slug == slug {
			found = true
		}
	}
	if !found {
		t.Errorf("staff list is missing private monitor %s", slug)
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/services/"+slug+"/status", "", modCookie); rec.Code != http.StatusOK {
		t.Errorf("staff reading private monitor status = %d, want 200", rec.Code)
	}

	// The store public lookups the sitemap and MCP rely on leave it out.
	if _, err := st.GetVendor(ctx, slug, store.Public()); err == nil {
		t.Errorf("public GetVendor returned private monitor %s", slug)
	}
	if _, err := st.GetVendor(ctx, slug, store.Viewer{UserID: other.ID}); err == nil {
		t.Errorf("other subscriber GetVendor returned private monitor %s", slug)
	}
}

// A public monitor can be published on its own page; the name is the owner's
// display name, not the email.
func TestPublicMonitorSummaryHasOwnerDisplayName(t *testing.T) {
	st, router := testRouter(t)
	fresh, err := st.CreateUser(context.Background(),
		fmt.Sprintf("zz-pages-%d@example.com", time.Now().UnixNano()), "Owner Display", auth.RoleSubscriber, "h")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteUser(context.Background(), fresh.ID) })
	cookie := sessionFor(t, st, fresh)

	created := createMonitorRequest(t, st, router, cookie, `{
		"name":"zz-owner-name",
		"visibility":"public",
		"components":[{"name":"Web","url":"https://owner-name.example.com/"}]
	}`)
	rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+created.Slug, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail = %d: %s", rec.Code, rec.Body.String())
	}
	var detail store.VendorDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if detail.OwnerName != "Owner Display" {
		t.Errorf("ownerName = %q, want Owner Display", detail.OwnerName)
	}
	if strings.Contains(rec.Body.String(), fresh.Email) {
		t.Error("detail exposes owner email")
	}
}
