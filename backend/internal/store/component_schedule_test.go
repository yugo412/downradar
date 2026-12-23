package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func TestComponentsKeepTheirOwnSchedule(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}
	interval := 60

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:                uniqueName("schedule monitor"),
		PollIntervalSeconds: 300,
		Components: []MonitorComponentInput{
			{Name: "Fast", URL: "https://fast.example.com/", IntervalSeconds: &interval},
			{Name: "Slow", URL: "https://slow.example.com/"},
		},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)
	serviceID := monitorServiceID(t, st, slug)
	ids := monitorComponentIDs(t, st, slug)

	t0 := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	claimed, err := st.ClaimDueMonitors(ctx, t0)
	if err != nil {
		t.Fatalf("ClaimDueMonitors: %v", err)
	}
	monitor := monitorInDue(claimed, slug)
	if monitor == nil || len(monitor.Components) != 2 {
		t.Fatalf("first claim = %+v, want both components", monitor)
	}
	if _, err := st.ApplyMonitorResults(ctx, serviceID, t0, []MonitorCheckResult{
		{ComponentID: ids["c1"], Status: adapters.HealthOK, OK: true, HTTPStatus: 200, DurationMS: 12},
		{ComponentID: ids["c2"], Status: adapters.HealthOK, OK: true, HTTPStatus: 200, DurationMS: 20},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults: %v", err)
	}

	due, err := st.DueMonitors(ctx, t0.Add(61*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors at 61s: %v", err)
	}
	monitor = monitorInDue(due, slug)
	if monitor == nil || len(monitor.Components) != 1 || monitor.Components[0].SourceID != "c1" {
		t.Errorf("due at 61s = %+v, want only the fast component", monitor)
	}

	due, err = st.DueMonitors(ctx, t0.Add(301*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors at 301s: %v", err)
	}
	monitor = monitorInDue(due, slug)
	if monitor == nil || len(monitor.Components) != 2 {
		t.Errorf("due at 301s = %+v, want both components", monitor)
	}

	var nextPoll *time.Time
	if err := st.pool.QueryRow(ctx, `select next_poll_at from services where id = $1`, serviceID).Scan(&nextPoll); err != nil {
		t.Fatalf("read next_poll_at: %v", err)
	}
	if nextPoll == nil || !nextPoll.Equal(t0.Add(60*time.Second)) {
		t.Errorf("next_poll_at = %v, want the earliest component", nextPoll)
	}

	// The fast component runs again while the slow one is still waiting.
	claimed, err = st.ClaimDueMonitors(ctx, t0.Add(61*time.Second))
	if err != nil {
		t.Fatalf("second ClaimDueMonitors: %v", err)
	}
	monitor = monitorInDue(claimed, slug)
	if monitor == nil || len(monitor.Components) != 1 || monitor.Components[0].SourceID != "c1" {
		t.Fatalf("second claim = %+v, want only the fast component", monitor)
	}
	if _, err := st.ApplyMonitorResults(ctx, serviceID, t0.Add(61*time.Second), []MonitorCheckResult{
		{ComponentID: ids["c1"], Status: adapters.HealthMajor, OK: false, Error: "request timed out"},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults second: %v", err)
	}

	detail, err := st.MonitorComponent(ctx, viewer, slug, "c1")
	if err != nil {
		t.Fatalf("MonitorComponent: %v", err)
	}
	if detail.MonitorSlug != slug || detail.MonitorName == "" || detail.Name != "Fast" {
		t.Errorf("detail = %+v", detail)
	}
	if detail.IntervalSeconds == nil || *detail.IntervalSeconds != 60 {
		t.Errorf("interval = %v, want 60", detail.IntervalSeconds)
	}
	if detail.Stats.Total != 2 || detail.Stats.Succeeded != 1 || detail.Stats.Failed != 1 {
		t.Errorf("stats = %+v, want 2/1/1", detail.Stats)
	}
	if detail.Stats.LastCheckedAt == nil || detail.NextCheckAt == nil {
		t.Errorf("schedule = %+v", detail)
	}

	runs, err := st.ComponentPollRuns(ctx, viewer, slug, "c1", 10)
	if err != nil {
		t.Fatalf("ComponentPollRuns: %v", err)
	}
	if len(runs) != 2 {
		t.Errorf("runs = %d, want 2", len(runs))
	}

	other := monitorTestUser(t, st, "subscriber")
	if _, err := st.MonitorComponent(ctx, Viewer{UserID: other.ID}, slug, "c1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a stranger reading the component = %v, want ErrNotFound", err)
	}
	if _, err := st.MonitorComponent(ctx, Viewer{UserID: other.ID, IsStaff: true}, slug, "c1"); err != nil {
		t.Errorf("staff reading the component = %v, want access", err)
	}
	if _, err := st.ComponentPollRuns(ctx, Viewer{UserID: other.ID}, slug, "c1", 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("a stranger reading the runs = %v, want ErrNotFound", err)
	}
}

func TestComponentChangesKeepMonitorIntervalAtTheShortest(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}
	slow, fast, medium := 900, 60, 600

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:                uniqueName("interval monitor"),
		PollIntervalSeconds: 300,
		Components: []MonitorComponentInput{
			{Name: "One", URL: "https://one.example.com/", IntervalSeconds: &slow},
			{Name: "Two", URL: "https://two.example.com/", IntervalSeconds: &slow},
		},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)
	serviceID := monitorServiceID(t, st, slug)

	readInterval := func() int {
		t.Helper()
		var seconds int
		if err := st.pool.QueryRow(ctx,
			`select poll_interval_seconds from services where id = $1`, serviceID).Scan(&seconds); err != nil {
			t.Fatalf("read monitor interval: %v", err)
		}
		return seconds
	}

	if _, err := st.AddMonitorComponent(ctx, viewer, slug, MonitorComponentInput{
		Name: "Fast", URL: "https://fast.example.com/", IntervalSeconds: &fast,
	}); err != nil {
		t.Fatalf("AddMonitorComponent: %v", err)
	}
	if got := readInterval(); got != fast {
		t.Errorf("interval after adding a fast component = %d, want %d", got, fast)
	}

	if err := st.UpdateMonitorComponent(ctx, viewer, slug, "c3", MonitorComponentInput{
		Name: "Fast", URL: "https://fast.example.com/", IntervalSeconds: &medium,
	}); err != nil {
		t.Fatalf("UpdateMonitorComponent: %v", err)
	}
	if got := readInterval(); got != medium {
		t.Errorf("interval after slowing a component = %d, want %d", got, medium)
	}

	if err := st.RemoveMonitorComponent(ctx, viewer, slug, "c3"); err != nil {
		t.Fatalf("RemoveMonitorComponent: %v", err)
	}
	if got := readInterval(); got != slow {
		t.Errorf("interval after removing the fastest component = %d, want %d", got, slow)
	}
}
