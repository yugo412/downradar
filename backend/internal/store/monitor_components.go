package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// MonitorComponentStats is what one component's fetch log adds up to. A 4xx or
// 5xx answer is a completed request, so Succeeded counts the runs that reached
// an answer and Failed counts the ones that could not.
type MonitorComponentStats struct {
	Total          int        `json:"total"`
	Succeeded      int        `json:"succeeded"`
	Failed         int        `json:"failed"`
	LastDurationMS *int       `json:"lastDurationMs,omitempty"`
	LastCheckedAt  *time.Time `json:"lastCheckedAt,omitempty"`
}

// MonitorComponentDetail is one component as its own page shows it: the
// configuration summary, the request body, when it is due and its totals.
type MonitorComponentDetail struct {
	MonitorComponentView
	MonitorSlug            string                `json:"monitorSlug"`
	MonitorName            string                `json:"monitorName"`
	MonitorIntervalSeconds int                   `json:"monitorIntervalSeconds"`
	MonitorPaused          bool                  `json:"monitorPaused"`
	Stats                  MonitorComponentStats `json:"stats"`
}

// componentIDForViewer hides a component from anybody who may not manage its
// monitor. Staff see every monitor; an owner sees their own.
func (s *Store) componentIDForViewer(ctx context.Context, actor Viewer, slug, sourceID string) (int64, error) {
	var componentID int64
	err := s.pool.QueryRow(ctx, `
		select c.id
		from services s
		join components c on c.service_id = s.id and c.active
		where s.slug = $1 and c.source_id = $2 and s.kind = $3
		  and ($4::boolean or s.owner_id = $5)`,
		slug, sourceID, ServiceKindMonitor, actor.IsStaff, actor.UserID,
	).Scan(&componentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("monitors: component %s/%s: %w", slug, sourceID, err)
	}
	return componentID, nil
}

// MonitorComponent reads one component with its safe request summary, its body
// and the totals of its fetch log. It never returns a header value, a password
// or a token.
func (s *Store) MonitorComponent(ctx context.Context, actor Viewer, slug, sourceID string) (*MonitorComponentDetail, error) {
	var componentID, serviceID int64
	var monitorSlug, monitorName string
	var monitorInterval int
	var monitorPaused bool
	var view MonitorComponentView
	var headersRaw, authRaw, bodyRaw *string
	err := s.pool.QueryRow(ctx, `
		select s.id, s.slug, s.name, s.poll_interval_seconds, s.paused,
		       c.id, c.source_id, c.name, cc.kind, cc.url, cc.timeout_ms,
		       cc.method, cc.request_headers, cc.auth_type, cc.auth_config, cc.body,
		       coalesce(cc.body_type, ''), cc.interval_seconds, cc.next_check_at, cc.last_checked_at,
		       coalesce(cs.status, 'unknown'), cs.changed_at
		from services s
		join components c on c.service_id = s.id and c.active
		join component_checks cc on cc.component_id = c.id
		left join component_state cs on cs.component_id = c.id
		where s.slug = $1 and c.source_id = $2 and s.kind = $3
		  and ($4::boolean or s.owner_id = $5)`,
		slug, sourceID, ServiceKindMonitor, actor.IsStaff, actor.UserID,
	).Scan(
		&serviceID, &monitorSlug, &monitorName, &monitorInterval, &monitorPaused,
		&componentID, &view.SourceID, &view.Name, &view.Kind, &view.URL, &view.TimeoutMS,
		&view.Method, &headersRaw, &view.AuthType, &authRaw, &bodyRaw,
		&view.BodyType, &view.IntervalSeconds, &view.NextCheckAt, &view.LastCheckedAt,
		&view.Status, &view.ChangedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("monitors: component %s/%s: %w", slug, sourceID, err)
	}

	view.AuthUsername = ""
	headers, err := s.openHeaders(headersRaw)
	if err != nil {
		return nil, fmt.Errorf("monitors: component headers: %w", err)
	}
	view.Headers = headerNames(headers)
	auth, err := s.openAuth(authRaw)
	if err != nil {
		return nil, fmt.Errorf("monitors: component auth: %w", err)
	}
	if view.Method == "" {
		view.Method = CheckMethodGet
	}
	if view.AuthType == "" {
		view.AuthType = CheckAuthNone
	}
	view.AuthUsername = auth.Username
	view.HasAuth = authRaw != nil && *authRaw != ""
	view.HasBody = bodyRaw != nil && *bodyRaw != ""
	if bodyRaw != nil {
		view.Body = *bodyRaw
	}
	if view.Status == "" {
		view.Status = "unknown"
	}

	stats, err := s.MonitorComponentStats(ctx, componentID)
	if err != nil {
		return nil, err
	}
	return &MonitorComponentDetail{
		MonitorComponentView:   view,
		MonitorSlug:            monitorSlug,
		MonitorName:            monitorName,
		MonitorIntervalSeconds: monitorInterval,
		MonitorPaused:          monitorPaused,
		Stats:                  stats,
	}, nil
}

// MonitorComponentStats counts one component's runs and keeps the last known
// duration and check time. The counts come from poll_runs, which already holds
// one row per component check.
func (s *Store) MonitorComponentStats(ctx context.Context, componentID int64) (MonitorComponentStats, error) {
	var stats MonitorComponentStats
	var lastDuration *int
	var lastChecked *time.Time
	err := s.pool.QueryRow(ctx, `
		select count(*),
		       count(*) filter (where ok),
		       count(*) filter (where not ok),
		       (select duration_ms from poll_runs
		        where component_id = $1 order by created_at desc, id desc limit 1),
		       (select max(created_at) from poll_runs where component_id = $1)
		from poll_runs
		where component_id = $1`, componentID,
	).Scan(&stats.Total, &stats.Succeeded, &stats.Failed, &lastDuration, &lastChecked)
	if err != nil {
		return MonitorComponentStats{}, fmt.Errorf("monitors: stats for component %d: %w", componentID, err)
	}
	stats.LastDurationMS = lastDuration
	stats.LastCheckedAt = lastChecked
	return stats, nil
}

// ComponentPollRuns returns the newest checks of one component, for the fetch
// log on its page. The caller has already established that the viewer may see
// the monitor.
func (s *Store) ComponentPollRuns(ctx context.Context, actor Viewer, slug, sourceID string, limit int) ([]PollRunView, error) {
	componentID, err := s.componentIDForViewer(ctx, actor, slug, sourceID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}

	rows, err := s.pool.Query(ctx, `
		select r.id, r.ok, r.component_id, coalesce(c.name, ''),
		       r.http_status, r.components_found, r.unknown_statuses,
		       coalesce(r.error, ''), r.duration_ms, r.created_at
		from poll_runs r
		left join components c on c.id = r.component_id
		where r.component_id = $1
		order by r.created_at desc, r.id desc
		limit $2`, componentID, limit)
	if err != nil {
		return nil, fmt.Errorf("monitors: component runs %d: %w", componentID, err)
	}
	defer rows.Close()

	out := []PollRunView{}
	for rows.Next() {
		var run PollRunView
		if err := rows.Scan(&run.ID, &run.OK, &run.ComponentID, &run.Component,
			&run.HTTPStatus, &run.ComponentsFound,
			&run.UnknownStatuses, &run.Error, &run.DurationMS, &run.FetchedAt); err != nil {
			return nil, fmt.Errorf("monitors: scan component run: %w", err)
		}
		out = append(out, run)
	}
	return out, rows.Err()
}
