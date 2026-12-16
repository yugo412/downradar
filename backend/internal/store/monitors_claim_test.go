package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func monitorInDue(list []DueMonitor, slug string) *DueMonitor {
	for i := range list {
		if list[i].Slug == slug {
			return &list[i]
		}
	}
	return nil
}

// A claim takes the monitor out of the due set for the next runner, and the
// claim expires on its own after the interval if that runner never applies.
func TestClaimDueMonitorsClaimsOncePerInterval(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:                uniqueName("claim monitor"),
		PollIntervalSeconds: 300,
		Components:          []MonitorComponentInput{{Name: "Home", URL: "https://claim.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	claimAt := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	claimed, err := st.ClaimDueMonitors(ctx, claimAt)
	if err != nil {
		t.Fatalf("ClaimDueMonitors: %v", err)
	}
	monitor := monitorInDue(claimed, slug)
	if monitor == nil {
		t.Fatalf("first claim did not include %s", slug)
	}
	if len(monitor.Components) != 1 || monitor.Components[0].URL != "https://claim.example.com/" {
		t.Errorf("claimed components = %+v", monitor.Components)
	}
	if monitor.NextPollAt == nil {
		t.Fatal("claimed monitor has no next_poll_at")
	}
	if diff := monitor.NextPollAt.Sub(claimAt.Add(300 * time.Second)); diff < -time.Second || diff > time.Second {
		t.Errorf("next_poll_at = %s, want about %s", monitor.NextPollAt, claimAt.Add(300*time.Second))
	}

	again, err := st.ClaimDueMonitors(ctx, claimAt)
	if err != nil {
		t.Fatalf("second ClaimDueMonitors: %v", err)
	}
	if monitorInDue(again, slug) != nil {
		t.Error("a second claim at the same moment took the already claimed monitor")
	}
	due, err := st.DueMonitors(ctx, claimAt)
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	if monitorInDue(due, slug) != nil {
		t.Error("DueMonitors still lists a claimed monitor")
	}

	// The claim expires after one interval when results were never written.
	afterInterval, err := st.ClaimDueMonitors(ctx, claimAt.Add(301*time.Second))
	if err != nil {
		t.Fatalf("ClaimDueMonitors after interval: %v", err)
	}
	if monitorInDue(afterInterval, slug) == nil {
		t.Error("monitor was not due again after its claimed interval passed")
	}
}

// A paused monitor is never claimed. Resuming sets next_poll_at so the next
// cycle picks it up at once, even inside the interval since its last check.
func TestPausedMonitorIsNotClaimedAndResumeIsDueNow(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:                uniqueName("pause monitor"),
		PollIntervalSeconds: 300,
		Components:          []MonitorComponentInput{{Name: "Home", URL: "https://pause.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)
	serviceID := monitorServiceID(t, st, slug)
	componentID := monitorComponentIDs(t, st, slug)["c1"]

	firstClaim := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	claimed, err := st.ClaimDueMonitors(ctx, firstClaim)
	if err != nil {
		t.Fatalf("ClaimDueMonitors: %v", err)
	}
	if monitorInDue(claimed, slug) == nil {
		t.Fatalf("first claim did not include %s", slug)
	}
	if _, err := st.ApplyMonitorResults(ctx, serviceID, firstClaim, []MonitorCheckResult{{
		ComponentID: componentID, Status: adapters.HealthOK, OK: true, HTTPStatus: 200,
	}}); err != nil {
		t.Fatalf("ApplyMonitorResults: %v", err)
	}

	paused := true
	if err := st.UpdateMonitor(ctx, viewer, slug, MonitorPatch{Paused: &paused}); err != nil {
		t.Fatalf("pause: %v", err)
	}
	dueWhilePaused, err := st.ClaimDueMonitors(ctx, firstClaim.Add(301*time.Second))
	if err != nil {
		t.Fatalf("ClaimDueMonitors while paused: %v", err)
	}
	if monitorInDue(dueWhilePaused, slug) != nil {
		t.Error("a paused monitor was claimed")
	}

	running := false
	if err := st.UpdateMonitor(ctx, viewer, slug, MonitorPatch{Paused: &running}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	// This is still inside the 300s interval after firstClaim, so only the
	// resume's immediate next_poll_at can make it due.
	resumedAt := firstClaim.Add(120 * time.Second)
	resumed, err := st.ClaimDueMonitors(ctx, resumedAt)
	if err != nil {
		t.Fatalf("ClaimDueMonitors after resume: %v", err)
	}
	if monitorInDue(resumed, slug) == nil {
		t.Error("resuming did not make the monitor due immediately")
	}
}

// Two runners asking at the same moment split the due monitors: only one
// transaction can claim each row.
func TestClaimDueMonitorsIsAtomicAcrossRunners(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	slug, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:                uniqueName("atomic claim"),
		PollIntervalSeconds: 300,
		Components:          []MonitorComponentInput{{Name: "Home", URL: "https://atomic.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	at := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	const runners = 5
	var wg sync.WaitGroup
	results := make(chan []DueMonitor, runners)
	errs := make(chan error, runners)
	for i := 0; i < runners; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			due, err := st.ClaimDueMonitors(ctx, at)
			if err != nil {
				errs <- err
				return
			}
			results <- due
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatalf("ClaimDueMonitors: %v", err)
	}

	claims := 0
	for due := range results {
		if monitorInDue(due, slug) != nil {
			claims++
		}
	}
	if claims != 1 {
		t.Errorf("claims = %d, want exactly one runner to get the monitor", claims)
	}
}
