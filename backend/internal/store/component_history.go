package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"downradar.info/backend/internal/adapters"
)

// ComponentDay is one day of a component's past. Status is empty for a day
// before the component had any recorded state.
type ComponentDay struct {
	Date   string `json:"date"`
	Status string `json:"status"`
}

// ComponentHistory is one bar per day for a single component, oldest first.
type ComponentHistory struct {
	SourceID string         `json:"sourceId"`
	Days     []ComponentDay `json:"days"`
}

// ComponentHistory reads the last days days of one component's status, one
// entry per day in the zone offsetMinutes east of UTC that the browser sent.
// A day carries the worst state it was in, including the state inherited from
// the last change before it, so a recovery at noon still marks the morning.
//
// The history is the same append-only status_events the vendor timeline reads;
// a component that was only added yesterday has no rows for the days before.
func (s *Store) ComponentHistory(
	ctx context.Context, slug, sourceID string, viewer Viewer, days, offsetMinutes int,
) (*ComponentHistory, error) {
	if days < 1 {
		days = 1
	}
	if offsetMinutes < -720 {
		offsetMinutes = -720
	}
	if offsetMinutes > 840 {
		offsetMinutes = 840
	}

	var serviceID int64
	err := s.pool.QueryRow(ctx, `
		select s.id
		from services s
		where s.slug = $1 and s.active and s.status = 'published'
		  and (s.visibility = 'public'
		       or ($2::bigint > 0 and s.owner_id = $2)
		       or $3::boolean)`, slug, viewer.UserID, viewer.IsStaff,
	).Scan(&serviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read: component history service %s: %w", slug, err)
	}

	var componentID int64
	var hidden bool
	err = s.pool.QueryRow(ctx, `
		select c.id, c.hidden
		from components c
		where c.service_id = $1 and c.source_id = $2 and c.active`,
		serviceID, sourceID,
	).Scan(&componentID, &hidden)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read: component history component %s: %w", sourceID, err)
	}
	// A hidden component is not on the public page, so only staff may ask for
	// the history behind it.
	if hidden && !viewer.IsStaff {
		return nil, ErrNotFound
	}

	loc := time.FixedZone("", offsetMinutes*60)
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	from := today.AddDate(0, 0, -(days - 1))
	until := today.AddDate(0, 0, 1)

	var state string
	err = s.pool.QueryRow(ctx, `
		select status
		from status_events
		where component_id = $1 and changed_at < $2
		order by changed_at desc, id desc
		limit 1`, componentID, from.UTC(),
	).Scan(&state)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read: component history before window: %w", err)
	}

	type event struct {
		status string
		at     time.Time
	}
	rows, err := s.pool.Query(ctx, `
		select status, changed_at
		from status_events
		where component_id = $1 and changed_at >= $2 and changed_at < $3
		order by changed_at asc, id asc`, componentID, from.UTC(), until.UTC())
	if err != nil {
		return nil, fmt.Errorf("read: component history events: %w", err)
	}
	var events []event
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.status, &e.at); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read: scan component history event: %w", err)
		}
		events = append(events, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]ComponentDay, 0, days)
	next := 0
	for i := 0; i < days; i++ {
		start := from.AddDate(0, 0, i)
		end := start.AddDate(0, 0, 1)
		dayStatus := state
		for next < len(events) && events[next].at.Before(end) {
			dayStatus = worstStatus(dayStatus, events[next].status)
			state = events[next].status
			next++
		}
		out = append(out, ComponentDay{Date: start.Format("2006-01-02"), Status: dayStatus})
	}

	return &ComponentHistory{SourceID: sourceID, Days: out}, nil
}

// worstStatus keeps the more severe of two states for one day's bar, with an
// empty state meaning no recorded status yet.
func worstStatus(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if adapters.Health(b).Severity() > adapters.Health(a).Severity() {
		return b
	}
	return a
}
