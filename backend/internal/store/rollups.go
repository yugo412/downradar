package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"downradar.info/backend/internal/adapters"
)

const (
	statusHistoryMaxDays = 60
	rollupDaySeconds     = 86400
	// poll_runs are pruned after 30 days, so older days fall back to holding
	// the recorded state forward between events.
	rollupPollRetention = 30 * 24 * time.Hour
	// A gap up to twice the normal poll interval is treated as ordinary polling
	// jitter. The cap keeps long outages from being credited as observed time.
	rollupMaxGap = 30 * time.Minute
)

// StatusSeconds is how a day's tracked seconds divide by status. Untracked time
// is the rest of the day and is not a status.
type StatusSeconds struct {
	OK          int `json:"ok"`
	Degraded    int `json:"degraded"`
	Partial     int `json:"partial"`
	Major       int `json:"major"`
	Maintenance int `json:"maintenance"`
	Unknown     int `json:"unknown"`
}

// StatusHistoryDay is one UTC calendar day of observed status. Legacydays that
// have no rollup row yet fall back to the older worst-state value and are
// marked approximate.
type StatusHistoryDay struct {
	Date           string        `json:"date"`
	Seconds        StatusSeconds `json:"seconds"`
	TrackedSeconds int           `json:"trackedSeconds"`
	DaySeconds     int           `json:"daySeconds"`
	Complete       bool          `json:"complete"`
	Worst          string        `json:"worst"`
	Approximate    bool          `json:"approximate,omitempty"`
	// ComponentWeighted says the service day was averaged from its visible
	// component rollups rather than read from the service overall row.
	ComponentWeighted bool           `json:"componentWeighted,omitempty"`
	ComponentCounts   map[string]int `json:"componentCounts,omitempty"`
}

// StatusHistoryCoverage says how many of the days in the window carry observed
// history, and when the first of them started.
type StatusHistoryCoverage struct {
	TrackedDays  int    `json:"trackedDays"`
	TotalDays    int    `json:"totalDays"`
	FirstTracked string `json:"firstTracked"`
}

// StatusHistorySeries is one target's daily bars and coverage.
type StatusHistorySeries struct {
	Days     []StatusHistoryDay    `json:"days"`
	Coverage StatusHistoryCoverage `json:"coverage"`
}

// StatusHistoryComponent is one component's daily bars.
type StatusHistoryComponent struct {
	SourceID string                `json:"sourceId"`
	Name     string                `json:"name"`
	Group    string                `json:"group,omitempty"`
	Days     []StatusHistoryDay    `json:"days"`
	Coverage StatusHistoryCoverage `json:"coverage"`
}

// StatusHistory is the detail page's observed status history for a service and
// its visible components, in UTC days, oldest first.
type StatusHistory struct {
	Slug       string                   `json:"slug"`
	Days       int                      `json:"days"`
	Timezone   string                   `json:"timezone"`
	Today      string                   `json:"today"`
	Service    StatusHistorySeries      `json:"service"`
	Components []StatusHistoryComponent `json:"components"`
	// Public says the service row is publicly visible, which decides whether
	// the answer may be cached by a shared cache.
	Public bool `json:"-"`
}

type rollupEvent struct {
	status string
	at     time.Time
}

type rollupSegment struct {
	start  time.Time
	end    time.Time
	status string
}

type rollupInterval struct {
	start time.Time
	end   time.Time
}

type rollupTotals struct {
	ok          int
	degraded    int
	partial     int
	major       int
	maintenance int
	unknown     int
	tracked     int
}

func (t *rollupTotals) add(status string, seconds int) {
	if seconds <= 0 {
		return
	}
	switch status {
	case "ok":
		t.ok += seconds
	case "degraded":
		t.degraded += seconds
	case "partial":
		t.partial += seconds
	case "major":
		t.major += seconds
	case "maintenance":
		t.maintenance += seconds
	default:
		t.unknown += seconds
	}
	t.tracked += seconds
}

func (t rollupTotals) seconds() StatusSeconds {
	return StatusSeconds{
		OK:          t.ok,
		Degraded:    t.degraded,
		Partial:     t.partial,
		Major:       t.major,
		Maintenance: t.maintenance,
		Unknown:     t.unknown,
	}
}

func rollupDayStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

func rollupDate(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}

func normalizeRollupStatus(status string) string {
	switch status {
	case "ok", "degraded", "partial", "major", "maintenance", "unknown":
		return status
	default:
		return "unknown"
	}
}

func rollupWorst(sec StatusSeconds) string {
	worst := ""
	for _, candidate := range []struct {
		status  string
		seconds int
	}{
		{"ok", sec.OK},
		{"maintenance", sec.Maintenance},
		{"unknown", sec.Unknown},
		{"degraded", sec.Degraded},
		{"partial", sec.Partial},
		{"major", sec.Major},
	} {
		if candidate.seconds <= 0 {
			continue
		}
		if worst == "" || adapters.Health(candidate.status).Severity() > adapters.Health(worst).Severity() {
			worst = candidate.status
		}
	}
	return worst
}

func addStatusSeconds(a, b StatusSeconds) StatusSeconds {
	return StatusSeconds{
		OK:          a.OK + b.OK,
		Degraded:    a.Degraded + b.Degraded,
		Partial:     a.Partial + b.Partial,
		Major:       a.Major + b.Major,
		Maintenance: a.Maintenance + b.Maintenance,
		Unknown:     a.Unknown + b.Unknown,
	}
}

func divideStatusSeconds(a StatusSeconds, n int) StatusSeconds {
	if n <= 0 {
		return StatusSeconds{}
	}
	return StatusSeconds{
		OK:          a.OK / n,
		Degraded:    a.Degraded / n,
		Partial:     a.Partial / n,
		Major:       a.Major / n,
		Maintenance: a.Maintenance / n,
		Unknown:     a.Unknown / n,
	}
}

func rollupTolerance(pollSeconds int) time.Duration {
	if pollSeconds <= 0 {
		pollSeconds = 900
	}
	interval := time.Duration(pollSeconds) * time.Second
	tolerance := 2 * interval
	if tolerance > rollupMaxGap {
		tolerance = rollupMaxGap
	}
	// A monitor may legitimately check less often than the 30 minute cap.
	if tolerance < interval {
		tolerance = interval
	}
	return tolerance
}

// rollupSegments builds the status timeline for one day. The state in effect at
// the day boundary is carried in from the last event before it; before the
// first recorded state there is no segment.
func rollupSegments(dayStart, effectiveEnd time.Time, prior string, events []rollupEvent) []rollupSegment {
	ordered := append([]rollupEvent(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].at.Before(ordered[j].at)
	})

	current := ""
	if prior != "" {
		current = normalizeRollupStatus(prior)
	}
	start := dayStart
	if current == "" {
		start = time.Time{}
	}

	var segments []rollupSegment
	for _, event := range ordered {
		at := event.at.UTC()
		if !at.Before(effectiveEnd) {
			break
		}
		if at.Before(dayStart) {
			current = normalizeRollupStatus(event.status)
			if start.IsZero() {
				start = dayStart
			}
			continue
		}
		if current == "" {
			current = normalizeRollupStatus(event.status)
			start = at
			continue
		}
		if start.Before(at) {
			segments = append(segments, rollupSegment{start: start, end: at, status: current})
		}
		current = normalizeRollupStatus(event.status)
		start = at
	}
	if current != "" && start.Before(effectiveEnd) {
		segments = append(segments, rollupSegment{start: start, end: effectiveEnd, status: current})
	}
	return segments
}

// rollupCoverage turns successful poll times into coverage intervals. Each poll
// supports the held state until the next poll, capped at the gap tolerance and
// at the end of the observed part of the day.
func rollupCoverage(dayStart, effectiveEnd time.Time, polls []time.Time, tolerance time.Duration) []rollupInterval {
	if tolerance <= 0 || len(polls) == 0 {
		return nil
	}
	times := make([]time.Time, 0, len(polls))
	for _, poll := range polls {
		utc := poll.UTC()
		if utc.Before(effectiveEnd) {
			times = append(times, utc)
		}
	}
	if len(times) == 0 {
		return nil
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })

	var out []rollupInterval
	for i, poll := range times {
		start := poll
		if start.Before(dayStart) {
			start = dayStart
		}
		end := poll.Add(tolerance)
		if i+1 < len(times) && times[i+1].Before(end) {
			end = times[i+1]
		}
		if end.After(effectiveEnd) {
			end = effectiveEnd
		}
		if !end.After(start) {
			continue
		}
		if len(out) > 0 && !start.After(out[len(out)-1].end) {
			if end.After(out[len(out)-1].end) {
				out[len(out)-1].end = end
			}
			continue
		}
		out = append(out, rollupInterval{start: start, end: end})
	}
	return out
}

// computeRollupDay is the deterministic day computation used by the writer and
// its tests. When usePolls is false (days older than poll_runs retention) the
// held state is credited across the day as a documented approximation.
func computeRollupDay(
	dayStart, now time.Time, prior string, events []rollupEvent, polls []time.Time,
	usePolls bool, tolerance time.Duration,
) rollupTotals {
	var totals rollupTotals
	dayStart = rollupDayStart(dayStart)
	dayEnd := dayStart.Add(24 * time.Hour)
	today := rollupDayStart(now)
	if dayStart.After(today) {
		return totals
	}
	effectiveEnd := dayEnd
	if dayStart.Equal(today) && now.UTC().Before(effectiveEnd) {
		effectiveEnd = now.UTC()
	}
	if !effectiveEnd.After(dayStart) {
		return totals
	}

	segments := rollupSegments(dayStart, effectiveEnd, prior, events)
	if len(segments) == 0 {
		return totals
	}
	if !usePolls {
		for _, segment := range segments {
			totals.add(segment.status, int(segment.end.Sub(segment.start)/time.Second))
		}
		return totals
	}

	coverage := rollupCoverage(dayStart, effectiveEnd, polls, tolerance)
	if len(coverage) == 0 {
		return totals
	}
	for i, j := 0, 0; i < len(segments) && j < len(coverage); {
		segment, interval := segments[i], coverage[j]
		start := segment.start
		if interval.start.After(start) {
			start = interval.start
		}
		end := segment.end
		if interval.end.Before(end) {
			end = interval.end
		}
		if end.After(start) {
			totals.add(segment.status, int(end.Sub(start)/time.Second))
		}
		if !segment.end.After(interval.end) {
			i++
		} else {
			j++
		}
	}
	return totals
}

type rollupTargetData struct {
	componentID *int64
	prior       string
	events      []rollupEvent
	polls       []time.Time
}

type rollupDayResult struct {
	day    time.Time
	totals rollupTotals
}

func computeRollupTargetDays(target rollupTargetData, from, to, now time.Time, tolerance time.Duration) []rollupDayResult {
	events := append([]rollupEvent(nil), target.events...)
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].at.Before(events[j].at)
	})
	prior := target.prior
	index := 0
	var out []rollupDayResult
	for dayStart := from; dayStart.Before(to); dayStart = dayStart.Add(24 * time.Hour) {
		for index < len(events) && events[index].at.Before(dayStart) {
			prior = events[index].status
			index++
		}
		dayEnd := dayStart.Add(24 * time.Hour)
		next := index
		for next < len(events) && events[next].at.Before(dayEnd) {
			next++
		}
		dayEvents := events[index:next]

		lower := dayStart.Add(-tolerance)
		pollStart := sort.Search(len(target.polls), func(i int) bool {
			return !target.polls[i].Before(lower)
		})
		pollEnd := sort.Search(len(target.polls), func(i int) bool {
			return !target.polls[i].Before(dayEnd)
		})
		var dayPolls []time.Time
		if pollEnd > pollStart {
			dayPolls = target.polls[pollStart:pollEnd]
		}
		usePolls := len(dayPolls) > 0 || dayEnd.After(now.Add(-rollupPollRetention))
		totals := computeRollupDay(dayStart, now, prior, dayEvents, dayPolls, usePolls, tolerance)
		out = append(out, rollupDayResult{day: dayStart, totals: totals})
		if len(dayEvents) > 0 {
			prior = dayEvents[len(dayEvents)-1].status
		}
		index = next
	}
	return out
}

func loadRollupPolls(ctx context.Context, tx pgx.Tx, serviceID int64, kind string, componentID *int64, from, to time.Time) ([]time.Time, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if kind == ServiceKindMonitor {
		if componentID == nil {
			rows, err = tx.Query(ctx, `
				select distinct created_at
				from poll_runs
				where service_id = $1 and component_id is not null
				  and created_at >= $2 and created_at < $3
				order by created_at`, serviceID, from, to)
		} else {
			rows, err = tx.Query(ctx, `
				select created_at
				from poll_runs
				where service_id = $1 and component_id = $4
				  and created_at >= $2 and created_at < $3
				order by created_at, id`, serviceID, from, to, *componentID)
		}
	} else {
		rows, err = tx.Query(ctx, `
			select created_at
			from poll_runs
			where service_id = $1 and ok and component_id is null
			  and created_at >= $2 and created_at < $3
			order by created_at, id`, serviceID, from, to)
	}
	if err != nil {
		return nil, fmt.Errorf("rollup: read poll runs: %w", err)
	}
	defer rows.Close()

	var out []time.Time
	for rows.Next() {
		var at time.Time
		if err := rows.Scan(&at); err != nil {
			return nil, fmt.Errorf("rollup: scan poll run: %w", err)
		}
		out = append(out, at.UTC())
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func upsertDailyRollup(ctx context.Context, tx pgx.Tx, serviceID int64, componentID *int64, day time.Time, totals rollupTotals) error {
	sec := totals.seconds()
	if componentID == nil {
		_, err := tx.Exec(ctx, `
			insert into daily_rollups
				(service_id, component_id, day, ok_seconds, degraded_seconds, partial_seconds,
				 major_seconds, maintenance_seconds, unknown_seconds, tracked_seconds, incident_count, updated_at)
			values ($1, null, $2::date, $3, $4, $5, $6, $7, $8, $9, 0, now())
			on conflict (service_id, day) where component_id is null do update set
				ok_seconds = excluded.ok_seconds,
				degraded_seconds = excluded.degraded_seconds,
				partial_seconds = excluded.partial_seconds,
				major_seconds = excluded.major_seconds,
				maintenance_seconds = excluded.maintenance_seconds,
				unknown_seconds = excluded.unknown_seconds,
				tracked_seconds = excluded.tracked_seconds,
				updated_at = now()`,
			serviceID, rollupDate(day), sec.OK, sec.Degraded, sec.Partial,
			sec.Major, sec.Maintenance, sec.Unknown, totals.tracked)
		if err != nil {
			return fmt.Errorf("rollup: upsert service day: %w", err)
		}
		return nil
	}

	_, err := tx.Exec(ctx, `
		insert into daily_rollups
			(service_id, component_id, day, ok_seconds, degraded_seconds, partial_seconds,
			 major_seconds, maintenance_seconds, unknown_seconds, tracked_seconds, incident_count, updated_at)
		values ($1, $2, $3::date, $4, $5, $6, $7, $8, $9, $10, 0, now())
		on conflict (component_id, day) where component_id is not null do update set
			service_id = excluded.service_id,
			ok_seconds = excluded.ok_seconds,
			degraded_seconds = excluded.degraded_seconds,
			partial_seconds = excluded.partial_seconds,
			major_seconds = excluded.major_seconds,
			maintenance_seconds = excluded.maintenance_seconds,
			unknown_seconds = excluded.unknown_seconds,
			tracked_seconds = excluded.tracked_seconds,
			updated_at = now()`,
		serviceID, *componentID, rollupDate(day), sec.OK, sec.Degraded, sec.Partial,
		sec.Major, sec.Maintenance, sec.Unknown, totals.tracked)
	if err != nil {
		return fmt.Errorf("rollup: upsert component day: %w", err)
	}
	return nil
}

// computeAndStoreRollups recomputes the range [from, to) for the service and
// its active components and writes the rows. When skipExisting is set only
// missing days are written, which keeps the startup backfill cheap.
func (s *Store) computeAndStoreRollups(
	ctx context.Context, tx pgx.Tx, serviceID int64, from, to, now time.Time, skipExisting bool,
) (int, error) {
	from = rollupDayStart(from)
	to = rollupDayStart(to)
	now = now.UTC()
	if !from.Before(to) {
		return 0, nil
	}

	var kind string
	var pollSeconds int
	err := tx.QueryRow(ctx, `
		select kind, poll_interval_seconds from services where id = $1`, serviceID,
	).Scan(&kind, &pollSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("rollup: read service: %w", err)
	}
	tolerance := rollupTolerance(pollSeconds)

	componentRows, err := tx.Query(ctx, `
		select id from components where service_id = $1 and active order by id`, serviceID)
	if err != nil {
		return 0, fmt.Errorf("rollup: read components: %w", err)
	}
	var componentIDs []int64
	for componentRows.Next() {
		var id int64
		if err := componentRows.Scan(&id); err != nil {
			componentRows.Close()
			return 0, fmt.Errorf("rollup: scan component id: %w", err)
		}
		componentIDs = append(componentIDs, id)
	}
	componentRows.Close()
	if err := componentRows.Err(); err != nil {
		return 0, err
	}

	var targets []rollupTargetData

	// Service overall target (component_id is null).
	var prior string
	err = tx.QueryRow(ctx, `
		select status from status_events
		where service_id = $1 and component_id is null and changed_at < $2
		order by changed_at desc, id desc limit 1`, serviceID, from,
	).Scan(&prior)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("rollup: read service prior state: %w", err)
	}
	servicePolls, err := loadRollupPolls(ctx, tx, serviceID, kind, nil, from.Add(-tolerance), to)
	if err != nil {
		return 0, err
	}
	serviceTarget := rollupTargetData{prior: prior, polls: servicePolls}
	eventRows, err := tx.Query(ctx, `
		select status, changed_at from status_events
		where service_id = $1 and component_id is null
		  and changed_at >= $2 and changed_at < $3
		order by changed_at asc, id asc`, serviceID, from, to)
	if err != nil {
		return 0, fmt.Errorf("rollup: read service events: %w", err)
	}
	for eventRows.Next() {
		var e rollupEvent
		if err := eventRows.Scan(&e.status, &e.at); err != nil {
			eventRows.Close()
			return 0, fmt.Errorf("rollup: scan service event: %w", err)
		}
		serviceTarget.events = append(serviceTarget.events, e)
	}
	eventRows.Close()
	if err := eventRows.Err(); err != nil {
		return 0, err
	}
	targets = append(targets, serviceTarget)

	// Component targets.
	if len(componentIDs) > 0 {
		priorByComponent := make(map[int64]string, len(componentIDs))
		priorRows, err := tx.Query(ctx, `
			select distinct on (component_id) component_id, status
			from status_events
			where service_id = $1 and component_id = any($2::bigint[]) and changed_at < $3
			order by component_id, changed_at desc, id desc`, serviceID, componentIDs, from)
		if err != nil {
			return 0, fmt.Errorf("rollup: read component prior states: %w", err)
		}
		for priorRows.Next() {
			var id int64
			var status string
			if err := priorRows.Scan(&id, &status); err != nil {
				priorRows.Close()
				return 0, fmt.Errorf("rollup: scan component prior state: %w", err)
			}
			priorByComponent[id] = status
		}
		priorRows.Close()
		if err := priorRows.Err(); err != nil {
			return 0, err
		}

		eventsByComponent := make(map[int64][]rollupEvent, len(componentIDs))
		compEventRows, err := tx.Query(ctx, `
			select component_id, status, changed_at from status_events
			where service_id = $1 and component_id = any($2::bigint[])
			  and changed_at >= $3 and changed_at < $4
			order by component_id, changed_at asc, id asc`, serviceID, componentIDs, from, to)
		if err != nil {
			return 0, fmt.Errorf("rollup: read component events: %w", err)
		}
		for compEventRows.Next() {
			var id int64
			var e rollupEvent
			if err := compEventRows.Scan(&id, &e.status, &e.at); err != nil {
				compEventRows.Close()
				return 0, fmt.Errorf("rollup: scan component event: %w", err)
			}
			eventsByComponent[id] = append(eventsByComponent[id], e)
		}
		compEventRows.Close()
		if err := compEventRows.Err(); err != nil {
			return 0, err
		}

		for _, id := range componentIDs {
			compID := id
			var polls []time.Time
			if kind == ServiceKindMonitor {
				polls, err = loadRollupPolls(ctx, tx, serviceID, kind, &compID, from.Add(-tolerance), to)
				if err != nil {
					return 0, err
				}
			} else {
				polls = servicePolls
			}
			targets = append(targets, rollupTargetData{
				componentID: &compID,
				prior:       priorByComponent[id],
				events:      eventsByComponent[id],
				polls:       polls,
			})
		}
	}

	existing := map[string]bool{}
	if skipExisting {
		existingRows, err := tx.Query(ctx, `
			select component_id, day from daily_rollups
			where service_id = $1 and day >= $2::date and day < $3::date`, serviceID, rollupDate(from), rollupDate(to))
		if err != nil {
			return 0, fmt.Errorf("rollup: read existing days: %w", err)
		}
		for existingRows.Next() {
			var componentID *int64
			var day time.Time
			if err := existingRows.Scan(&componentID, &day); err != nil {
				existingRows.Close()
				return 0, fmt.Errorf("rollup: scan existing day: %w", err)
			}
			key := "0:" + rollupDate(day)
			if componentID != nil {
				key = fmt.Sprintf("%d:%s", *componentID, rollupDate(day))
			}
			existing[key] = true
		}
		existingRows.Close()
		if err := existingRows.Err(); err != nil {
			return 0, err
		}
	}

	written := 0
	for _, target := range targets {
		results := computeRollupTargetDays(target, from, to, now, tolerance)
		for _, result := range results {
			key := "0:" + rollupDate(result.day)
			if target.componentID != nil {
				key = fmt.Sprintf("%d:%s", *target.componentID, rollupDate(result.day))
			}
			if skipExisting && existing[key] {
				continue
			}
			if err := upsertDailyRollup(ctx, tx, serviceID, target.componentID, result.day, result.totals); err != nil {
				return written, err
			}
			written++
		}
	}
	return written, nil
}

func (s *Store) rollupAfterPoll(ctx context.Context, tx pgx.Tx, serviceID int64, pollTime time.Time) error {
	day := rollupDayStart(pollTime)
	var exists bool
	if err := tx.QueryRow(ctx, `
		select exists (
			select 1 from daily_rollups
			where service_id = $1 and component_id is null and day = $2::date
		)`, serviceID, rollupDate(day)).Scan(&exists); err != nil {
		return fmt.Errorf("rollup: check current day: %w", err)
	}
	from := day
	if !exists {
		// First poll of the new UTC day closes yesterday before updating today.
		from = day.AddDate(0, 0, -1)
	}
	now := time.Now().UTC()
	if pollTime.UTC().After(now) {
		now = pollTime.UTC()
	}
	_, err := s.computeAndStoreRollups(ctx, tx, serviceID, from, day.AddDate(0, 0, 1), now, false)
	return err
}

// BackfillStatusRollups recomputes missing daily rollups for up to sixty days
// from the recorded status events, for every active service and its active
// components. It is safe to call on every startup: existing days are skipped.
func (s *Store) BackfillStatusRollups(ctx context.Context, days int, now time.Time) error {
	if days <= 0 {
		days = statusHistoryMaxDays
	}
	if days > statusHistoryMaxDays {
		days = statusHistoryMaxDays
	}
	now = now.UTC()
	today := rollupDayStart(now)
	from := today.AddDate(0, 0, -(days - 1))
	to := today.AddDate(0, 0, 1)

	rows, err := s.pool.Query(ctx, `select id from services where active order by id`)
	if err != nil {
		return fmt.Errorf("rollup: list services for backfill: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("rollup: scan backfill service: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, id := range ids {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("rollup: begin backfill: %w", err)
		}
		if _, err := s.computeAndStoreRollups(ctx, tx, id, from, to, now, true); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("rollup: backfill service %d: %w", id, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("rollup: commit backfill: %w", err)
		}
	}
	return nil
}

// CloseStatusRollups finalizes the previous UTC day for active services and
// refreshes today's partial row while recent successful polling still supports
// more coverage. It is idempotent and runs beside the poll-triggered writer.
// It returns the public slugs that were refreshed so the live feed can signal
// open pages without naming a private service.
func (s *Store) CloseStatusRollups(ctx context.Context, now time.Time) ([]string, error) {
	now = now.UTC()
	today := rollupDayStart(now)
	yesterday := today.AddDate(0, 0, -1)

	rows, err := s.pool.Query(ctx, `
		select s.id, s.kind, s.poll_interval_seconds, s.slug, s.status, s.visibility,
		       (select updated_at from daily_rollups
		        where service_id = s.id and component_id is null and day = $1::date) as y_upd,
		       (select updated_at from daily_rollups
		        where service_id = s.id and component_id is null and day = $2::date) as t_upd,
		       (select max(r.created_at) from poll_runs r
		        where r.service_id = s.id
		          and ((s.kind = 'monitor' and r.component_id is not null)
		            or (s.kind <> 'monitor' and r.ok and r.component_id is null))) as last_poll
		from services s
		where s.active
		order by s.id`, rollupDate(yesterday), rollupDate(today))
	if err != nil {
		return nil, fmt.Errorf("rollup: list services for closer: %w", err)
	}
	type closeRow struct {
		id          int64
		kind        string
		pollSeconds int
		slug        string
		status      string
		visibility  string
		yUpdated    *time.Time
		tUpdated    *time.Time
		lastPoll    *time.Time
	}
	var pending []closeRow
	for rows.Next() {
		var row closeRow
		if err := rows.Scan(&row.id, &row.kind, &row.pollSeconds,
			&row.slug, &row.status, &row.visibility,
			&row.yUpdated, &row.tUpdated, &row.lastPoll); err != nil {
			rows.Close()
			return nil, fmt.Errorf("rollup: scan closer row: %w", err)
		}
		pending = append(pending, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var publicSlugs []string
	for _, row := range pending {
		tolerance := rollupTolerance(row.pollSeconds)
		finalizeYesterday := row.yUpdated == nil || row.yUpdated.Before(today)
		refreshToday := row.tUpdated == nil
		if row.lastPoll != nil {
			capTime := row.lastPoll.Add(tolerance)
			if capTime.After(now) {
				capTime = now
			}
			if capTime.After(today) && (row.tUpdated == nil || row.tUpdated.Before(capTime)) {
				refreshToday = true
			}
		}
		if !finalizeYesterday && !refreshToday {
			continue
		}
		from, to := today, today.AddDate(0, 0, 1)
		if finalizeYesterday {
			from = yesterday
			if !refreshToday {
				to = today
			}
		}
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return publicSlugs, fmt.Errorf("rollup: begin closer: %w", err)
		}
		if _, err := s.computeAndStoreRollups(ctx, tx, row.id, from, to, now, false); err != nil {
			_ = tx.Rollback(ctx)
			return publicSlugs, fmt.Errorf("rollup: close service %d: %w", row.id, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return publicSlugs, fmt.Errorf("rollup: commit closer: %w", err)
		}
		if row.status == string(StatusPublished) && row.visibility == VisibilityPublic {
			publicSlugs = append(publicSlugs, row.slug)
		}
	}
	return publicSlugs, nil
}

type rollupRow struct {
	seconds StatusSeconds
	tracked int
}

// StatusHistory reads the UTC daily status history for a service and its visible
// components. Existing rollup rows win; days without one fall back to the legacy
// worst-state day until the backfill has filled them.
func (s *Store) StatusHistory(
	ctx context.Context, slug string, viewer Viewer, days int, endDate string,
) (*StatusHistory, error) {
	return s.statusHistoryAt(ctx, slug, viewer, days, endDate, time.Now().UTC())
}

// StatusHistoryFiltered limits the component series to the requested source ids
// while the service series still covers every visible component. A nil slice
// keeps the original behaviour and includes every visible component; a non-nil
// slice with no ids returns the service series only.
func (s *Store) StatusHistoryFiltered(
	ctx context.Context, slug string, viewer Viewer, days int, endDate string, sourceIDs []string,
) (*StatusHistory, error) {
	return s.statusHistoryFor(ctx, slug, viewer, days, endDate, sourceIDs, time.Now().UTC())
}

func (s *Store) statusHistoryAt(
	ctx context.Context, slug string, viewer Viewer, days int, endDate string, now time.Time,
) (*StatusHistory, error) {
	return s.statusHistoryFor(ctx, slug, viewer, days, endDate, nil, now)
}

func (s *Store) statusHistoryFor(
	ctx context.Context, slug string, viewer Viewer, days int, endDate string, sourceIDs []string, now time.Time,
) (*StatusHistory, error) {
	if days < 1 {
		days = 1
	}
	if days > statusHistoryMaxDays {
		days = statusHistoryMaxDays
	}
	now = now.UTC()
	today := rollupDayStart(now)

	var serviceID int64
	var visibility string
	err := s.pool.QueryRow(ctx, `
		select s.id, s.visibility
		from services s
		where s.slug = $1 and s.active and s.status = 'published'
		  and (s.visibility = 'public'
		       or ($2::bigint > 0 and s.owner_id = $2)
		       or $3::boolean)`,
		slug, viewer.UserID, viewer.IsStaff,
	).Scan(&serviceID, &visibility)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read: status history service %s: %w", slug, err)
	}

	windowEnd := today
	if endDate != "" {
		parsed, err := time.Parse("2006-01-02", endDate)
		if err != nil {
			return nil, fmt.Errorf("read: status history end %q: %w", endDate, err)
		}
		windowEnd = parsed.UTC()
	}
	from := windowEnd.AddDate(0, 0, -(days - 1))
	until := windowEnd.AddDate(0, 0, 1)

	type componentRow struct {
		id       int64
		sourceID string
		name     string
		group    string
	}
	requested := map[string]bool{}
	if sourceIDs != nil {
		for _, id := range sourceIDs {
			id = strings.TrimSpace(id)
			if id != "" {
				requested[id] = true
			}
		}
	}
	componentRows, err := s.pool.Query(ctx, `
		select c.id, c.source_id, c.name, coalesce(c.group_name, ''), c.hidden
		from components c
		where c.service_id = $1 and c.active
		order by c.position, c.name`, serviceID)
	if err != nil {
		return nil, fmt.Errorf("read: status history components %s: %w", slug, err)
	}
	allComponents := make([]componentRow, 0)
	components := make([]componentRow, 0)
	for componentRows.Next() {
		var c componentRow
		var hidden bool
		if err := componentRows.Scan(&c.id, &c.sourceID, &c.name, &c.group, &hidden); err != nil {
			componentRows.Close()
			return nil, fmt.Errorf("read: scan status history component: %w", err)
		}
		if hidden && !viewer.IsStaff {
			continue
		}
		allComponents = append(allComponents, c)
		if sourceIDs == nil || requested[c.sourceID] {
			components = append(components, c)
		}
	}
	componentRows.Close()
	if err := componentRows.Err(); err != nil {
		return nil, err
	}

	rollups := map[string]rollupRow{}
	rollupRows, err := s.pool.Query(ctx, `
		select component_id, day, ok_seconds, degraded_seconds, partial_seconds,
		       major_seconds, maintenance_seconds, unknown_seconds, tracked_seconds
		from daily_rollups
		where service_id = $1 and day >= $2::date and day <= $3::date`,
		serviceID, rollupDate(from), rollupDate(windowEnd))
	if err != nil {
		return nil, fmt.Errorf("read: status history rollups %s: %w", slug, err)
	}
	for rollupRows.Next() {
		var componentID *int64
		var day time.Time
		var step StatusSeconds
		var tracked int
		if err := rollupRows.Scan(&componentID, &day, &step.OK, &step.Degraded, &step.Partial,
			&step.Major, &step.Maintenance, &step.Unknown, &tracked); err != nil {
			rollupRows.Close()
			return nil, fmt.Errorf("read: scan status history rollup: %w", err)
		}
		key := "0:" + rollupDate(day)
		if componentID != nil {
			key = fmt.Sprintf("%d:%s", *componentID, rollupDate(day))
		}
		rollups[key] = rollupRow{seconds: step, tracked: tracked}
	}
	rollupRows.Close()
	if err := rollupRows.Err(); err != nil {
		return nil, err
	}

	// Only days without a rollup row need the legacy worst-state fallback.
	serviceLegacy := make([]string, days)
	componentLegacy := map[int64][]string{}
	missingAny := false
	for i := 0; i < days && !missingAny; i++ {
		date := rollupDate(from.AddDate(0, 0, i))
		if _, ok := rollups["0:"+date]; !ok {
			missingAny = true
			break
		}
		for _, c := range allComponents {
			if _, ok := rollups[fmt.Sprintf("%d:%s", c.id, date)]; !ok {
				missingAny = true
				break
			}
		}
	}
	if missingAny {
		legacyService, err := s.legacyWorstDays(ctx, serviceID, nil, from, days, until)
		if err != nil {
			return nil, err
		}
		serviceLegacy = legacyService
		ids := make([]int64, 0, len(components))
		for _, c := range components {
			ids = append(ids, c.id)
		}
		batched, err := s.legacyWorstForComponents(ctx, serviceID, ids, from, days, until)
		if err != nil {
			return nil, err
		}
		componentLegacy = batched
	}

	buildSeries := func(componentID *int64, legacy []string) StatusHistorySeries {
		series := StatusHistorySeries{Days: make([]StatusHistoryDay, 0, days)}
		trackedDays := 0
		firstTracked := ""
		for i := 0; i < days; i++ {
			dayStart := from.AddDate(0, 0, i)
			date := rollupDate(dayStart)
			day := StatusHistoryDay{
				Date:       date,
				DaySeconds: rollupDaySeconds,
				Complete:   dayStart.Before(today),
			}
			key := "0:" + date
			if componentID != nil {
				key = fmt.Sprintf("%d:%s", *componentID, date)
			}
			weighted := false
			if componentID == nil && len(allComponents) > 0 {
				var sum StatusSeconds
				sumTracked := 0
				rowsFound := 0
				counts := map[string]int{}
				for _, c := range allComponents {
					row, ok := rollups[fmt.Sprintf("%d:%s", c.id, date)]
					if !ok {
						continue
					}
					rowsFound++
					sum = addStatusSeconds(sum, row.seconds)
					sumTracked += row.tracked
					if row.tracked > 0 {
						if worst := rollupWorst(row.seconds); worst != "" {
							counts[worst]++
						}
					}
				}
				if rowsFound > 0 {
					n := len(allComponents)
					day.Seconds = divideStatusSeconds(sum, n)
					day.TrackedSeconds = sumTracked / n
					day.Worst = rollupWorst(day.Seconds)
					day.ComponentWeighted = true
					if len(counts) > 0 {
						day.ComponentCounts = counts
					}
					weighted = true
				}
			}
			if !weighted {
				if row, ok := rollups[key]; ok {
					day.Seconds = row.seconds
					day.TrackedSeconds = row.tracked
					day.Worst = rollupWorst(row.seconds)
				} else if i < len(legacy) && legacy[i] != "" {
					day.Worst = legacy[i]
					day.Approximate = true
				}
			}
			if day.TrackedSeconds > 0 || (day.Approximate && day.Worst != "") {
				trackedDays++
				if firstTracked == "" {
					firstTracked = date
				}
			}
			series.Days = append(series.Days, day)
		}
		series.Coverage = StatusHistoryCoverage{
			TrackedDays:  trackedDays,
			TotalDays:    days,
			FirstTracked: firstTracked,
		}
		return series
	}

	out := &StatusHistory{
		Slug:       slug,
		Days:       days,
		Timezone:   "UTC",
		Today:      rollupDate(today),
		Service:    buildSeries(nil, serviceLegacy),
		Components: make([]StatusHistoryComponent, 0, len(components)),
		Public:     visibility == "public",
	}
	for _, c := range components {
		id := c.id
		series := buildSeries(&id, componentLegacy[id])
		out.Components = append(out.Components, StatusHistoryComponent{
			SourceID: c.sourceID,
			Name:     c.name,
			Group:    c.group,
			Days:     series.Days,
			Coverage: series.Coverage,
		})
	}
	return out, nil
}

func (s *Store) legacyWorstDays(ctx context.Context, serviceID int64, componentID *int64, from time.Time, days int, until time.Time) ([]string, error) {
	return s.legacyWorstForTarget(ctx, serviceID, componentID, from, days, until)
}

func (s *Store) legacyWorstComponentDays(ctx context.Context, serviceID, componentID int64, from time.Time, days int, until time.Time) ([]string, error) {
	return s.legacyWorstForTarget(ctx, serviceID, &componentID, from, days, until)
}

// legacyWorstForComponents reads the legacy fallback for many components with
// two queries instead of one pair per component, which keeps a large status
// page from turning a history read into hundreds of round trips.
func (s *Store) legacyWorstForComponents(
	ctx context.Context, serviceID int64, ids []int64, from time.Time, days int, until time.Time,
) (map[int64][]string, error) {
	out := make(map[int64][]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	prior := make(map[int64]string, len(ids))
	priorRows, err := s.pool.Query(ctx, `
		select distinct on (component_id) component_id, status
		from status_events
		where service_id = $1 and component_id = any($2::bigint[]) and changed_at < $3
		order by component_id, changed_at desc, id desc`, serviceID, ids, from)
	if err != nil {
		return nil, fmt.Errorf("read: legacy history prior states: %w", err)
	}
	for priorRows.Next() {
		var id int64
		var status string
		if err := priorRows.Scan(&id, &status); err != nil {
			priorRows.Close()
			return nil, fmt.Errorf("read: scan legacy history prior state: %w", err)
		}
		prior[id] = status
	}
	priorRows.Close()
	if err := priorRows.Err(); err != nil {
		return nil, err
	}

	eventsByComponent := make(map[int64][]historyEvent, len(ids))
	eventRows, err := s.pool.Query(ctx, `
		select component_id, status, changed_at
		from status_events
		where service_id = $1 and component_id = any($2::bigint[])
		  and changed_at >= $3 and changed_at < $4
		order by component_id, changed_at asc, id asc`, serviceID, ids, from, until)
	if err != nil {
		return nil, fmt.Errorf("read: legacy history events: %w", err)
	}
	for eventRows.Next() {
		var id int64
		var e historyEvent
		if err := eventRows.Scan(&id, &e.Status, &e.At); err != nil {
			eventRows.Close()
			return nil, fmt.Errorf("read: scan legacy history event: %w", err)
		}
		eventsByComponent[id] = append(eventsByComponent[id], e)
	}
	eventRows.Close()
	if err := eventRows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		history := historyDays(from, days, prior[id], eventsByComponent[id])
		legacy := make([]string, len(history))
		for i, day := range history {
			legacy[i] = day.Status
		}
		out[id] = legacy
	}
	return out, nil
}

func (s *Store) legacyWorstForTarget(ctx context.Context, serviceID int64, componentID *int64, from time.Time, days int, until time.Time) ([]string, error) {
	var prior string
	var err error
	if componentID == nil {
		err = s.pool.QueryRow(ctx, `
			select status from status_events
			where service_id = $1 and component_id is null and changed_at < $2
			order by changed_at desc, id desc limit 1`, serviceID, from).Scan(&prior)
	} else {
		err = s.pool.QueryRow(ctx, `
			select status from status_events
			where service_id = $1 and component_id = $3 and changed_at < $2
			order by changed_at desc, id desc limit 1`, serviceID, from, *componentID).Scan(&prior)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read: legacy history prior state: %w", err)
	}

	var rows pgx.Rows
	if componentID == nil {
		rows, err = s.pool.Query(ctx, `
			select status, changed_at from status_events
			where service_id = $1 and component_id is null
			  and changed_at >= $2 and changed_at < $3
			order by changed_at asc, id asc`, serviceID, from, until)
	} else {
		rows, err = s.pool.Query(ctx, `
			select status, changed_at from status_events
			where service_id = $1 and component_id = $4
			  and changed_at >= $2 and changed_at < $3
			order by changed_at asc, id asc`, serviceID, from, until, *componentID)
	}
	if err != nil {
		return nil, fmt.Errorf("read: legacy history events: %w", err)
	}
	var events []historyEvent
	for rows.Next() {
		var e historyEvent
		if err := rows.Scan(&e.Status, &e.At); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read: scan legacy history event: %w", err)
		}
		events = append(events, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	legacy := historyDays(from, days, prior, events)
	out := make([]string, len(legacy))
	for i, day := range legacy {
		out[i] = day.Status
	}
	return out, nil
}
