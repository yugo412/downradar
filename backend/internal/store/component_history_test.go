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

	history, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 0)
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

	history, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 420)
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
	if _, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("public read of a private service = %v, want ErrNotFound", err)
	}
	if _, err := st.ComponentHistory(ctx, slug, "web", staff, 60, 0); err != nil {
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
	if _, err := st.ComponentHistory(ctx, slug, "web", Public(), 60, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("public read of a hidden component = %v, want ErrNotFound", err)
	}
	if _, err := st.ComponentHistory(ctx, slug, "web", staff, 60, 0); err != nil {
		t.Errorf("staff read of a hidden component: %v", err)
	}
}
