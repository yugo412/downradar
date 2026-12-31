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
	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/catalog"
	"downradar.info/backend/internal/store"
)

func alertVendorProfile(t *testing.T, st *store.Store, profile string) string {
	t.Helper()
	slug := fmt.Sprintf("zz-alert-profile-%d", time.Now().UnixNano())
	created, err := st.CreateService(context.Background(), store.NewService{
		Name:                  slug,
		URL:                   "https://status.example.com",
		Profile:               profile,
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	if created != slug {
		t.Fatalf("slug = %q, want %q", created, slug)
	}
	t.Cleanup(func() {
		if _, err := st.DeleteService(context.Background(), slug); err != nil {
			t.Errorf("DeleteService: %v", err)
		}
	})
	return slug
}

func alertEventsCatalog() catalog.Catalog {
	return catalog.Catalog{Profiles: catalog.Profiles{
		"statuspage-v2": {Kind: "statuspage"},
		"coros":         {Kind: "coros"},
	}}
}

type accountAlertState struct {
	Subscribed        bool     `json:"subscribed"`
	SupportsIncidents bool     `json:"supportsIncidents"`
	EventKinds        []string `json:"eventKinds"`
}

func readAlertEvents(t *testing.T, router http.Handler, slug, cookie string) accountAlertState {
	t.Helper()
	rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug+"/alerts", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("read alert = %d: %s", rec.Code, rec.Body.String())
	}
	var state accountAlertState
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode alert: %v", err)
	}
	return state
}

func TestAlertEventSelectionDefaultsPreserveAndValidate(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.Catalog = alertEventsCatalog()
	})
	supported := alertVendorProfile(t, st, "statuspage-v2")
	unsupported := alertVendorProfile(t, st, "coros")

	subscriber := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, subscriber)

	post := func(slug, body string) (int, string) {
		t.Helper()
		rec := call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts", body, cookie)
		return rec.Code, rec.Body.String()
	}

	// A new subscription with no event list gets the new default.
	if code, body := post(supported, `{"email":"events@example.com","wholeService":true}`); code != http.StatusCreated {
		t.Fatalf("new alert = %d: %s", code, body)
	}
	state := readAlertEvents(t, router, supported, cookie)
	if !state.SupportsIncidents {
		t.Error("supported source reports supportsIncidents false")
	}
	wantDefault := []string{store.EventStatus, store.EventIncidentOpened, store.EventIncidentResolved}
	if strings.Join(state.EventKinds, ",") != strings.Join(wantDefault, ",") {
		t.Errorf("new alert events = %v, want %v", state.EventKinds, wantDefault)
	}

	// An explicit selection replaces it, and a later save that omits the field
	// (an older client or the bell) keeps what was chosen.
	if code, body := post(supported, `{"email":"events@example.com","wholeService":true,"eventKinds":["status"]}`); code != http.StatusCreated {
		t.Fatalf("status-only save = %d: %s", code, body)
	}
	if state = readAlertEvents(t, router, supported, cookie); strings.Join(state.EventKinds, ",") != store.EventStatus {
		t.Errorf("status-only events = %v", state.EventKinds)
	}
	if code, body := post(supported, `{"email":"events@example.com","wholeService":true}`); code != http.StatusCreated {
		t.Fatalf("omitted preserve save = %d: %s", code, body)
	}
	if state = readAlertEvents(t, router, supported, cookie); strings.Join(state.EventKinds, ",") != store.EventStatus {
		t.Errorf("omitted save changed events to %v, want preserved status", state.EventKinds)
	}

	if code, body := post(supported, `{"email":"events@example.com","wholeService":true,"eventKinds":["incident_updated","incident_opened"]}`); code != http.StatusCreated {
		t.Fatalf("incident selection save = %d: %s", code, body)
	}
	state = readAlertEvents(t, router, supported, cookie)
	if strings.Join(state.EventKinds, ",") != "incident_opened,incident_updated" {
		t.Errorf("incident events = %v, want canonical order", state.EventKinds)
	}

	// Empty and unknown selections are refused with a lower-case message.
	if code, body := post(supported, `{"email":"events@example.com","wholeService":true,"eventKinds":[]}`); code != http.StatusBadRequest {
		t.Errorf("empty events = %d, want 400: %s", code, body)
	} else if !strings.Contains(body, "at least one event must be chosen") {
		t.Errorf("empty events body = %s", body)
	}
	if code, body := post(supported, `{"email":"events@example.com","wholeService":true,"eventKinds":["nope"]}`); code != http.StatusBadRequest {
		t.Errorf("unknown event = %d, want 400: %s", code, body)
	} else if !strings.Contains(body, "event kinds must be") {
		t.Errorf("unknown event body = %s", body)
	}

	// A 404-free capability question: public vendor detail says which sources
	// can emit incidents.
	for slug, want := range map[string]bool{supported: true, unsupported: false} {
		rec := call(t, router, http.MethodGet, "/api/v1/vendors/"+slug, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("vendor detail %s = %d: %s", slug, rec.Code, rec.Body.String())
		}
		var detail struct {
			SupportsIncidents bool `json:"supportsIncidents"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
			t.Fatalf("decode vendor detail: %v", err)
		}
		if detail.SupportsIncidents != want {
			t.Errorf("vendor %s supportsIncidents = %v, want %v", slug, detail.SupportsIncidents, want)
		}
	}

	// A source without incident history accepts the status-only default and
	// refuses incident events.
	if code, body := post(unsupported, `{"email":"without@example.com","wholeService":true}`); code != http.StatusCreated {
		t.Fatalf("unsupported default save = %d: %s", code, body)
	}
	if state = readAlertEvents(t, router, unsupported, cookie); state.SupportsIncidents || strings.Join(state.EventKinds, ",") != store.EventStatus {
		t.Errorf("unsupported alert = %+v, want status only and supportsIncidents false", state)
	}
	if code, body := post(unsupported, `{"email":"without@example.com","wholeService":true,"eventKinds":["incident_opened"]}`); code != http.StatusBadRequest {
		t.Errorf("unsupported incident save = %d, want 400: %s", code, body)
	} else if !strings.Contains(body, "does not publish incident history yet") {
		t.Errorf("unsupported incident body = %s", body)
	}
}

func TestGuestCanChooseIncidentEventsOnOneWholeVendorAlert(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.Catalog = alertEventsCatalog()
	})
	first := alertVendorProfile(t, st, "statuspage-v2")
	second := alertVendorProfile(t, st, "statuspage-v2")

	rec := call(t, router, http.MethodPost, "/api/v1/vendors/"+first+"/alerts",
		`{"email":"guest-incident@example.com","wholeService":true,"eventKinds":["incident_opened","incident_resolved"]}`, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("guest incident alert = %d: %s", rec.Code, rec.Body.String())
	}

	// Still one whole-vendor alert: a second vendor is refused, and components
	// remain for subscribers only even on an incident-only selection.
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+second+"/alerts",
		`{"email":"guest-incident@example.com","wholeService":true}`, "")
	if rec.Code != http.StatusConflict {
		t.Errorf("second guest vendor = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	secondID, _, err := st.PublicService(context.Background(), second)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	if _, err := st.ApplyReport(context.Background(), secondID, adapters.Report{
		Global:    adapters.HealthOK,
		FetchedAt: time.Now().UTC(),
		Components: []adapters.ComponentStatus{
			{SourceID: "c1", Name: "API", Position: 1, Status: adapters.HealthOK},
		},
	}); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+second+"/alerts",
		`{"email":"guest-incident@example.com","components":["c1"],"eventKinds":["incident_opened"]}`, "")
	if rec.Code != http.StatusConflict {
		t.Errorf("guest incident with component = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}
