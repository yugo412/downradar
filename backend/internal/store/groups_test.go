package store

import (
	"context"
	"errors"
	"testing"
)

func TestGroupsCollectServices(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	name := uniqueName("group")
	slug, err := st.CreateGroup(ctx, NewGroup{
		Name:    name,
		URL:     "https://www.atlassian.com",
		LogoURL: "https://www.atlassian.com/logo.svg",
	})
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteGroup(context.Background(), slug) })

	group, err := st.GetGroup(ctx, slug)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}
	if group.Name != name || group.URL != "https://www.atlassian.com" ||
		group.LogoURL != "https://www.atlassian.com/logo.svg" {
		t.Errorf("group = %+v", group)
	}
	if group.ServiceCount != 0 || len(group.Services) != 0 {
		t.Errorf("a new group should be empty, got %d services", len(group.Services))
	}

	serviceSlug, err := st.CreateService(ctx, NewService{
		Name:                  uniqueName("grouped"),
		URL:                   "https://status.example.com",
		Profile:               "statuspage-v2",
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { dropServices(context.Background(), st, serviceSlug) })

	if err := st.UpdateService(ctx, serviceSlug, ServicePatch{SetGroup: true, GroupID: &group.ID}); err != nil {
		t.Fatalf("UpdateService group: %v", err)
	}

	group, err = st.GetGroup(ctx, slug)
	if err != nil {
		t.Fatalf("GetGroup after assign: %v", err)
	}
	if group.ServiceCount != 1 || len(group.Services) != 1 || group.Services[0].Slug != serviceSlug {
		t.Errorf("group services = %+v, want %s", group.Services, serviceSlug)
	}

	row, err := st.AdminGetService(ctx, serviceSlug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if row.GroupID == nil || *row.GroupID != group.ID || row.GroupName != name || row.GroupSlug != slug {
		t.Errorf("admin row group = %v/%q/%q", row.GroupID, row.GroupName, row.GroupSlug)
	}

	detail, err := st.GetVendor(ctx, serviceSlug, Public())
	if err != nil {
		t.Fatalf("GetVendor: %v", err)
	}
	if detail.Group == nil || detail.Group.Slug != slug || detail.Group.Name != name {
		t.Errorf("vendor group = %+v", detail.Group)
	}

	// A rename keeps the address services link to.
	renamed := uniqueName("renamed")
	if err := st.UpdateGroup(ctx, slug, GroupPatch{Name: &renamed}); err != nil {
		t.Fatalf("UpdateGroup: %v", err)
	}
	group, err = st.GetGroup(ctx, slug)
	if err != nil {
		t.Fatalf("GetGroup after rename: %v", err)
	}
	if group.Name != renamed || group.Slug != slug {
		t.Errorf("renamed group = %q at %q, want %q at %q", group.Name, group.Slug, renamed, slug)
	}

	// The name is what the picker autocompletes on, so it stays unique.
	if _, err := st.CreateGroup(ctx, NewGroup{Name: renamed}); !errors.Is(err, ErrGroupNameTaken) {
		t.Errorf("duplicate name = %v, want ErrGroupNameTaken", err)
	}

	// Clearing the group leaves the service in place.
	if err := st.UpdateService(ctx, serviceSlug, ServicePatch{SetGroup: true}); err != nil {
		t.Fatalf("UpdateService clear: %v", err)
	}
	group, err = st.GetGroup(ctx, slug)
	if err != nil {
		t.Fatalf("GetGroup after clear: %v", err)
	}
	if group.ServiceCount != 0 || len(group.Services) != 0 {
		t.Errorf("cleared group still carries %d services", len(group.Services))
	}
	row, err = st.AdminGetService(ctx, serviceSlug)
	if err != nil {
		t.Fatalf("AdminGetService after clear: %v", err)
	}
	if row.GroupID != nil {
		t.Errorf("GroupID = %v, want none", *row.GroupID)
	}

	// Deleting the group keeps its services, ungrouped.
	if err := st.UpdateService(ctx, serviceSlug, ServicePatch{SetGroup: true, GroupID: &group.ID}); err != nil {
		t.Fatalf("UpdateService reassign: %v", err)
	}
	if err := st.DeleteGroup(ctx, slug); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	if _, err := st.GetGroup(ctx, slug); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetGroup after delete = %v, want ErrNotFound", err)
	}
	row, err = st.AdminGetService(ctx, serviceSlug)
	if err != nil {
		t.Fatalf("AdminGetService after delete: %v", err)
	}
	if row.GroupID != nil {
		t.Errorf("a deleted group left services pointing at %v", *row.GroupID)
	}
}

func TestGroupDetailKeepsPrivateAndRemovedServicesOut(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug, err := st.CreateGroup(ctx, NewGroup{Name: uniqueName("hidden group")})
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteGroup(context.Background(), slug) })
	group, err := st.GetGroup(ctx, slug)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}

	owner := newTestUser(t, st, "subscriber")
	visibleSlug, err := st.CreateService(ctx, NewService{
		Name: uniqueName("visible"), URL: "https://status.example.com", Profile: "statuspage-v2",
		Visibility: VisibilityPublic,
	})
	if err != nil {
		t.Fatalf("CreateService visible: %v", err)
	}
	privateSlug, err := st.CreateService(ctx, NewService{
		Name: uniqueName("private"), URL: "https://status.example.com", Profile: "statuspage-v2",
		Visibility: VisibilityPrivate, OwnerID: &owner.ID,
	})
	if err != nil {
		t.Fatalf("CreateService private: %v", err)
	}
	t.Cleanup(func() { dropServices(context.Background(), st, visibleSlug, privateSlug) })

	for _, service := range []string{visibleSlug, privateSlug} {
		if err := st.UpdateService(ctx, service, ServicePatch{SetGroup: true, GroupID: &group.ID}); err != nil {
			t.Fatalf("UpdateService %s: %v", service, err)
		}
	}

	detail, err := st.GetGroup(ctx, slug)
	if err != nil {
		t.Fatalf("GetGroup: %v", err)
	}
	if len(detail.Services) != 1 || detail.Services[0].Slug != visibleSlug {
		t.Errorf("group lists %+v, want only %s", detail.Services, visibleSlug)
	}

	if _, err := st.DeleteService(ctx, visibleSlug); err != nil {
		t.Fatalf("DeleteService: %v", err)
	}
	detail, err = st.GetGroup(ctx, slug)
	if err != nil {
		t.Fatalf("GetGroup after removal: %v", err)
	}
	if len(detail.Services) != 0 || detail.ServiceCount != 0 {
		t.Errorf("a removed service is still listed: %+v", detail.Services)
	}
}
