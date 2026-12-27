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
// When endDate is set (YYYY-MM-DD) the window ends on that calendar day instead
// of today, both in the reader's zone.
//
// The history is the same append-only status_events the vendor timeline reads;
// a component that was only added yesterday has no rows for the days before.
func (s *Store) ComponentHistory(
	ctx context.Context, slug, sourceID string, viewer Viewer, days, offsetMinutes int, endDate string,
) (*ComponentHistory, error) {
	if days < 1 {
		days = 1
	}
	loc := componentLocation(offsetMinutes)

	serviceID, err := s.visibleServiceID(ctx, slug, viewer)
	if err != nil {
		return nil, err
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

	today, err := componentDay(endDate, loc)
	if err != nil {
		return nil, err
	}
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

	rows, err := s.pool.Query(ctx, `
		select status, changed_at
		from status_events
		where component_id = $1 and changed_at >= $2 and changed_at < $3
		order by changed_at asc, id asc`, componentID, from.UTC(), until.UTC())
	if err != nil {
		return nil, fmt.Errorf("read: component history events: %w", err)
	}
	var events []historyEvent
	for rows.Next() {
		var e historyEvent
		if err := rows.Scan(&e.Status, &e.At); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read: scan component history event: %w", err)
		}
		events = append(events, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &ComponentHistory{
		SourceID: sourceID,
		Days:     historyDays(from, days, state, events),
	}, nil
}

// ComponentHistories reads the same bars as ComponentHistory for every visible
// component of a service in one call, so the detail page can draw a bar beside
// every row without asking once per row. Hidden components are included only
// for staff, matching the component list the page shows them.
func (s *Store) ComponentHistories(
	ctx context.Context, slug string, viewer Viewer, days, offsetMinutes int, endDate string,
) ([]ComponentHistory, error) {
	if days < 1 {
		days = 1
	}
	loc := componentLocation(offsetMinutes)

	serviceID, err := s.visibleServiceID(ctx, slug, viewer)
	if err != nil {
		return nil, err
	}

	today, err := componentDay(endDate, loc)
	if err != nil {
		return nil, err
	}
	from := today.AddDate(0, 0, -(days - 1))
	until := today.AddDate(0, 0, 1)

	rows, err := s.pool.Query(ctx, `
		select c.id, c.source_id, c.hidden
		from components c
		where c.service_id = $1 and c.active
		order by c.position, c.name`, serviceID)
	if err != nil {
		return nil, fmt.Errorf("read: component histories components: %w", err)
	}
	type componentRow struct {
		id       int64
		sourceID string
		hidden   bool
	}
	var components []componentRow
	ids := make([]int64, 0)
	for rows.Next() {
		var c componentRow
		if err := rows.Scan(&c.id, &c.sourceID, &c.hidden); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read: scan component history component: %w", err)
		}
		if c.hidden && !viewer.IsStaff {
			continue
		}
		components = append(components, c)
		ids = append(ids, c.id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(components) == 0 {
		return []ComponentHistory{}, nil
	}

	priorStates := make(map[int64]string, len(components))
	priorRows, err := s.pool.Query(ctx, `
		select distinct on (component_id) component_id, status
		from status_events
		where component_id = any($1::bigint[]) and changed_at < $2
		order by component_id, changed_at desc, id desc`, ids, from.UTC())
	if err != nil {
		return nil, fmt.Errorf("read: component histories before window: %w", err)
	}
	for priorRows.Next() {
		var id int64
		var status string
		if err := priorRows.Scan(&id, &status); err != nil {
			priorRows.Close()
			return nil, fmt.Errorf("read: scan component history prior state: %w", err)
		}
		priorStates[id] = status
	}
	priorRows.Close()
	if err := priorRows.Err(); err != nil {
		return nil, err
	}

	eventsByComponent := make(map[int64][]historyEvent, len(components))
	eventRows, err := s.pool.Query(ctx, `
		select component_id, status, changed_at
		from status_events
		where component_id = any($1::bigint[]) and changed_at >= $2 and changed_at < $3
		order by component_id, changed_at asc, id asc`, ids, from.UTC(), until.UTC())
	if err != nil {
		return nil, fmt.Errorf("read: component histories events: %w", err)
	}
	for eventRows.Next() {
		var id int64
		var e historyEvent
		if err := eventRows.Scan(&id, &e.Status, &e.At); err != nil {
			eventRows.Close()
			return nil, fmt.Errorf("read: scan component history event: %w", err)
		}
		eventsByComponent[id] = append(eventsByComponent[id], e)
	}
	eventRows.Close()
	if err := eventRows.Err(); err != nil {
		return nil, err
	}

	out := make([]ComponentHistory, 0, len(components))
	for _, c := range components {
		out = append(out, ComponentHistory{
			SourceID: c.sourceID,
			Days:     historyDays(from, days, priorStates[c.id], eventsByComponent[c.id]),
		})
	}
	return out, nil
}

type historyEvent struct {
	Status string
	At     time.Time
}

func historyDays(from time.Time, days int, state string, events []historyEvent) []ComponentDay {
	out := make([]ComponentDay, 0, days)
	next := 0
	for i := 0; i < days; i++ {
		start := from.AddDate(0, 0, i)
		end := start.AddDate(0, 0, 1)
		dayStatus := state
		for next < len(events) && events[next].At.Before(end) {
			dayStatus = worstStatus(dayStatus, events[next].Status)
			state = events[next].Status
			next++
		}
		out = append(out, ComponentDay{Date: start.Format("2006-01-02"), Status: dayStatus})
	}
	return out
}

// ComponentStatusDay is one service's component states reconstructed for a
// single calendar day in the reader's zone.
type ComponentStatusDay struct {
	Date       string          `json:"date"`
	Components []ComponentView `json:"components"`
}

// ComponentStatusesOn returns the visible components of a service with the
// worst status each held on date (YYYY-MM-DD) in the reader's zone. The same
// daily-worst rule as ComponentHistory is used, carrying prior state into the
// day from status_events; a component with no recorded state by the end of that
// day is unknown. Hidden components are included only for staff, matching the
// current component list.
func (s *Store) ComponentStatusesOn(
	ctx context.Context, slug, date string, offsetMinutes int, viewer Viewer,
) (*ComponentStatusDay, error) {
	loc := componentLocation(offsetMinutes)
	day, err := componentDay(date, loc)
	if err != nil {
		return nil, err
	}
	from := day.UTC()
	until := day.AddDate(0, 0, 1).UTC()

	serviceID, err := s.visibleServiceID(ctx, slug, viewer)
	if err != nil {
		return nil, err
	}

	type row struct {
		id   int64
		view ComponentView
	}
	rows, err := s.pool.Query(ctx, `
		select c.id, c.source_id, c.name, coalesce(c.group_name, ''), c.position,
		       c.hidden, coalesce(cc.url, '')
		from components c
		left join component_checks cc on cc.component_id = c.id
		where c.service_id = $1 and c.active
		  and ($2::boolean or not c.hidden)
		order by c.position, c.name`, serviceID, viewer.IsStaff)
	if err != nil {
		return nil, fmt.Errorf("read: component statuses %s: %w", slug, err)
	}
	var components []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.view.SourceID, &r.view.Name, &r.view.Group,
			&r.view.Position, &r.view.Hidden, &r.view.URL); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read: scan component status: %w", err)
		}
		components = append(components, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	eventRows, err := s.pool.Query(ctx, `
		select e.component_id, e.status, e.changed_at
		from status_events e
		where e.service_id = $1 and e.component_id is not null and e.changed_at < $2
		order by e.component_id, e.changed_at asc, e.id asc`, serviceID, until)
	if err != nil {
		return nil, fmt.Errorf("read: component statuses events %s: %w", slug, err)
	}
	type event struct {
		status string
		at     time.Time
	}
	eventsByComponent := map[int64][]event{}
	for eventRows.Next() {
		var componentID int64
		var e event
		if err := eventRows.Scan(&componentID, &e.status, &e.at); err != nil {
			eventRows.Close()
			return nil, fmt.Errorf("read: scan component status event: %w", err)
		}
		eventsByComponent[componentID] = append(eventsByComponent[componentID], e)
	}
	eventRows.Close()
	if err := eventRows.Err(); err != nil {
		return nil, err
	}

	out := ComponentStatusDay{Date: day.Format("2006-01-02"), Components: make([]ComponentView, 0, len(components))}
	for _, c := range components {
		status := ""
		var changedAt *time.Time
		for _, e := range eventsByComponent[c.id] {
			if e.at.Before(from) {
				status = e.status
				at := e.at
				changedAt = &at
				continue
			}
			if next := worstStatus(status, e.status); next != status {
				status = next
				at := e.at
				changedAt = &at
			}
		}
		c.view.Status = status
		if c.view.Status == "" {
			c.view.Status = "unknown"
		} else {
			c.view.ChangedAt = changedAt
		}
		out.Components = append(out.Components, c.view)
	}
	return &out, nil
}

func componentLocation(offsetMinutes int) *time.Location {
	if offsetMinutes < -720 {
		offsetMinutes = -720
	}
	if offsetMinutes > 840 {
		offsetMinutes = 840
	}
	return time.FixedZone("", offsetMinutes*60)
}

// componentDay is midnight of date in loc, or today there when date is empty.
func componentDay(date string, loc *time.Location) (time.Time, error) {
	if date != "" {
		day, err := time.ParseInLocation("2006-01-02", date, loc)
		if err != nil {
			return time.Time{}, fmt.Errorf("read: component day %q: %w", date, err)
		}
		return day, nil
	}
	now := time.Now().In(loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc), nil
}

// visibleServiceID applies the service visibility rule shared by the component
// reads: the public sees public published services, owners their own rows, and
// staff everything published.
func (s *Store) visibleServiceID(ctx context.Context, slug string, viewer Viewer) (int64, error) {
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
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("read: visible service %s: %w", slug, err)
	}
	return serviceID, nil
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
