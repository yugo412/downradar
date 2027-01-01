package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func atUTC(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
}

// A day is split into proportional status segments from the state inherited
// across the boundary and the changes recorded inside it.
func TestComputeRollupDaySegmentsAndBoundary(t *testing.T) {
	day := atUTC(2026, 12, 29, 0, 0)
	now := atUTC(2026, 12, 31, 12, 0)

	// Inherited ok, degraded at 10:00, back to ok at 11:30.
	totals := computeRollupDay(day, now, "ok", []rollupEvent{
		{status: "degraded", at: day.Add(10 * time.Hour)},
		{status: "ok", at: day.Add(11*time.Hour + 30*time.Minute)},
	}, nil, false, 30*time.Minute)
	if totals.tracked != 86400 || totals.ok != 81000 || totals.degraded != 5400 || totals.partial != 0 {
		t.Fatalf("totals = %+v, want ok 81000 degraded 5400 tracked 86400", totals)
	}

	// A change exactly at midnight belongs to this day and replaces the
	// inherited state from the first second.
	midnight := computeRollupDay(day, now, "ok", []rollupEvent{
		{status: "degraded", at: day},
	}, nil, false, 30*time.Minute)
	if midnight.degraded != 86400 || midnight.ok != 0 || midnight.tracked != 86400 {
		t.Errorf("midnight change = %+v, want full degraded day", midnight)
	}

	// A change at the next midnight belongs to the next day.
	boundary := computeRollupDay(day, now, "ok", []rollupEvent{
		{status: "major", at: day.Add(24 * time.Hour)},
	}, nil, false, 30*time.Minute)
	if boundary.ok != 86400 || boundary.major != 0 {
		t.Errorf("next-midnight change = %+v, want full ok day", boundary)
	}
}

// Before the first observation the time is untracked rather than unknown, and
// a vendor-reported unknown is tracked in the unknown bucket.
func TestComputeRollupDayUnknownVsUntracked(t *testing.T) {
	day := atUTC(2026, 12, 29, 0, 0)
	now := atUTC(2026, 12, 31, 12, 0)

	first := computeRollupDay(day, now, "", []rollupEvent{
		{status: "unknown", at: day.Add(6 * time.Hour)},
	}, nil, false, 30*time.Minute)
	if first.unknown != 18*3600 || first.tracked != 18*3600 {
		t.Errorf("unknown after first observation = %+v, want 18h unknown tracked", first)
	}
	if first.tracked >= 86400 {
		t.Errorf("time before first observation was tracked: %+v", first)
	}

	empty := computeRollupDay(day, now, "", nil, nil, false, 30*time.Minute)
	if empty.tracked != 0 || empty.unknown != 0 {
		t.Errorf("no observations = %+v, want zero tracked", empty)
	}
}

// Today's bar stops at now and never credits future hours; a pending event in
// the future is ignored.
func TestComputeRollupDayCapsTodayAtNow(t *testing.T) {
	day := atUTC(2026, 12, 31, 0, 0)
	now := atUTC(2026, 12, 31, 14, 20)
	totals := computeRollupDay(day, now, "ok", []rollupEvent{
		{status: "degraded", at: atUTC(2026, 12, 31, 13, 0)},
		{status: "major", at: atUTC(2026, 12, 31, 15, 0)},
	}, nil, false, 30*time.Minute)
	if totals.tracked != 14*3600+20*60 {
		t.Errorf("tracked = %d, want 14h20m", totals.tracked)
	}
	if totals.ok != 13*3600 || totals.degraded != 3600+20*60 || totals.major != 0 {
		t.Errorf("today totals = %+v, want ok 13h degraded 1h20m", totals)
	}
}

// Ordinary gaps between successful polls are held forward, but a gap longer
// than the tolerance and time after the last successful poll are untracked.
func TestComputeRollupDayPollCoverageAndGaps(t *testing.T) {
	day := atUTC(2026, 12, 29, 0, 0)
	now := atUTC(2026, 12, 31, 12, 0)
	tolerance := 30 * time.Minute
	polls := []time.Time{
		day.Add(15 * time.Minute), // below tolerance before start
		day.Add(30 * time.Minute),
		day.Add(2 * time.Hour),
		day.Add(2*time.Hour + 15*time.Minute),
		day.Add(4 * time.Hour),
	}
	// Poll at 00:15 covers to 00:30 (next poll), 00:30 covers to 01:00 (tol),
	// 02:00->02:15, 02:15->02:45 (tol), 04:00->04:30 (last poll + tol).
	totals := computeRollupDay(day, now, "ok", nil, polls, true, tolerance)
	want := (15 + 30 + 15 + 30 + 30) * 60
	if totals.tracked != want {
		t.Errorf("tracked = %d, want %d", totals.tracked, want)
	}
	if totals.ok != want || totals.unknown != 0 {
		t.Errorf("totals = %+v, want all ok and no unknown", totals)
	}
}

// The backfill approximation holds the recorded state forward across old days
// that have no poll_runs left, and leaves days before first observation empty.
func TestRollupBackfillHoldForwardAndFirstObservation(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("rollup-backfill")
	serviceID := alertService(t, st, slug)
	if _, err := st.pool.Exec(ctx, `
		update services set poll_interval_seconds = 900, active_interval_seconds = 300 where id = $1`, serviceID); err != nil {
		t.Fatalf("set interval: %v", err)
	}

	now := time.Now().UTC()
	today := rollupDayStart(now)
	first := today.AddDate(0, 0, -45)
	day := today.AddDate(0, 0, -40)
	event := func(at time.Time, status string) {
		t.Helper()
		if _, err := st.pool.Exec(ctx, `
			insert into status_events (service_id, status, changed_at)
			values ($1, $2, $3)`, serviceID, status, at); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}
	event(first.Add(12*time.Hour), "ok")
	event(day.Add(12*time.Hour), "degraded")

	if err := st.BackfillStatusRollups(ctx, 60, now); err != nil {
		t.Fatalf("BackfillStatusRollups: %v", err)
	}

	read := func(target time.Time) rollupTotals {
		t.Helper()
		var sec StatusSeconds
		var tracked int
		if err := st.pool.QueryRow(ctx, `
			select ok_seconds, degraded_seconds, partial_seconds, major_seconds,
			       maintenance_seconds, unknown_seconds, tracked_seconds
			from daily_rollups
			where service_id = $1 and component_id is null and day = $2::date`,
			serviceID, rollupDate(target)).Scan(&sec.OK, &sec.Degraded, &sec.Partial,
			&sec.Major, &sec.Maintenance, &sec.Unknown, &tracked); err != nil {
			t.Fatalf("read rollup %s: %v", rollupDate(target), err)
		}
		return rollupTotals{
			ok: sec.OK, degraded: sec.Degraded, partial: sec.Partial, major: sec.Major,
			maintenance: sec.Maintenance, unknown: sec.Unknown, tracked: tracked,
		}
	}

	before := read(today.AddDate(0, 0, -50))
	if before.tracked != 0 || before.ok != 0 || before.degraded != 0 {
		t.Errorf("day before first observation = %+v, want zero tracked", before)
	}
	oldDay := read(day)
	if oldDay.tracked != 86400 || oldDay.ok != 12*3600 || oldDay.degraded != 12*3600 {
		t.Errorf("hold-forward day = %+v, want ok 12h and degraded 12h", oldDay)
	}
	inherited := read(today.AddDate(0, 0, -44))
	if inherited.tracked != 86400 || inherited.ok != 86400 {
		t.Errorf("inherited ok day = %+v, want full ok", inherited)
	}
}

// Writing the rollup is an idempotent upsert, and a service's own overall row
// is independent of its components' worst state.
func TestRollupsUpsertIdempotentlyAndKeepServiceAndComponentsApart(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("rollup-writer")
	serviceID := alertService(t, st, slug)
	if _, err := st.pool.Exec(ctx, `
		update services set poll_interval_seconds = 900, active_interval_seconds = 300 where id = $1`, serviceID); err != nil {
		t.Fatalf("set interval: %v", err)
	}
	now := time.Now().UTC()
	today := rollupDayStart(now)
	day := today.AddDate(0, 0, -5)
	dayStart := day

	var componentID int64
	if err := st.pool.QueryRow(ctx, `
		insert into components (service_id, source_id, name, position, active)
		values ($1, 'web', 'Web', 1, true) returning id`, serviceID).Scan(&componentID); err != nil {
		t.Fatalf("create component: %v", err)
	}

	if _, err := st.pool.Exec(ctx, `
		insert into status_events (service_id, component_id, status, changed_at)
		values ($1, null, 'ok', $2), ($3, $4, 'ok', $2)`,
		serviceID, dayStart.Add(-12*time.Hour), serviceID, componentID); err != nil {
		t.Fatalf("insert prior events: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		insert into status_events (service_id, component_id, status, changed_at)
		values ($1, null, 'degraded', $2),
		       ($3, null, 'partial', $4),
		       ($5, null, 'ok', $6),
		       ($7, null, 'unknown', $8),
		       ($9, null, 'maintenance', $10),
		       ($11, null, 'ok', $12),
		       ($13, $14, 'major', $15),
		       ($16, $17, 'ok', $18)`,
		serviceID, dayStart.Add(10*time.Hour),
		serviceID, dayStart.Add(11*time.Hour),
		serviceID, dayStart.Add(12*time.Hour),
		serviceID, dayStart.Add(20*time.Hour),
		serviceID, dayStart.Add(21*time.Hour),
		serviceID, dayStart.Add(22*time.Hour),
		serviceID, componentID, dayStart.Add(5*time.Hour),
		serviceID, componentID, dayStart.Add(6*time.Hour)); err != nil {
		t.Fatalf("insert day events: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		insert into poll_runs (service_id, ok, created_at)
		select $1, true, $2::date + (n * interval '15 minutes')
		from generate_series(0, 95) as n`, serviceID, rollupDate(dayStart)); err != nil {
		t.Fatalf("insert poll runs: %v", err)
	}

	if err := st.BackfillStatusRollups(ctx, 60, now); err != nil {
		t.Fatalf("BackfillStatusRollups: %v", err)
	}
	before := countRows(t, st, `select count(*) from daily_rollups where service_id = $1`, serviceID)
	if before != 120 {
		t.Fatalf("rollup rows = %d, want 60 days x 2 targets", before)
	}

	// Recomputing the same days changes nothing and creates no duplicate rows.
	for i := 0; i < 2; i++ {
		tx, err := st.pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if _, err := st.computeAndStoreRollups(ctx, tx, serviceID, dayStart, dayStart.AddDate(0, 0, 1), now, false); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("recompute: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}
	if after := countRows(t, st, `select count(*) from daily_rollups where service_id = $1`, serviceID); after != before {
		t.Errorf("rows after recompute = %d, want %d", after, before)
	}

	readRow := func(component *int64) rollupTotals {
		t.Helper()
		var sec StatusSeconds
		var tracked int
		if err := st.pool.QueryRow(ctx, `
			select ok_seconds, degraded_seconds, partial_seconds, major_seconds,
			       maintenance_seconds, unknown_seconds, tracked_seconds
			from daily_rollups
			where service_id = $1 and component_id is not distinct from $2 and day = $3::date`,
			serviceID, component, rollupDate(day)).Scan(&sec.OK, &sec.Degraded, &sec.Partial,
			&sec.Major, &sec.Maintenance, &sec.Unknown, &tracked); err != nil {
			t.Fatalf("read rollup: %v", err)
		}
		return rollupTotals{ok: sec.OK, degraded: sec.Degraded, partial: sec.Partial, major: sec.Major,
			maintenance: sec.Maintenance, unknown: sec.Unknown, tracked: tracked}
	}

	service := readRow(nil)
	if service.tracked != 86400 || service.ok != 72000 || service.degraded != 3600 ||
		service.partial != 3600 || service.unknown != 3600 || service.maintenance != 3600 || service.major != 0 {
		t.Errorf("service rollup = %+v", service)
	}
	component := readRow(&componentID)
	if component.tracked != 86400 || component.ok != 23*3600 || component.major != 3600 || component.degraded != 0 {
		t.Errorf("component rollup = %+v", component)
	}
	if got := rollupWorst(service.seconds()); got != "partial" {
		t.Errorf("service worst = %q, want partial", got)
	}
	if got := rollupWorst(component.seconds()); got != "major" {
		t.Errorf("component worst = %q, want major", got)
	}
}

// A gap in successful polling is untracked rather than held forward, and
// untracked time is not put into unknown_seconds.
func TestRollupLeavesUnsupportedPollingGapsUntracked(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("rollup-gaps")
	serviceID := alertService(t, st, slug)
	if _, err := st.pool.Exec(ctx, `
		update services set poll_interval_seconds = 300, active_interval_seconds = 60 where id = $1`, serviceID); err != nil {
		t.Fatalf("set interval: %v", err)
	}
	now := time.Now().UTC()
	day := rollupDayStart(now).AddDate(0, 0, -3)
	if _, err := st.pool.Exec(ctx, `
		insert into status_events (service_id, status, changed_at)
		values ($1, 'ok', $2)`, serviceID, day.Add(-time.Hour)); err != nil {
		t.Fatalf("prior event: %v", err)
	}
	// Tolerance is 2 * 300s = 10m. Polls at 00:00, 00:05, 00:10 cover to 00:20;
	// 02:00 and 02:05 cover to 02:15.
	if _, err := st.pool.Exec(ctx, `
		insert into poll_runs (service_id, ok, created_at) values
			($1, true, $2::date + interval '0 minutes'),
			($1, true, $2::date + interval '5 minutes'),
			($1, true, $2::date + interval '10 minutes'),
			($1, false, $2::date + interval '30 minutes'),
			($1, true, $2::date + interval '2 hours'),
			($1, true, $2::date + interval '125 minutes')`,
		serviceID, rollupDate(day)); err != nil {
		t.Fatalf("poll runs: %v", err)
	}
	if err := st.BackfillStatusRollups(ctx, 60, now); err != nil {
		t.Fatalf("BackfillStatusRollups: %v", err)
	}
	var sec StatusSeconds
	var tracked int
	if err := st.pool.QueryRow(ctx, `
		select ok_seconds, unknown_seconds, tracked_seconds
		from daily_rollups
		where service_id = $1 and component_id is null and day = $2::date`,
		serviceID, rollupDate(day)).Scan(&sec.OK, &sec.Unknown, &tracked); err != nil {
		t.Fatalf("read rollup: %v", err)
	}
	want := (20 + 15) * 60
	if tracked != want || sec.OK != want || sec.Unknown != 0 {
		t.Errorf("gap day = ok %d unknown %d tracked %d, want %d ok/tracked and no unknown", sec.OK, sec.Unknown, tracked, want)
	}

	// A day with no successful polls in the poll_runs retention window has no
	// tracked time at all, even though an earlier state exists.
	emptyDay := day.AddDate(0, 0, 1)
	if _, err := st.pool.Exec(ctx, `
		insert into daily_rollups (service_id, component_id, day, tracked_seconds)
		values ($1, null, $2::date, 0)
		on conflict (service_id, day) where component_id is null do update set
			ok_seconds = 0, tracked_seconds = 0, updated_at = now()`, serviceID, rollupDate(emptyDay)); err != nil {
		t.Fatalf("reset empty day: %v", err)
	}
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := st.computeAndStoreRollups(ctx, tx, serviceID, emptyDay, emptyDay.AddDate(0, 0, 1), now, false); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("recompute empty day: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := st.pool.QueryRow(ctx, `
		select ok_seconds, unknown_seconds, tracked_seconds
		from daily_rollups
		where service_id = $1 and component_id is null and day = $2::date`,
		serviceID, rollupDate(emptyDay)).Scan(&sec.OK, &sec.Unknown, &tracked); err != nil {
		t.Fatalf("read empty day: %v", err)
	}
	if tracked != 0 || sec.OK != 0 || sec.Unknown != 0 {
		t.Errorf("unpolled recent day = ok %d unknown %d tracked %d, want zero", sec.OK, sec.Unknown, tracked)
	}
}

// The schema accepts one service row and one row per component for a day, and
// rejects seconds beyond the tracked time or a full day.
func TestDailyRollupsConstraints(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("rollup-constraints")
	serviceID := alertService(t, st, slug)
	day := rollupDate(rollupDayStart(time.Now().UTC()))

	if _, err := st.pool.Exec(ctx, `
		insert into daily_rollups (service_id, component_id, day, tracked_seconds)
		values ($1, null, $2::date, 10)`, serviceID, day); err != nil {
		t.Fatalf("insert service row: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		insert into daily_rollups (service_id, component_id, day, tracked_seconds)
		values ($1, null, $2::date, 10)`, serviceID, day); err == nil {
		t.Error("a second service row for the same day was accepted")
	}
	if _, err := st.pool.Exec(ctx, `
		insert into daily_rollups (service_id, component_id, day, tracked_seconds)
		values ($1, null, $2::date, 90000)`, serviceID, day); err == nil {
		t.Error("a tracked day longer than 24 hours was accepted")
	}
	if _, err := st.pool.Exec(ctx, `
		insert into daily_rollups (service_id, component_id, day, ok_seconds, tracked_seconds)
		values ($1, null, $2::date, 20, 10)`, serviceID, day); err == nil {
		t.Error("status seconds above tracked_seconds were accepted")
	}
}

// Legacy fallback days do not disappear when a service has a rollup row for
// another day, and when a rollup exists it wins over the legacy worst state.
func TestStatusHistoryUsesRollupsAndFallsBack(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("status-history-fallback")
	serviceID := alertService(t, st, slug)
	now := time.Now().UTC()
	today := rollupDayStart(now)
	day := today.AddDate(0, 0, -3)
	dayStart := day

	if _, err := st.pool.Exec(ctx, `
		update services set poll_interval_seconds = 300, active_interval_seconds = 60 where id = $1`, serviceID); err != nil {
		t.Fatalf("set interval: %v", err)
	}
	// Polls at 10:00 and 11:00 with a status change; tolerance is 10m.
	for _, at := range []time.Time{dayStart.Add(10 * time.Hour), dayStart.Add(11 * time.Hour)} {
		if _, err := st.pool.Exec(ctx, `
			insert into poll_runs (service_id, ok, created_at) values ($1, true, $2)`,
			serviceID, at); err != nil {
			t.Fatalf("poll run: %v", err)
		}
	}
	if _, err := st.pool.Exec(ctx, `
		insert into status_events (service_id, status, changed_at)
		values ($1, 'ok', $2), ($1, 'degraded', $3)`,
		serviceID, dayStart.Add(10*time.Hour), dayStart.Add(11*time.Hour)); err != nil {
		t.Fatalf("events: %v", err)
	}
	// Only the changed day has a rollup row; the following days do not.
	if _, err := st.pool.Exec(ctx, `
		insert into daily_rollups
			(service_id, component_id, day, ok_seconds, degraded_seconds, tracked_seconds)
		values ($1, null, $2::date, 600, 600, 1200)`,
		serviceID, rollupDate(day)); err != nil {
		t.Fatalf("rollup row: %v", err)
	}

	history, err := st.statusHistoryAt(ctx, slug, Public(), 7, "", now)
	if err != nil {
		t.Fatalf("StatusHistory: %v", err)
	}
	if history.Days != 7 || len(history.Service.Days) != 7 {
		t.Fatalf("days = %d/%d, want 7", history.Days, len(history.Service.Days))
	}
	var rolled *StatusHistoryDay
	for i := range history.Service.Days {
		if history.Service.Days[i].Date == rollupDate(day) {
			rolled = &history.Service.Days[i]
		}
	}
	if rolled == nil || rolled.TrackedSeconds != 1200 || rolled.Seconds.OK != 600 ||
		rolled.Seconds.Degraded != 600 || rolled.Worst != "degraded" || rolled.Approximate {
		t.Errorf("rolled day = %+v, want 1200 tracked with 600 ok and 600 degraded", rolled)
	}
	if history.Service.Coverage.TrackedDays != 4 {
		// 3 days before the rolled day fall back to the carried degraded state,
		// plus the rolled day itself.
		t.Logf("coverage = %+v", history.Service.Coverage)
	}
	// A day after the last event with no rollup row falls back to the legacy
	// carried state and is marked approximate.
	nextDay := history.Service.Days[4]
	if nextDay.Date != rollupDate(day.AddDate(0, 0, 1)) {
		t.Fatalf("expected next day at index 4, got %s", nextDay.Date)
	}
	if !nextDay.Approximate || nextDay.Worst != "degraded" || nextDay.TrackedSeconds != 0 {
		t.Errorf("fallback day = %+v, want approximate degraded with zero tracked", nextDay)
	}
}

// The closer refreshes every active service, but only public slugs are
// returned for the public live feed signal.
func TestCloseStatusRollupsSignalsOnlyPublicServices(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	publicSlug := uniqueName("rollup-closer-public")
	privateSlug := uniqueName("rollup-closer-private")
	alertService(t, st, publicSlug)
	privateID := alertService(t, st, privateSlug)
	private := "private"
	if err := st.UpdateService(ctx, privateSlug, ServicePatch{Visibility: &private}); err != nil {
		t.Fatalf("make private: %v", err)
	}
	// A poll today gives both services a recent day to refresh.
	now := time.Now().UTC()
	for _, id := range []int64{mustServiceID(t, st, publicSlug), privateID} {
		if _, err := st.pool.Exec(ctx, `
			insert into status_events (service_id, status, changed_at)
			values ($1, 'ok', $2)`, id, now); err != nil {
			t.Fatalf("insert event: %v", err)
		}
		if _, err := st.pool.Exec(ctx, `
			insert into poll_runs (service_id, ok, created_at)
			values ($1, true, $2)`, id, now); err != nil {
			t.Fatalf("insert poll run: %v", err)
		}
	}
	slugs, err := st.CloseStatusRollups(ctx, now)
	if err != nil {
		t.Fatalf("CloseStatusRollups: %v", err)
	}
	found := false
	for _, slug := range slugs {
		if slug == privateSlug {
			t.Errorf("private slug %q was returned for the public live signal", slug)
		}
		if slug == publicSlug {
			found = true
		}
	}
	if !found {
		t.Errorf("public slug %q missing from %v", publicSlug, slugs)
	}
}

func mustServiceID(t *testing.T, st *Store, slug string) int64 {
	t.Helper()
	id, _, err := st.PublicService(context.Background(), slug)
	if err != nil {
		t.Fatalf("PublicService %s: %v", slug, err)
	}
	return id
}

// The service card is component-time weighted: one long-degraded component
// among seven healthy ones leaves the bar mostly green, even when the service
// overall row was degraded all day.
func TestStatusHistoryServiceAveragesComponentRollups(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("status-history-weighted")
	serviceID := alertService(t, st, slug)
	now := time.Now().UTC()
	today := rollupDayStart(now)

	componentIDs := make([]int64, 0, 8)
	for i := 0; i < 8; i++ {
		var id int64
		if err := st.pool.QueryRow(ctx, `
			insert into components (service_id, source_id, name, position, active)
			values ($1, $2, $3, $4, true) returning id`,
			serviceID, fmt.Sprintf("c%d", i), fmt.Sprintf("Component %d", i), i).Scan(&id); err != nil {
			t.Fatalf("create component %d: %v", i, err)
		}
		componentIDs = append(componentIDs, id)
	}

	insertRollup := func(componentID *int64, day time.Time, sec StatusSeconds, tracked int) {
		t.Helper()
		if _, err := st.pool.Exec(ctx, `
			insert into daily_rollups
				(service_id, component_id, day, ok_seconds, degraded_seconds, partial_seconds,
				 major_seconds, maintenance_seconds, unknown_seconds, tracked_seconds, incident_count, updated_at)
			values ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, 0, now())
			on conflict (service_id, day) where component_id is null do update set
				ok_seconds = excluded.ok_seconds, degraded_seconds = excluded.degraded_seconds,
				partial_seconds = excluded.partial_seconds, major_seconds = excluded.major_seconds,
				maintenance_seconds = excluded.maintenance_seconds, unknown_seconds = excluded.unknown_seconds,
				tracked_seconds = excluded.tracked_seconds, updated_at = now()`,
			serviceID, componentID, rollupDate(day), sec.OK, sec.Degraded, sec.Partial,
			sec.Major, sec.Maintenance, sec.Unknown, tracked); err != nil {
			// The component conflict target differs from the service one.
			if componentID != nil {
				if _, err := st.pool.Exec(ctx, `
					insert into daily_rollups
						(service_id, component_id, day, ok_seconds, degraded_seconds, partial_seconds,
						 major_seconds, maintenance_seconds, unknown_seconds, tracked_seconds, incident_count, updated_at)
					values ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, 0, now())
					on conflict (component_id, day) where component_id is not null do update set
						ok_seconds = excluded.ok_seconds, degraded_seconds = excluded.degraded_seconds,
						partial_seconds = excluded.partial_seconds, major_seconds = excluded.major_seconds,
						maintenance_seconds = excluded.maintenance_seconds, unknown_seconds = excluded.unknown_seconds,
						tracked_seconds = excluded.tracked_seconds, updated_at = now()`,
					serviceID, *componentID, rollupDate(day), sec.OK, sec.Degraded, sec.Partial,
					sec.Major, sec.Maintenance, sec.Unknown, tracked); err != nil {
					t.Fatalf("insert component rollup: %v", err)
				}
				return
			}
			t.Fatalf("insert service rollup: %v", err)
		}
	}

	degradedDay := today.AddDate(0, 0, -20)
	for i := 0; i < 20; i++ {
		day := today.AddDate(0, 0, -(20 - i))
		// The old service overall row was degraded all day.
		insertRollup(nil, day, StatusSeconds{Degraded: 86400}, 86400)
		for j, id := range componentIDs {
			compID := id
			if j == 0 {
				insertRollup(&compID, day, StatusSeconds{Degraded: 86400}, 86400)
			} else {
				insertRollup(&compID, day, StatusSeconds{OK: 86400}, 86400)
			}
		}
	}

	history, err := st.statusHistoryAt(ctx, slug, Public(), 30, "", now)
	if err != nil {
		t.Fatalf("StatusHistory: %v", err)
	}
	for _, day := range history.Service.Days {
		if day.Date < rollupDate(degradedDay) || day.Date >= rollupDate(today) {
			continue
		}
		if day.Seconds.OK != 75600 || day.Seconds.Degraded != 10800 || day.TrackedSeconds != 86400 {
			t.Fatalf("%s = %+v, want 7/8 ok and 1/8 degraded", day.Date, day)
		}
		if day.Worst != "degraded" || !day.ComponentWeighted {
			t.Errorf("%s worst/weighted = %q/%v", day.Date, day.Worst, day.ComponentWeighted)
		}
		if day.ComponentCounts["ok"] != 7 || day.ComponentCounts["degraded"] != 1 {
			t.Errorf("%s counts = %+v, want 7 ok and 1 degraded", day.Date, day.ComponentCounts)
		}
	}
}

// Mixed unknown/maintenance, an untracked component and today's partial day
// keep the component-weighted average and fall back to the service row only
// when no component has a rollup for that day.
func TestStatusHistoryServiceAggregationEdgeCases(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("status-history-edges")
	serviceID := alertService(t, st, slug)
	now := time.Now().UTC()
	today := rollupDayStart(now)
	day := today.AddDate(0, 0, -2)

	ids := make([]int64, 0, 4)
	for i := 0; i < 4; i++ {
		var id int64
		if err := st.pool.QueryRow(ctx, `
			insert into components (service_id, source_id, name, position, active)
			values ($1, $2, $3, $4, true) returning id`,
			serviceID, fmt.Sprintf("e%d", i), fmt.Sprintf("Edge %d", i), i).Scan(&id); err != nil {
			t.Fatalf("create component: %v", err)
		}
		ids = append(ids, id)
	}
	insertComp := func(id int64, at time.Time, sec StatusSeconds, tracked int) {
		t.Helper()
		if _, err := st.pool.Exec(ctx, `
			insert into daily_rollups
				(service_id, component_id, day, ok_seconds, degraded_seconds, partial_seconds,
				 major_seconds, maintenance_seconds, unknown_seconds, tracked_seconds, updated_at)
			values ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, now())`,
			serviceID, id, rollupDate(at), sec.OK, sec.Degraded, sec.Partial, sec.Major,
			sec.Maintenance, sec.Unknown, tracked); err != nil {
			t.Fatalf("insert component rollup: %v", err)
		}
	}
	// Day: 2 ok, 1 maintenance, 1 unknown with a half-day gap.
	insertComp(ids[0], day, StatusSeconds{OK: 86400}, 86400)
	insertComp(ids[1], day, StatusSeconds{OK: 86400}, 86400)
	insertComp(ids[2], day, StatusSeconds{Maintenance: 86400}, 86400)
	insertComp(ids[3], day, StatusSeconds{Unknown: 43200}, 43200)
	// Today partial: 4 components with different tracked time.
	insertComp(ids[0], today, StatusSeconds{OK: 3600}, 3600)
	insertComp(ids[1], today, StatusSeconds{OK: 1800}, 1800)
	insertComp(ids[2], today, StatusSeconds{OK: 0}, 0)
	insertComp(ids[3], today, StatusSeconds{Degraded: 900}, 900)
	// A day with only the service row falls back to it.
	fallbackDay := today.AddDate(0, 0, -3)
	if _, err := st.pool.Exec(ctx, `
		insert into daily_rollups
			(service_id, component_id, day, ok_seconds, tracked_seconds)
		values ($1, null, $2::date, 86400, 86400)`, serviceID, rollupDate(fallbackDay)); err != nil {
		t.Fatalf("insert service fallback row: %v", err)
	}

	history, err := st.statusHistoryAt(ctx, slug, Public(), 7, "", now)
	if err != nil {
		t.Fatalf("StatusHistory: %v", err)
	}
	mixed := findHistoryDayForStore(t, history.Service.Days, rollupDate(day))
	if mixed.Seconds.OK != 43200 || mixed.Seconds.Maintenance != 21600 || mixed.Seconds.Unknown != 10800 ||
		mixed.TrackedSeconds != 75600 || mixed.Worst != "unknown" || !mixed.ComponentWeighted {
		t.Errorf("mixed day = %+v, want ok 12h maintenance 6h unknown 3h tracked 21h", mixed)
	}
	if mixed.ComponentCounts["ok"] != 2 || mixed.ComponentCounts["maintenance"] != 1 || mixed.ComponentCounts["unknown"] != 1 {
		t.Errorf("mixed counts = %+v", mixed.ComponentCounts)
	}
	partial := findHistoryDayForStore(t, history.Service.Days, rollupDate(today))
	if partial.TrackedSeconds != 1575 || partial.Seconds.OK != 1350 || partial.Seconds.Degraded != 225 || partial.Complete {
		t.Errorf("today partial = %+v, want tracked 1575 ok 1350 degraded 225 incomplete", partial)
	}
	fallback := findHistoryDayForStore(t, history.Service.Days, rollupDate(fallbackDay))
	if fallback.Seconds.OK != 86400 || fallback.TrackedSeconds != 86400 || fallback.ComponentWeighted {
		t.Errorf("fallback day = %+v, want service row unchanged", fallback)
	}
}

func findHistoryDayForStore(t *testing.T, days []StatusHistoryDay, date string) StatusHistoryDay {
	t.Helper()
	for _, day := range days {
		if day.Date == date {
			return day
		}
	}
	t.Fatalf("day %s not found", date)
	return StatusHistoryDay{}
}

// The batched legacy fallback returns the same carried worst-state days as the
// single-component path for every component, including one with no events.
func TestLegacyWorstForComponentsMatchesSingleQueries(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("legacy-batch")
	serviceID := alertService(t, st, slug)
	now := time.Now().UTC()
	today := rollupDayStart(now)
	from := today.AddDate(0, 0, -6)
	until := today.AddDate(0, 0, 1)

	ids := make([]int64, 0, 3)
	for i := 0; i < 3; i++ {
		var id int64
		if err := st.pool.QueryRow(ctx, `
			insert into components (service_id, source_id, name, position, active)
			values ($1, $2, $3, $4, true) returning id`,
			serviceID, fmt.Sprintf("c%d", i), fmt.Sprintf("Component %d", i), i).Scan(&id); err != nil {
			t.Fatalf("create component: %v", err)
		}
		ids = append(ids, id)
	}
	insert := func(componentID int64, status string, at time.Time) {
		t.Helper()
		if _, err := st.pool.Exec(ctx, `
			insert into status_events (service_id, component_id, status, changed_at)
			values ($1, $2, $3, $4)`, serviceID, componentID, status, at); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}
	// c0 starts before the window, degrades for a day and recovers. c1 and c2
	// only change inside or stay empty to exercise the map defaults.
	insert(ids[0], "ok", from.AddDate(0, 0, -5))
	insert(ids[0], "degraded", from.AddDate(0, 0, 2).Add(12*time.Hour))
	insert(ids[0], "ok", from.AddDate(0, 0, 3).Add(6*time.Hour))
	insert(ids[1], "major", from.AddDate(0, 0, 1).Add(3*time.Hour))

	batched, err := st.legacyWorstForComponents(ctx, serviceID, ids, from, 7, until)
	if err != nil {
		t.Fatalf("legacyWorstForComponents: %v", err)
	}
	if len(batched) != len(ids) {
		t.Fatalf("batched entries = %d, want %d", len(batched), len(ids))
	}
	for _, id := range ids {
		single, err := st.legacyWorstForTarget(ctx, serviceID, &id, from, 7, until)
		if err != nil {
			t.Fatalf("legacyWorstForTarget %d: %v", id, err)
		}
		if !reflect.DeepEqual(batched[id], single) {
			t.Errorf("component %d batched = %v, single = %v", id, batched[id], single)
		}
	}
	if empty := batched[ids[2]]; len(empty) != 7 {
		t.Errorf("empty component days = %v, want 7 empty days", empty)
	} else {
		for i, status := range empty {
			if status != "" {
				t.Errorf("empty component day %d = %q, want empty", i, status)
			}
		}
	}
}

// Filtering the component series does not change the component-weighted
// service series, which must keep using every visible component.
func TestStatusHistoryFilterKeepsWholeServiceSeries(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug := uniqueName("status-history-filter")
	serviceID := alertService(t, st, slug)
	now := time.Now().UTC()
	day := rollupDayStart(now).AddDate(0, 0, -1)

	insertComponent := func(sourceID string, position int) int64 {
		t.Helper()
		var id int64
		if err := st.pool.QueryRow(ctx, `
			insert into components (service_id, source_id, name, position, active)
			values ($1, $2, $3, $4, true) returning id`,
			serviceID, sourceID, sourceID, position).Scan(&id); err != nil {
			t.Fatalf("create component: %v", err)
		}
		return id
	}
	insertRollup := func(componentID int64, sec StatusSeconds, tracked int) {
		t.Helper()
		if _, err := st.pool.Exec(ctx, `
			insert into daily_rollups
				(service_id, component_id, day, ok_seconds, degraded_seconds, partial_seconds,
				 major_seconds, maintenance_seconds, unknown_seconds, tracked_seconds, updated_at)
			values ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, now())`,
			serviceID, componentID, rollupDate(day), sec.OK, sec.Degraded, sec.Partial,
			sec.Major, sec.Maintenance, sec.Unknown, tracked); err != nil {
			t.Fatalf("insert rollup: %v", err)
		}
	}
	okID := insertComponent("ok-one", 1)
	degradedID := insertComponent("degraded-one", 2)
	insertRollup(okID, StatusSeconds{OK: 86400}, 86400)
	insertRollup(degradedID, StatusSeconds{Degraded: 86400}, 86400)

	full, err := st.statusHistoryAt(ctx, slug, Public(), 7, "", now)
	if err != nil {
		t.Fatalf("full history: %v", err)
	}
	filtered, err := st.statusHistoryFor(ctx, slug, Public(), 7, "", []string{"degraded-one"}, now)
	if err != nil {
		t.Fatalf("filtered history: %v", err)
	}
	if len(filtered.Components) != 1 || filtered.Components[0].SourceID != "degraded-one" {
		t.Fatalf("filtered components = %+v, want only degraded-one", filtered.Components)
	}
	if !reflect.DeepEqual(filtered.Service.Days, full.Service.Days) {
		t.Errorf("filtered service days changed: %+v vs %+v", filtered.Service.Days, full.Service.Days)
	}
	only, err := st.statusHistoryFor(ctx, slug, Public(), 7, "", []string{}, now)
	if err != nil {
		t.Fatalf("service only history: %v", err)
	}
	if len(only.Components) != 0 || !reflect.DeepEqual(only.Service.Days, full.Service.Days) {
		t.Errorf("service-only result = %d components, service match %v", len(only.Components), reflect.DeepEqual(only.Service.Days, full.Service.Days))
	}
}
