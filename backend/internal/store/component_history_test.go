package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func componentHistoryFixture(t *testing.T, st *Store) (slug string, serviceID, componentID int64) {
	t.Helper()

	ctx := context.Background()
	slug = uniqueName("component-history")
	serviceID = alertService(t, st, slug)
	if err := st.pool.QueryRow(ctx, `
		insert into components (service_id, source_id, name, position, active)
		values ($1, 'web', 'Web', 1, true)
		returning id`, serviceID).Scan(&componentID); err != nil {
		t.Fatalf("create component: %v", err)
	}
	return slug, serviceID, componentID
}

// The bar has one entry per day, carries the state forward between changes and
// keeps the worst state a day reached when it changed more than once.
func TestComponentHistoryFillsSixtyDaysFromEvents(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug, serviceID, componentID := componentHistoryFixture(t, st)

	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	date := func(daysAgo int) string { return today.AddDate(0, 0, -daysAgo).Format("2006-01-02") }
	event := func(daysAgo, hour int, status string) {
		t.Helper()
		at := today.AddDate(0, 0, -daysAgo).Add(time.Duration(hour) * time.Hour)
		if _, err := st.pool.Exec(ctx, `
			insert into status_events (service_id, component_id, status, changed_at)
			values ($1, $2, $3, $4)`, serviceID, componentID, status, at); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}

	event(80, 12, "ok") // before the window: seeds the state the window starts in
	event(40, 9, "degraded")
	event(39, 9, "ok")
	event(10, 8, "major")
	event(10, 16, "degraded") // same day: the worst state wins
	event(9, 1, "ok")

	history, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 0, "")
	if err != nil {
		t.Fatalf("ComponentHistory: %v", err)
	}
	if len(history.Days) != 60 {
		t.Fatalf("days = %d, want 60", len(history.Days))
	}
	if history.SourceID != "web" {
		t.Errorf("sourceId = %q, want web", history.SourceID)
	}
	if first, last := history.Days[0].Date, history.Days[59].Date; first != date(59) || last != date(0) {
		t.Errorf("window = %s..%s, want %s..%s", first, last, date(59), date(0))
	}

	want := map[string]string{
		date(59): "ok",
		date(41): "ok",
		date(40): "degraded",
		// The recovery came at 09:00, so the day still spent nine hours degraded.
		date(39): "degraded",
		date(38): "ok",
		date(11): "ok",
		date(10): "major",
		// Same here: it was degraded from midnight until the 01:00 poll.
		date(9): "degraded",
		date(8): "ok",
		date(0): "ok",
	}
	for _, day := range history.Days {
		if expected, ok := want[day.Date]; ok && day.Status != expected {
			t.Errorf("%s = %q, want %q", day.Date, day.Status, expected)
		}
	}
}

// Days before a component had any recorded state are empty rather than ok, so
// the bar can draw them differently. A different UTC offset moves the day
// boundary with the reader.
func TestComponentHistoryLeavesUnrecordedDaysEmpty(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug, _, _ := componentHistoryFixture(t, st)

	history, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 420, "")
	if err != nil {
		t.Fatalf("ComponentHistory: %v", err)
	}
	for _, day := range history.Days {
		if day.Status != "" {
			t.Fatalf("%s = %q, want empty before any event", day.Date, day.Status)
		}
	}
	wantToday := time.Now().In(time.FixedZone("", 420*60)).Format("2006-01-02")
	if last := history.Days[len(history.Days)-1].Date; last != wantToday {
		t.Errorf("last day = %s, want %s in the reader's zone", last, wantToday)
	}
}

// A service the public cannot see, and a component hidden from the public page,
// keep their history from the public route.
func TestComponentHistoryRespectsVisibility(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug, serviceID, _ := componentHistoryFixture(t, st)

	staff := Viewer{UserID: 1, IsStaff: true}

	if _, err := st.pool.Exec(ctx, `
		update services set visibility = 'private' where id = $1`, serviceID); err != nil {
		t.Fatalf("make service private: %v", err)
	}
	if _, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 0, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("public read of a private service = %v, want ErrNotFound", err)
	}
	if _, err := st.ComponentHistory(ctx, slug, "web", staff, 60, 0, ""); err != nil {
		t.Errorf("staff read of a private service: %v", err)
	}

	if _, err := st.pool.Exec(ctx, `
		update services set visibility = 'public' where id = $1`, serviceID); err != nil {
		t.Fatalf("make service public: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		update components set hidden = true where service_id = $1 and source_id = 'web'`, serviceID); err != nil {
		t.Fatalf("hide component: %v", err)
	}
	if _, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 0, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("public read of a hidden component = %v, want ErrNotFound", err)
	}
	if _, err := st.ComponentHistory(ctx, slug, "web", staff, 60, 0, ""); err != nil {
		t.Errorf("staff read of a hidden component: %v", err)
	}
}

// An end date moves the sixty-day window back, and the day boundary follows the
// reader's offset.
func TestComponentHistoryEndsOnRequestedDate(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug, serviceID, componentID := componentHistoryFixture(t, st)

	loc := time.FixedZone("", 420*60)
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	endDay := today.AddDate(0, 0, -20)
	event := func(daysAgo, hour int, status string) {
		t.Helper()
		at := today.AddDate(0, 0, -daysAgo).Add(time.Duration(hour) * time.Hour)
		if _, err := st.pool.Exec(ctx, `
			insert into status_events (service_id, component_id, status, changed_at)
			values ($1, $2, $3, $4)`, serviceID, componentID, status, at); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}

	event(30, 10, "ok")
	event(20, 9, "degraded")
	event(19, 9, "ok")
	event(5, 12, "major") // after the requested end date, outside the window

	end := endDay.Format("2006-01-02")
	history, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 420, end)
	if err != nil {
		t.Fatalf("ComponentHistory: %v", err)
	}
	if len(history.Days) != 60 {
		t.Fatalf("days = %d, want 60", len(history.Days))
	}
	if first, last := history.Days[0].Date, history.Days[59].Date; first != endDay.AddDate(0, 0, -59).Format("2006-01-02") || last != end {
		t.Errorf("window = %s..%s, want %s..%s", first, last, endDay.AddDate(0, 0, -59).Format("2006-01-02"), end)
	}
	if got := history.Days[59].Status; got != "degraded" {
		t.Errorf("end day status = %q, want degraded", got)
	}
	if got := history.Days[58].Status; got != "ok" {
		t.Errorf("day after end-day incident = %q, want ok (recovery before noon)", got)
	}
	for _, day := range history.Days {
		if day.Date > end {
			t.Errorf("day %s is after the requested end %s", day.Date, end)
		}
	}
}

func TestComponentHistoryRejectsBadEndDate(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug, _, _ := componentHistoryFixture(t, st)

	if _, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 0, "not-a-date"); err == nil {
		t.Error("a bad end date was accepted")
	}
}

// ComponentStatusesOn reconstructs each component's worst state for one day
// from status_events, carries prior state in, leaves unrecorded components
// unknown, and keeps visibility and hidden rules.
func TestComponentStatusesOnReconstructsPastDay(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	slug, serviceID, webID := componentHistoryFixture(t, st)

	var apiID, hiddenID, newID int64
	for _, c := range []struct {
		sourceID string
		name     string
		position int
		hidden   bool
		id       *int64
	}{
		{"api", "API", 2, false, &apiID},
		{"secret", "Secret", 3, true, &hiddenID},
		{"fresh", "Fresh", 4, false, &newID},
	} {
		if err := st.pool.QueryRow(ctx, `
			insert into components (service_id, source_id, name, position, active, hidden)
			values ($1, $2, $3, $4, true, $5)
			returning id`, serviceID, c.sourceID, c.name, c.position, c.hidden).Scan(c.id); err != nil {
			t.Fatalf("create component %s: %v", c.sourceID, err)
		}
	}

	loc := time.FixedZone("", 420*60)
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	target := today.AddDate(0, 0, -10)
	date := target.Format("2006-01-02")
	event := func(componentID int64, daysAgo, hour int, status string) {
		t.Helper()
		at := today.AddDate(0, 0, -daysAgo).Add(time.Duration(hour) * time.Hour)
		if _, err := st.pool.Exec(ctx, `
			insert into status_events (service_id, component_id, status, changed_at)
			values ($1, $2, $3, $4)`, serviceID, componentID, status, at); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}

	// web: ok before the day, degraded then major inside it; the worst wins.
	event(webID, 15, 9, "ok")
	event(webID, 10, 8, "degraded")
	event(webID, 10, 12, "major")
	event(webID, 9, 1, "ok")
	// api: major before the day, recovered to ok on the day; inherited state counts.
	event(apiID, 15, 9, "major")
	event(apiID, 10, 14, "ok")
	// secret: hidden, has history; only staff may see it.
	event(hiddenID, 15, 9, "degraded")
	// fresh: no events before or on the day; event only after it.
	event(newID, 2, 9, "major")

	public, err := st.ComponentStatusesOn(ctx, slug, date, 420, Public())
	if err != nil {
		t.Fatalf("ComponentStatusesOn public: %v", err)
	}
	if public.Date != date {
		t.Errorf("date = %q, want %q", public.Date, date)
	}
	got := map[string]ComponentView{}
	for _, c := range public.Components {
		got[c.SourceID] = c
	}
	if _, ok := got["secret"]; ok {
		t.Error("public response included a hidden component")
	}
	if len(got) != 3 {
		t.Fatalf("public components = %d, want 3", len(got))
	}
	if got["web"].Status != "major" {
		t.Errorf("web = %q, want major (day worst)", got["web"].Status)
	}
	if got["api"].Status != "major" {
		t.Errorf("api = %q, want major (inherited before the day's recovery)", got["api"].Status)
	}
	if got["fresh"].Status != "unknown" {
		t.Errorf("fresh = %q, want unknown before any recorded state", got["fresh"].Status)
	}
	if got["web"].Group != "" || got["web"].Position != 1 {
		t.Errorf("component metadata lost: %+v", got["web"])
	}

	staff := Viewer{UserID: 1, IsStaff: true}
	withHidden, err := st.ComponentStatusesOn(ctx, slug, date, 420, staff)
	if err != nil {
		t.Fatalf("ComponentStatusesOn staff: %v", err)
	}
	if len(withHidden.Components) != 4 {
		t.Fatalf("staff components = %d, want 4", len(withHidden.Components))
	}
	foundHidden := false
	for _, c := range withHidden.Components {
		if c.SourceID == "secret" {
			foundHidden = true
			if c.Status != "degraded" || !c.Hidden {
				t.Errorf("hidden component = %+v, want degraded and hidden", c)
			}
		}
	}
	if !foundHidden {
		t.Error("staff response did not include the hidden component")
	}
}

func TestComponentStatusesOnRespectsVisibility(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := newTestUser(t, st, "subscriber")
	stranger := newTestUser(t, st, "subscriber")
	staff := Viewer{UserID: 1, IsStaff: true}
	slug := newPrivateService(t, st, owner)

	var serviceID int64
	if err := st.pool.QueryRow(ctx, `select id from services where slug = $1`, slug).Scan(&serviceID); err != nil {
		t.Fatalf("service id: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		insert into components (service_id, source_id, name, position, active)
		values ($1, 'web', 'Web', 1, true)`, serviceID); err != nil {
		t.Fatalf("create component: %v", err)
	}

	date := time.Now().UTC().Format("2006-01-02")
	if _, err := st.ComponentStatusesOn(ctx, slug, date, 0, Public()); !errors.Is(err, ErrNotFound) {
		t.Errorf("public read of a private service = %v, want ErrNotFound", err)
	}
	if _, err := st.ComponentStatusesOn(ctx, slug, date, 0, Viewer{UserID: stranger.ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("stranger read of a private service = %v, want ErrNotFound", err)
	}
	if _, err := st.ComponentStatusesOn(ctx, slug, date, 0, Viewer{UserID: owner.ID}); err != nil {
		t.Errorf("owner read of a private service: %v", err)
	}
	if _, err := st.ComponentStatusesOn(ctx, slug, date, 0, staff); err != nil {
		t.Errorf("staff read of a private service: %v", err)
	}
	if _, err := st.ComponentStatusesOn(ctx, slug, "bad-date", 0, staff); err == nil {
		t.Error("a bad date was accepted")
	}
}
