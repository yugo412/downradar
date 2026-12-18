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

func TestAComponentPageIsForItsOwnerAndStaff(t *testing.T) {
	st, router := testRouter(t)
	ctx := context.Background()

	owner := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, owner)
	stranger := testUser(t, st, auth.RoleSubscriber)
	strangerCookie := sessionFor(t, st, stranger)
	moderator := testUser(t, st, auth.RoleModerator)
	moderatorCookie := sessionFor(t, st, moderator)

	slug, err := st.CreateMonitor(ctx, store.Viewer{UserID: owner.ID}, store.NewMonitor{
		Name: fmt.Sprintf("zz-component-%d", time.Now().UnixNano()),
		Components: []store.MonitorComponentInput{{
			Name:      "API",
			URL:       "https://api.example.com/health",
			Method:    "POST",
			Headers:   map[string]string{"X-Api-Key": "header-secret"},
			AuthType:  "bearer",
			AuthToken: "token-secret",
			Body:      `{"ping":true}`,
			BodyType:  "application/json",
		}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), slug) })

	rec := call(t, router, http.MethodGet, "/api/v1/monitors/"+slug+"/components/c1", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reading the component = %d: %s", rec.Code, rec.Body.String())
	}
	var answer struct {
		Component store.MonitorComponentDetail `json:"component"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode component: %v", err)
	}
	component := answer.Component
	if component.Name != "API" || component.Method != "POST" || component.AuthType != "bearer" {
		t.Errorf("component = %+v", component)
	}
	if !component.HasAuth || component.AuthUsername != "" || len(component.Headers) != 1 {
		t.Errorf("safe summary = %+v", component)
	}
	if !component.HasBody || component.Body != `{"ping":true}` {
		t.Errorf("body = %+v", component)
	}
	if component.Stats.Total != 0 || component.NextCheckAt == nil {
		t.Errorf("schedule = %+v", component)
	}
	if component.BodyType != "application/json" {
		t.Errorf("bodyType = %q", component.BodyType)
	}
	if component.MonitorPaused {
		t.Error("a fresh monitor is paused")
	}

	if rec := call(t, router, http.MethodGet, "/api/v1/monitors/"+slug+"/components/c1", "", strangerCookie); rec.Code != http.StatusNotFound {
		t.Errorf("a stranger reading the component = %d, want 404", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/monitors/"+slug+"/components/c1", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("a guest reading the component = %d, want 401", rec.Code)
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/monitors/"+slug+"/components/c1", "", moderatorCookie); rec.Code != http.StatusOK {
		t.Errorf("staff reading the component = %d, want 200", rec.Code)
	}

	rec = call(t, router, http.MethodGet, "/api/v1/monitors/"+slug+"/components/c1/runs", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reading the runs = %d: %s", rec.Code, rec.Body.String())
	}
	var runs struct {
		Runs []store.PollRunView `json:"runs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	if len(runs.Runs) != 0 {
		t.Errorf("runs = %d, want none before the first check", len(runs.Runs))
	}
	if rec := call(t, router, http.MethodGet, "/api/v1/monitors/"+slug+"/components/c1/runs", "", strangerCookie); rec.Code != http.StatusNotFound {
		t.Errorf("a stranger reading the runs = %d, want 404", rec.Code)
	}
}
