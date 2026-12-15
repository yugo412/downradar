package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/auth"
)

// An admin can pin a service that is drawing attention, and the public list
// carries the pin so the board can put it first.
func TestAnAdminPinsAService(t *testing.T) {
	st, router := testRouter(t)
	slug := alertVendor(t, st)

	admin := testUser(t, st, auth.RoleAdmin)
	adminCookie := sessionFor(t, st, admin)
	subscriber := testUser(t, st, auth.RoleSubscriber)
	subscriberCookie := sessionFor(t, st, subscriber)

	if rec := call(t, router, http.MethodPost, "/api/v1/services/"+slug+"/pin",
		`{"pinned":true}`, subscriberCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("a subscriber pinned a service = %d, want 403", rec.Code)
	}

	if rec := call(t, router, http.MethodPost, "/api/v1/services/"+slug+"/pin",
		`{"pinned":true}`, adminCookie); rec.Code != http.StatusOK {
		t.Fatalf("pin = %d: %s", rec.Code, rec.Body.String())
	}

	rec := call(t, router, http.MethodGet, "/api/v1/vendors", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("vendors = %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Vendors []struct {
			Slug   string `json:"slug"`
			Pinned bool   `json:"pinned"`
		} `json:"vendors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode vendors: %v", err)
	}
	found := false
	for _, v := range list.Vendors {
		if v.Slug == slug {
			found = v.Pinned
		}
	}
	if !found {
		t.Errorf("the public list does not show %s as pinned", slug)
	}

	if rec := call(t, router, http.MethodPost, "/api/v1/services/"+slug+"/pin",
		`{"pinned":false}`, adminCookie); rec.Code != http.StatusOK {
		t.Fatalf("unpin = %d: %s", rec.Code, rec.Body.String())
	}
}

// Any live service can be pinned, whether or not it is currently in trouble. A
// pin taken out on a healthy row is cleared by hand, not by the next poll.
func TestAnOperationalServiceCanBePinned(t *testing.T) {
	st, router := testRouter(t)
	slug := alertVendor(t, st)

	id, _, err := st.PublicService(context.Background(), slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	if _, err := st.ApplyReport(context.Background(), id, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: time.Now().UTC().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	admin := testUser(t, st, auth.RoleAdmin)
	adminCookie := sessionFor(t, st, admin)
	if rec := call(t, router, http.MethodPost, "/api/v1/services/"+slug+"/pin",
		`{"pinned":true}`, adminCookie); rec.Code != http.StatusOK {
		t.Errorf("pinning an operational service = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
