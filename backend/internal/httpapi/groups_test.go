package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

// A group reads in public, because the service page links to it for everybody.
// Naming, editing and removing one stay with staff.
func TestGroupsReadInPublicAndChangeWithStaff(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.Catalog = testHandlers().catalog
	})
	ctx := context.Background()

	admin := testUser(t, st, auth.RoleAdmin)
	adminCookie := sessionFor(t, st, admin)
	subscriber := testUser(t, st, auth.RoleSubscriber)
	subCookie := sessionFor(t, st, subscriber)

	name := fmt.Sprintf("zz-group-%d", time.Now().UnixNano())
	rec := call(t, router, http.MethodPost, "/api/v1/staff/groups",
		fmt.Sprintf(`{"name":%q,"url":"https://www.atlassian.com","logoUrl":"https://www.atlassian.com/logo.svg"}`, name),
		adminCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("creating a group = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created group: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteGroup(context.Background(), created.Slug) })

	if rec := call(t, router, http.MethodGet, "/api/v1/staff/groups", "", subCookie); rec.Code != http.StatusForbidden {
		t.Errorf("a subscriber listing groups = %d, want 403", rec.Code)
	}
	if rec := call(t, router, http.MethodPost, "/api/v1/staff/groups", `{"name":"nope"}`, subCookie); rec.Code != http.StatusForbidden {
		t.Errorf("a subscriber creating a group = %d, want 403", rec.Code)
	}

	group, err := st.GetGroup(ctx, created.Slug)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}

	serviceName := fmt.Sprintf("zz-group-service-%d", time.Now().UnixNano())
	serviceSlug, err := st.CreateService(ctx, store.NewService{
		Name:       serviceName,
		URL:        "https://status.example.com",
		Profile:    "statuspage-v2",
		Visibility: store.VisibilityPublic,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), serviceSlug) })

	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+serviceSlug,
		fmt.Sprintf(`{"groupId":%d}`, group.ID), adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("assigning a group = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec = call(t, router, http.MethodGet, "/api/v1/groups/"+created.Slug, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("the public group page = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Group struct {
			Name         string `json:"name"`
			ServiceCount int    `json:"serviceCount"`
			Services     []struct {
				Slug string `json:"slug"`
			} `json:"services"`
		} `json:"group"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode group page: %v", err)
	}
	if page.Group.Name != name || page.Group.ServiceCount != 1 {
		t.Errorf("group page = %+v", page.Group)
	}
	if len(page.Group.Services) != 1 || page.Group.Services[0].Slug != serviceSlug {
		t.Errorf("group services = %+v, want %s", page.Group.Services, serviceSlug)
	}

	rec = call(t, router, http.MethodGet, "/api/v1/vendors/"+serviceSlug, "", "")
	var vendor struct {
		Group *struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"group"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &vendor); err != nil {
		t.Fatalf("decode vendor: %v", err)
	}
	if vendor.Group == nil || vendor.Group.Slug != created.Slug || vendor.Group.Name != name {
		t.Errorf("vendor group = %+v", vendor.Group)
	}

	// A private row keeps its group but is not shown on the public page.
	privateSlug, err := st.CreateService(ctx, store.NewService{
		Name:       fmt.Sprintf("zz-private-%d", time.Now().UnixNano()),
		URL:        "https://status.example.com",
		Profile:    "statuspage-v2",
		Visibility: store.VisibilityPrivate,
		OwnerID:    &subscriber.ID,
	})
	if err != nil {
		t.Fatalf("CreateService private: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), privateSlug) })
	if err := st.UpdateService(ctx, privateSlug, store.ServicePatch{SetGroup: true, GroupID: &group.ID}); err != nil {
		t.Fatalf("assign private service: %v", err)
	}

	rec = call(t, router, http.MethodGet, "/api/v1/groups/"+created.Slug, "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode group page after private row: %v", err)
	}
	if len(page.Group.Services) != 1 {
		t.Errorf("the public page lists %d services, want only the public one", len(page.Group.Services))
	}

	// Renaming keeps the address the service page links to.
	newName := fmt.Sprintf("zz-renamed-%d", time.Now().UnixNano())
	rec = call(t, router, http.MethodPatch, "/api/v1/staff/groups/"+created.Slug,
		fmt.Sprintf(`{"name":%q}`, newName), adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("renaming a group = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Group struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"group"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated group: %v", err)
	}
	if updated.Group.Slug != created.Slug || updated.Group.Name != newName {
		t.Errorf("renamed group = %+v", updated.Group)
	}

	rec = call(t, router, http.MethodDelete, "/api/v1/staff/groups/"+created.Slug, "", adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("deleting a group = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/groups/"+created.Slug, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("a deleted group = %d, want 404", rec.Code)
	}

	// The service survives its group and is simply ungrouped.
	rec = call(t, router, http.MethodGet, "/api/v1/vendors/"+serviceSlug, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("the service after its group was deleted = %d, want 200", rec.Code)
	}
	vendor.Group = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &vendor); err != nil {
		t.Fatalf("decode vendor after delete: %v", err)
	}
	if vendor.Group != nil {
		t.Errorf("vendor group = %+v, want none", vendor.Group)
	}
}

// The picker is staff's, so a subscriber's body cannot move a row into a group
// or take it out, even on their own service.
func TestASubscriberCannotChangeTheGroup(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.Catalog = testHandlers().catalog
	})
	ctx := context.Background()

	subscriber := testUser(t, st, auth.RoleSubscriber)
	subCookie := sessionFor(t, st, subscriber)
	admin := testUser(t, st, auth.RoleAdmin)
	adminCookie := sessionFor(t, st, admin)

	serviceSlug, err := st.CreateService(ctx, store.NewService{
		Name:       fmt.Sprintf("zz-owned-%d", time.Now().UnixNano()),
		URL:        "https://status.example.com",
		Profile:    "statuspage-v2",
		Visibility: store.VisibilityPublic,
		OwnerID:    &subscriber.ID,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), serviceSlug) })

	name := fmt.Sprintf("zz-group-%d", time.Now().UnixNano())
	rec := call(t, router, http.MethodPost, "/api/v1/staff/groups",
		fmt.Sprintf(`{"name":%q}`, name), adminCookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("creating a group = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created group: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteGroup(context.Background(), created.Slug) })

	group, err := st.GetGroup(ctx, created.Slug)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}

	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+serviceSlug,
		fmt.Sprintf(`{"groupId":%d}`, group.ID), adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("staff assigning a group = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec = call(t, router, http.MethodPatch, "/api/v1/services/"+serviceSlug,
		`{"groupId":null,"name":"zz renamed by its owner"}`, subCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("the owner editing their service = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	row, err := st.AdminGetService(ctx, serviceSlug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if row.GroupID == nil || *row.GroupID != group.ID {
		t.Errorf("the subscriber moved the service out of its group: %v", row.GroupID)
	}
	if row.Name != "zz renamed by its owner" {
		t.Errorf("name = %q, want the field the subscriber may edit", row.Name)
	}
}
