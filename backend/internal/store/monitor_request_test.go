package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMonitorComponentRequestIsStoredAndSummarised(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	interval := 60

	slug, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name: uniqueName("request monitor"),
		Components: []MonitorComponentInput{{
			Name:            "API",
			URL:             "https://api.example.com/health",
			Method:          "POST",
			Headers:         map[string]string{"Accept": "application/json", "X-Api-Key": "super-secret"},
			AuthType:        "bearer",
			AuthToken:       "token-secret",
			Body:            `{"ping":true}`,
			BodyType:        "application/json",
			IntervalSeconds: &interval,
		}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	service, err := st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if len(service.MonitorComponents) != 1 {
		t.Fatalf("monitor components = %d, want 1", len(service.MonitorComponents))
	}
	view := service.MonitorComponents[0]
	if view.Method != "POST" || view.AuthType != "bearer" || !view.HasAuth {
		t.Errorf("summary = %+v", view)
	}
	if !view.HasBody || view.BodyType != "application/json" {
		t.Errorf("body summary = %+v", view)
	}
	if view.IntervalSeconds == nil || *view.IntervalSeconds != 60 {
		t.Errorf("interval = %v, want 60", view.IntervalSeconds)
	}
	if len(view.Headers) != 2 || view.Headers[0] != "Accept" || view.Headers[1] != "X-Api-Key" {
		t.Errorf("header names = %v, want the two sorted names", view.Headers)
	}

	var headersRaw, authRaw string
	if err := st.pool.QueryRow(ctx, `
		select request_headers, auth_config from component_checks
		where component_id = (select id from components where source_id = 'c1' and service_id = $1)`,
		service.ID).Scan(&headersRaw, &authRaw); err != nil {
		t.Fatalf("read sealed columns: %v", err)
	}
	if headersRaw == "" || strings.Contains(headersRaw, "super-secret") {
		t.Errorf("request_headers is not sealed: %q", headersRaw)
	}
	if authRaw == "" || strings.Contains(authRaw, "token-secret") {
		t.Errorf("auth_config is not sealed: %q", authRaw)
	}

	due, err := st.DueMonitors(ctx, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	var check *MonitorCheck
	for i := range due {
		if due[i].Slug == slug && len(due[i].Components) == 1 {
			check = &due[i].Components[0]
		}
	}
	if check == nil {
		t.Fatal("the monitor was not due")
	}
	if check.Method != "POST" || check.Headers["X-Api-Key"] != "super-secret" ||
		check.Auth.Token != "token-secret" || check.Body != `{"ping":true}` ||
		check.BodyType != "application/json" || check.IntervalSeconds != 60 {
		t.Errorf("runner check = %+v", check)
	}
}

func TestMonitorComponentRequestUpdateKeepsSecrets(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name: uniqueName("request update"),
		Components: []MonitorComponentInput{{
			Name:         "API",
			URL:          "https://api.example.com/health",
			Method:       "GET",
			Headers:      map[string]string{"X-Api-Key": "secret"},
			AuthType:     "basic",
			AuthUsername: "robot",
			AuthPassword: "password",
		}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	// Editing the name and address only leaves the secrets alone.
	if err := st.UpdateMonitorComponent(ctx, viewer, slug, "c1", MonitorComponentInput{
		Name: "API v2", URL: "https://api.example.com/v2",
	}); err != nil {
		t.Fatalf("UpdateMonitorComponent: %v", err)
	}
	service, err := st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	view := service.MonitorComponents[0]
	if view.Name != "API v2" || view.AuthType != "basic" || !view.HasAuth || len(view.Headers) != 1 {
		t.Errorf("kept summary = %+v", view)
	}

	// The runner still sees the old credential and header.
	due, err := st.DueMonitors(ctx, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	var check *MonitorCheck
	for i := range due {
		if due[i].Slug == slug {
			check = &due[i].Components[0]
		}
	}
	if check == nil || check.Auth.Password != "password" || check.Headers["X-Api-Key"] != "secret" {
		t.Errorf("check after edit = %+v", check)
	}

	// Selecting none clears the credential; an empty header map clears the
	// headers.
	if err := st.UpdateMonitorComponent(ctx, viewer, slug, "c1", MonitorComponentInput{
		Name: "API v2", URL: "https://api.example.com/v2",
		Headers: map[string]string{}, AuthType: "none",
	}); err != nil {
		t.Fatalf("clear request: %v", err)
	}
	service, err = st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService after clear: %v", err)
	}
	view = service.MonitorComponents[0]
	if view.HasAuth || len(view.Headers) != 0 {
		t.Errorf("cleared summary = %+v", view)
	}
}

func TestMonitorComponentRequestValidation(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	cases := []struct {
		label   string
		input   MonitorComponentInput
		wantErr error
	}{
		{"unknown method", MonitorComponentInput{Name: "A", URL: "https://a.example.com", Method: "PUT"}, ErrMonitorMethod},
		{"hop-by-hop header", MonitorComponentInput{Name: "A", URL: "https://a.example.com", Headers: map[string]string{"Host": "evil"}}, ErrMonitorHeader},
		{"authorization header", MonitorComponentInput{Name: "A", URL: "https://a.example.com", Headers: map[string]string{"Authorization": "Bearer x"}}, ErrMonitorHeader},
		{"invalid header name", MonitorComponentInput{Name: "A", URL: "https://a.example.com", Headers: map[string]string{"bad header": "x"}}, ErrMonitorHeader},
		{"newline in header", MonitorComponentInput{Name: "A", URL: "https://a.example.com", Headers: map[string]string{"X-Test": "a\nb"}}, ErrMonitorHeader},
		{"basic without password", MonitorComponentInput{Name: "A", URL: "https://a.example.com", AuthType: "basic", AuthUsername: "robot"}, ErrMonitorAuth},
		{"bearer without token", MonitorComponentInput{Name: "A", URL: "https://a.example.com", AuthType: "bearer"}, ErrMonitorAuth},
		{"body on GET", MonitorComponentInput{Name: "A", URL: "https://a.example.com", Method: "GET", Body: "x"}, nil},
		{"bad body type", MonitorComponentInput{Name: "A", URL: "https://a.example.com", Method: "POST", Body: "x", BodyType: "text/html"}, ErrMonitorBody},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			slug, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
				Name:       uniqueName("validate"),
				Components: []MonitorComponentInput{tc.input},
			})
			if err == nil {
				cleanupMonitorSlug(t, st, slug)
			}
			if tc.wantErr == nil {
				if err != nil {
					t.Errorf("CreateMonitor = %v, want it accepted", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr.Error()) {
				t.Errorf("CreateMonitor = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
