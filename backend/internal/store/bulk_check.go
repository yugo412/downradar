package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrBulkCheckRunning is returned when a staff member starts a bulk check
	// while another one still holds the single running slot.
	ErrBulkCheckRunning = errors.New("store: bulk check already running")
	// ErrNotProposed is returned when a row changed stage before a worker could
	// record the result, so the update must not be retried as a proposal.
	ErrNotProposed = errors.New("store: service is not proposed")
)

const (
	BulkJobRunning     = "running"
	BulkJobCompleted   = "completed"
	BulkJobInterrupted = "interrupted"

	BulkOutcomePending   = "pending"
	BulkOutcomePublished = "published"
	BulkOutcomeUnmatched = "unmatched"
	BulkOutcomeFailed    = "failed"
	BulkOutcomeSkipped   = "skipped"
)

// BulkCheckJob is one background bulk check as the admin page polls it. Counts
// are kept on the job row so progress can be read without counting items.
type BulkCheckJob struct {
	ID         int64           `json:"id"`
	Status     string          `json:"status"`
	CreatedBy  *int64          `json:"createdBy,omitempty"`
	Total      int             `json:"total"`
	Processed  int             `json:"processed"`
	Published  int             `json:"published"`
	Unmatched  int             `json:"unmatched"`
	Failed     int             `json:"failed"`
	Skipped    int             `json:"skipped"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
	Items      []BulkCheckItem `json:"items"`
}

// BulkCheckItem is one selected service and what happened to it. Slug and Name
// are snapshotted so the result stays readable after the service is removed.
type BulkCheckItem struct {
	ServiceID      int64      `json:"serviceId"`
	Slug           string     `json:"slug"`
	Name           string     `json:"name"`
	Outcome        string     `json:"outcome"`
	Profile        string     `json:"profile,omitempty"`
	Error          string     `json:"error,omitempty"`
	LastDetectedAt *time.Time `json:"lastDetectedAt,omitempty"`
}

// BulkCheckTarget is a proposed service handed to a worker. It is deliberately
// minimal: the worker reads the service again when it writes a result, and the
// guarded updates decide whether the row is still proposed.
type BulkCheckTarget struct {
	ID   int64
	Slug string
	Name string
	URL  string
}

// PublishedService is the row returned after a successful bulk publish.
type PublishedService struct {
	ID             int64
	Slug           string
	Name           string
	LastDetectedAt time.Time
}

const bulkCheckJobColumns = `
	id, status, created_by, total, processed, published, unmatched, failed, skipped,
	created_at, updated_at, finished_at`

func scanBulkCheckJob(row rowScanner) (*BulkCheckJob, error) {
	var job BulkCheckJob
	if err := row.Scan(
		&job.ID, &job.Status, &job.CreatedBy, &job.Total, &job.Processed,
		&job.Published, &job.Unmatched, &job.Failed, &job.Skipped,
		&job.CreatedAt, &job.UpdatedAt, &job.FinishedAt,
	); err != nil {
		return nil, err
	}
	job.Items = []BulkCheckItem{}
	return &job, nil
}

// CreateBulkCheckJob records a batch of selected service ids and starts it in
// the running slot. Only active proposed status pages become pending targets;
// every other id is recorded as a skipped item and left untouched. The unique
// partial index is what keeps two starts from running at the same time, even if
// they arrive together.
func (s *Store) CreateBulkCheckJob(ctx context.Context, createdBy *int64, ids []int64) (*BulkCheckJob, []BulkCheckTarget, error) {
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id < 1 || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil, nil, errors.New("bulk check: no service ids")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("bulk check: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := activeBulkCheckJob(ctx, tx); err == nil {
		_ = tx.Rollback(ctx)
		job, getErr := s.GetActiveBulkCheckJob(ctx)
		if getErr != nil {
			return nil, nil, fmt.Errorf("bulk check: running job: %w", getErr)
		}
		return job, nil, ErrBulkCheckRunning
	} else if !errors.Is(err, ErrNotFound) {
		return nil, nil, err
	}

	rows, err := tx.Query(ctx, `
		select id, slug, name, coalesce(url, ''), status, active, kind
		from services
		where id = any($1)`, unique)
	if err != nil {
		return nil, nil, fmt.Errorf("bulk check: read services: %w", err)
	}
	type row struct {
		id     int64
		slug   string
		name   string
		url    string
		status string
		active bool
		kind   string
	}
	found := make(map[int64]row, len(unique))
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.slug, &r.name, &r.url, &r.status, &r.active, &r.kind); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("bulk check: scan service: %w", err)
		}
		found[r.id] = r
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, fmt.Errorf("bulk check: services: %w", err)
	}
	rows.Close()

	type item struct {
		serviceID int64
		slug      string
		name      string
		outcome   string
		errText   string
	}
	items := make([]item, 0, len(unique))
	targets := make([]BulkCheckTarget, 0, len(unique))
	skipped := 0
	for _, id := range unique {
		r, ok := found[id]
		if !ok {
			items = append(items, item{
				serviceID: id,
				name:      fmt.Sprintf("Service %d", id),
				outcome:   BulkOutcomeSkipped,
				errText:   "Service not found",
			})
			skipped++
			continue
		}
		if r.active && r.status == string(StatusProposed) && r.kind == ServiceKindStatusPage {
			items = append(items, item{
				serviceID: id, slug: r.slug, name: r.name, outcome: BulkOutcomePending,
			})
			targets = append(targets, BulkCheckTarget{ID: id, Slug: r.slug, Name: r.name, URL: r.url})
			continue
		}
		items = append(items, item{
			serviceID: id, slug: r.slug, name: r.name,
			outcome: BulkOutcomeSkipped,
			errText: "Only proposed services can be checked",
		})
		skipped++
	}

	status := BulkJobRunning
	var finishedAt *time.Time
	if len(targets) == 0 {
		status = BulkJobCompleted
		now := time.Now().UTC()
		finishedAt = &now
	}

	var jobID int64
	err = tx.QueryRow(ctx, `
		insert into bulk_check_jobs (created_by, status, total, processed, skipped, finished_at)
		values ($1, $2, $3, $4, $4, $5)
		returning id`, createdBy, status, len(items), skipped, finishedAt).Scan(&jobID)
	if err != nil {
		if isUniqueViolation(err) {
			_ = tx.Rollback(ctx)
			existing, getErr := s.GetActiveBulkCheckJob(ctx)
			if getErr != nil {
				return nil, nil, fmt.Errorf("bulk check: running job: %w", getErr)
			}
			return existing, nil, ErrBulkCheckRunning
		}
		return nil, nil, fmt.Errorf("bulk check: insert job: %w", err)
	}

	for _, it := range items {
		if _, err := tx.Exec(ctx, `
			insert into bulk_check_items (job_id, service_id, slug, name, outcome, error)
			values ($1, $2, $3, $4, $5, nullif($6, ''))`,
			jobID, it.serviceID, it.slug, it.name, it.outcome, it.errText); err != nil {
			return nil, nil, fmt.Errorf("bulk check: insert item: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("bulk check: commit: %w", err)
	}

	job, err := s.GetBulkCheckJob(ctx, jobID)
	if err != nil {
		return nil, nil, err
	}
	return job, targets, nil
}

func activeBulkCheckJob(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (*BulkCheckJob, error) {
	job, err := scanBulkCheckJob(q.QueryRow(ctx, `
		select `+bulkCheckJobColumns+`
		from bulk_check_jobs
		where status = $1
		order by id desc
		limit 1`, BulkJobRunning))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("bulk check: active job: %w", err)
	}
	return job, nil
}

// GetActiveBulkCheckJob returns the single running job, or ErrNotFound when no
// job is running. The page uses it to pick up a job after a reload.
func (s *Store) GetActiveBulkCheckJob(ctx context.Context) (*BulkCheckJob, error) {
	job, err := activeBulkCheckJob(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	items, err := s.bulkCheckItems(ctx, job.ID)
	if err != nil {
		return nil, err
	}
	job.Items = items
	return job, nil
}

// GetBulkCheckJob reads one job and its per-service outcomes.
func (s *Store) GetBulkCheckJob(ctx context.Context, id int64) (*BulkCheckJob, error) {
	job, err := scanBulkCheckJob(s.pool.QueryRow(ctx, `
		select `+bulkCheckJobColumns+`
		from bulk_check_jobs
		where id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("bulk check: get job %d: %w", id, err)
	}
	items, err := s.bulkCheckItems(ctx, id)
	if err != nil {
		return nil, err
	}
	job.Items = items
	return job, nil
}

func (s *Store) bulkCheckItems(ctx context.Context, jobID int64) ([]BulkCheckItem, error) {
	rows, err := s.pool.Query(ctx, `
		select service_id, slug, name, outcome, coalesce(profile, ''),
		       coalesce(error, ''), last_detected_at
		from bulk_check_items
		where job_id = $1
		order by service_id`, jobID)
	if err != nil {
		return nil, fmt.Errorf("bulk check: items for %d: %w", jobID, err)
	}
	defer rows.Close()

	out := []BulkCheckItem{}
	for rows.Next() {
		var it BulkCheckItem
		if err := rows.Scan(&it.ServiceID, &it.Slug, &it.Name, &it.Outcome,
			&it.Profile, &it.Error, &it.LastDetectedAt); err != nil {
			return nil, fmt.Errorf("bulk check: scan item: %w", err)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// InterruptRunningBulkChecks closes any job left running by a previous process.
// Items that had not finished stay pending in the history; their services were
// never changed by the interrupted attempt, so they remain proposed.
func (s *Store) InterruptRunningBulkChecks(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		update bulk_check_jobs
		set status = $2, finished_at = now(), updated_at = now()
		where status = $1`, BulkJobRunning, BulkJobInterrupted)
	if err != nil {
		return 0, fmt.Errorf("bulk check: interrupt running: %w", err)
	}
	return tag.RowsAffected(), nil
}

// FinishBulkCheckItem records one worker result exactly once and advances the
// job counters in the same transaction. A job becomes completed when its last
// pending item is written.
func (s *Store) FinishBulkCheckItem(ctx context.Context, jobID, serviceID int64, outcome, profile, errText string, lastDetectedAt *time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("bulk check: finish item begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		update bulk_check_items set
			outcome = $3,
			profile = nullif($4, ''),
			error = nullif($5, ''),
			last_detected_at = $6,
			updated_at = now()
		where job_id = $1 and service_id = $2 and outcome = $7`,
		jobID, serviceID, outcome, profile, errText, lastDetectedAt, BulkOutcomePending)
	if err != nil {
		return fmt.Errorf("bulk check: finish item %d: %w", serviceID, err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}

	var published, unmatched, failed, skipped int
	switch outcome {
	case BulkOutcomePublished:
		published = 1
	case BulkOutcomeUnmatched:
		unmatched = 1
	case BulkOutcomeFailed:
		failed = 1
	case BulkOutcomeSkipped:
		skipped = 1
	}

	if _, err := tx.Exec(ctx, `
		update bulk_check_jobs set
			processed = processed + 1,
			published = published + $2,
			unmatched = unmatched + $3,
			failed = failed + $4,
			skipped = skipped + $5,
			updated_at = now(),
			status = case when processed + 1 >= total then $6 else status end,
			finished_at = case when processed + 1 >= total then now() else finished_at end
		where id = $1`,
		jobID, published, unmatched, failed, skipped, BulkJobCompleted); err != nil {
		return fmt.Errorf("bulk check: advance job %d: %w", jobID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("bulk check: finish item commit: %w", err)
	}
	return nil
}

// PublishDetectedProposed sets the detected profile and publishes a service
// that is still proposed. The guard is in the SQL so a manual publish or delete
// between the job start and this write wins without being overwritten.
func (s *Store) PublishDetectedProposed(ctx context.Context, id int64, profile string, pollSeconds, activeSeconds int) (PublishedService, error) {
	var out PublishedService
	err := s.pool.QueryRow(ctx, `
		update services set
			profile = $2,
			poll_interval_seconds = $3,
			active_interval_seconds = $4,
			status = $5,
			visibility = $6,
			active = true,
			paused = false,
			pinned_at = null,
			detection_attempts = 0,
			last_detected_at = now(),
			updated_at = now()
		where id = $1 and status = $7 and active and kind = $8
		returning id, slug, name, last_detected_at`,
		id, profile, pollSeconds, activeSeconds,
		string(StatusPublished), VisibilityPublic, string(StatusProposed), ServiceKindStatusPage,
	).Scan(&out.ID, &out.Slug, &out.Name, &out.LastDetectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PublishedService{}, ErrNotProposed
	}
	if err != nil {
		return PublishedService{}, fmt.Errorf("bulk check: publish %d: %w", id, err)
	}
	return out, nil
}

// RecordProposedCheckFailure records a failed detection on a proposed service
// without changing its stage: the proposal stays in the review queue, gets the
// last-detected timestamp, one more attempt, and a failed fetch log row.
func (s *Store) RecordProposedCheckFailure(ctx context.Context, id int64, reason string, durationMS *int) (time.Time, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("bulk check: record failure begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var detectedAt time.Time
	err = tx.QueryRow(ctx, `
		update services set
			detection_attempts = detection_attempts + 1,
			last_detected_at = now(),
			updated_at = now()
		where id = $1 and status = $2 and active and kind = $3
		returning last_detected_at`,
		id, string(StatusProposed), ServiceKindStatusPage).Scan(&detectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrNotProposed
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("bulk check: record failure update %d: %w", id, err)
	}

	if _, err := tx.Exec(ctx, `
		insert into poll_runs (service_id, ok, error, duration_ms)
		values ($1, false, $2, $3)`, id, reason, durationMS); err != nil {
		return time.Time{}, fmt.Errorf("bulk check: record failure run %d: %w", id, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return time.Time{}, fmt.Errorf("bulk check: record failure commit: %w", err)
	}
	return detectedAt, nil
}
