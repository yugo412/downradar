package store

import (
	"context"
	"fmt"
	"time"
)

// PollRunView is one attempt at fetching a vendor's page, whether it worked or
// not. That is what makes it a log of fetches rather than a log of changes: a
// page that has been refusing to answer is visible here and nowhere else.
type PollRunView struct {
	ID              int64     `json:"id"`
	OK              bool      `json:"ok"`
	ComponentID     *int64    `json:"componentId,omitempty"`
	Component       string    `json:"component,omitempty"`
	HTTPStatus      *int      `json:"httpStatus,omitempty"`
	ComponentsFound int       `json:"componentsFound"`
	UnknownStatuses []string  `json:"unknownStatuses,omitempty"`
	Error           string    `json:"error,omitempty"`
	DurationMS      *int      `json:"durationMs,omitempty"`
	FetchedAt       time.Time `json:"fetchedAt"`
}

// NextPollAt is when a vendor that refused its last poll may be asked again.
// Nothing else reads it: the wait is the poller's business, and staff are shown
// it beside the fetch log so a vendor that has gone quiet has a reason.
func (s *Store) NextPollAt(ctx context.Context, serviceID int64) (*time.Time, error) {
	var next *time.Time
	err := s.pool.QueryRow(ctx,
		`select next_poll_at from services where id = $1`, serviceID).Scan(&next)
	if err != nil {
		return nil, fmt.Errorf("read: next poll of service %d: %w", serviceID, err)
	}
	return next, nil
}

// RecentPollRuns returns the newest fetches of one service. The caller decides
// how far back to look, and the index on (service_id, created_at desc, id desc)
// lets the query stop at the limit instead of reading the whole service's log.
// The service id is looked up as a scalar subquery rather than joined, because
// that is what lets the planner walk the poll_runs index in that order.
func (s *Store) RecentPollRuns(ctx context.Context, slug string, limit int) ([]PollRunView, error) {
	rows, err := s.pool.Query(ctx, `
		select r.id, r.ok, r.component_id, coalesce(c.name, ''),
		       r.http_status, r.components_found, r.unknown_statuses,
		       coalesce(r.error, ''), r.duration_ms, r.created_at
		from poll_runs r
		left join components c on c.id = r.component_id
		where r.service_id = (select id from services where slug = $1)
		order by r.created_at desc, r.id desc
		limit $2`, slug, limit)
	if err != nil {
		return nil, fmt.Errorf("read: poll runs %s: %w", slug, err)
	}
	defer rows.Close()

	out := []PollRunView{}
	for rows.Next() {
		var r PollRunView
		if err := rows.Scan(&r.ID, &r.OK, &r.ComponentID, &r.Component,
			&r.HTTPStatus, &r.ComponentsFound,
			&r.UnknownStatuses, &r.Error, &r.DurationMS, &r.FetchedAt); err != nil {
			return nil, fmt.Errorf("read: scan poll run: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeletePollRunsOlderThan removes fetch log rows created more than age ago in
// small batches, so the first run against a backlog cannot hold one long
// transaction or one huge WAL write. It returns how many rows went. The status
// history in status_events is separate and is not touched.
func (s *Store) DeletePollRunsOlderThan(ctx context.Context, age time.Duration, batchSize int) (int64, error) {
	if age <= 0 {
		return 0, fmt.Errorf("poll runs: retention age must be positive")
	}
	if batchSize <= 0 {
		batchSize = 5000
	}
	cutoff := time.Now().UTC().Add(-age)

	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		tag, err := s.pool.Exec(ctx, `
			delete from poll_runs
			where id in (
				select id from poll_runs
				where created_at < $1
				order by created_at, id
				limit $2
			)`, cutoff, batchSize)
		if err != nil {
			return total, fmt.Errorf("poll runs: delete older than %s: %w", age, err)
		}
		removed := tag.RowsAffected()
		total += removed
		if removed < int64(batchSize) {
			break
		}
	}
	return total, nil
}
