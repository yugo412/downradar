package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func proposedService(t *testing.T, st *Store, name, pageURL string) (int64, string) {
	t.Helper()
	ctx := context.Background()
	slug, err := st.ProposeService(ctx, name, pageURL, nil)
	if err != nil {
		t.Fatalf("ProposeService: %v", err)
	}
	t.Cleanup(func() { dropServices(context.Background(), st, slug) })
	var id int64
	if err := st.pool.QueryRow(ctx, `select id from services where slug = $1`, slug).Scan(&id); err != nil {
		t.Fatalf("read proposed id: %v", err)
	}
	return id, slug
}

func TestLastDetectedAtIsAddedByMigrationAndNullByDefault(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id, slug := proposedService(t, st, uniqueName("last-detect"), "https://status.example.com")
	row, err := st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if row.LastDetectedAt != nil {
		t.Errorf("last_detected_at = %v, want null before any check", row.LastDetectedAt)
	}

	if err := st.MarkLastDetected(ctx, id); err != nil {
		t.Fatalf("MarkLastDetected: %v", err)
	}
	row, err = st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService after mark: %v", err)
	}
	if row.LastDetectedAt == nil {
		t.Fatal("last_detected_at is still null after a check")
	}
}

func TestBulkCheckJobSelectsOnlyProposedRows(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	proposedID, proposedSlug := proposedService(t, st, uniqueName("bulk proposed"), "https://status.example.com")
	publishedSlug, err := st.CreateService(ctx, NewService{
		Name: uniqueName("bulk published"), URL: "https://status.example.com",
		Profile: "statuspage-v2", PollIntervalSeconds: 300, ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { dropServices(context.Background(), st, publishedSlug) })
	var publishedID int64
	if err := st.pool.QueryRow(ctx, `select id from services where slug = $1`, publishedSlug).Scan(&publishedID); err != nil {
		t.Fatalf("read published id: %v", err)
	}

	job, targets, err := st.CreateBulkCheckJob(ctx, nil, []int64{proposedID, publishedID, publishedID, 999999999})
	if err != nil {
		t.Fatalf("CreateBulkCheckJob: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `delete from bulk_check_jobs where id = $1`, job.ID)
	})

	if job.Total != 3 || job.Skipped != 2 || job.Processed != 2 {
		t.Errorf("job counts total/skipped/processed = %d/%d/%d, want 3/2/2",
			job.Total, job.Skipped, job.Processed)
	}
	if job.Status != BulkJobRunning {
		t.Errorf("status = %q, want running", job.Status)
	}
	if len(targets) != 1 || targets[0].ID != proposedID || targets[0].Slug != proposedSlug {
		t.Fatalf("targets = %+v, want only the proposed row", targets)
	}

	byID := map[int64]BulkCheckItem{}
	for _, item := range job.Items {
		byID[item.ServiceID] = item
	}
	if got := byID[proposedID].Outcome; got != BulkOutcomePending {
		t.Errorf("proposed outcome = %q, want pending", got)
	}
	if got := byID[publishedID].Outcome; got != BulkOutcomeSkipped {
		t.Errorf("published outcome = %q, want skipped", got)
	}
	if got := byID[999999999].Outcome; got != BulkOutcomeSkipped {
		t.Errorf("missing outcome = %q, want skipped", got)
	}

	// The published row was only listed, never touched.
	row, err := st.AdminGetService(ctx, publishedSlug)
	if err != nil {
		t.Fatalf("AdminGetService published: %v", err)
	}
	if row.Status != string(StatusPublished) {
		t.Errorf("published row status = %q, want untouched", row.Status)
	}

	// A second start while the job runs is refused and returns the running job.
	active, _, err := st.CreateBulkCheckJob(ctx, nil, []int64{proposedID})
	if !errors.Is(err, ErrBulkCheckRunning) {
		t.Fatalf("second start error = %v, want ErrBulkCheckRunning", err)
	}
	if active == nil || active.ID != job.ID {
		t.Errorf("conflict returned job %+v, want the running job %d", active, job.ID)
	}
}

func TestBulkCheckJobWithNoProposedTargetsCompletesImmediately(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	job, targets, err := st.CreateBulkCheckJob(ctx, nil, []int64{999999998})
	if err != nil {
		t.Fatalf("CreateBulkCheckJob: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `delete from bulk_check_jobs where id = $1`, job.ID)
	})
	if len(targets) != 0 {
		t.Errorf("targets = %+v, want none", targets)
	}
	if job.Status != BulkJobCompleted || job.Processed != job.Total || job.FinishedAt == nil {
		t.Errorf("job = %+v, want completed with finished_at", job)
	}
}

func TestPublishDetectedProposedSetsProfileVisibilityAndTimestamp(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id, slug := proposedService(t, st, uniqueName("publish detected"), "https://status.example.com")

	published, err := st.PublishDetectedProposed(ctx, id, "statuspage-v2", 900, 300)
	if err != nil {
		t.Fatalf("PublishDetectedProposed: %v", err)
	}
	if published.ID != id || published.Slug != slug || published.LastDetectedAt.IsZero() {
		t.Errorf("published = %+v, want the row with a timestamp", published)
	}

	row, err := st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if row.Status != string(StatusPublished) {
		t.Errorf("status = %q, want published", row.Status)
	}
	if row.Visibility != VisibilityPublic {
		t.Errorf("visibility = %q, want public", row.Visibility)
	}
	if !row.Active || row.Paused {
		t.Errorf("active/paused = %v/%v, want active and not paused", row.Active, row.Paused)
	}
	if row.Profile != "statuspage-v2" || row.PollIntervalSeconds != 900 || row.ActiveIntervalSeconds != 300 {
		t.Errorf("profile/intervals = %q/%d/%d, want statuspage-v2/900/300",
			row.Profile, row.PollIntervalSeconds, row.ActiveIntervalSeconds)
	}
	if row.LastDetectedAt == nil {
		t.Error("last_detected_at is null after publishing")
	}

	// It is pollable from now on, and a second guarded publish cannot touch it.
	polled, err := st.Services(ctx)
	if err != nil {
		t.Fatalf("Services: %v", err)
	}
	found := false
	for _, r := range polled {
		if r.Slug == slug {
			found = true
		}
	}
	if !found {
		t.Error("a service published by bulk check must be polled")
	}
	if _, err := st.PublishDetectedProposed(ctx, id, "statusio", 120, 30); !errors.Is(err, ErrNotProposed) {
		t.Errorf("second publish error = %v, want ErrNotProposed", err)
	}
}

func TestRecordProposedCheckFailureKeepsTheRowProposed(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id, slug := proposedService(t, st, uniqueName("failed check"), "https://status.example.com")
	before, err := st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if before.LastDetectedAt != nil {
		t.Fatalf("last_detected_at = %v, want null before the check", before.LastDetectedAt)
	}

	detectedAt, err := st.RecordProposedCheckFailure(ctx, id, "no profile matched", nil)
	if err != nil {
		t.Fatalf("RecordProposedCheckFailure: %v", err)
	}
	if detectedAt.IsZero() {
		t.Error("failure did not return a detection timestamp")
	}

	row, err := st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService after failure: %v", err)
	}
	if row.Status != string(StatusProposed) {
		t.Errorf("status = %q, want proposed", row.Status)
	}
	if row.Profile != "" {
		t.Errorf("profile = %q, want empty", row.Profile)
	}
	if row.LastDetectedAt == nil {
		t.Error("last_detected_at is null after a failed check")
	}
	if attempts := detectionAttempts(t, st, id); attempts != 1 {
		t.Errorf("detection attempts = %d, want 1", attempts)
	}

	var runs int
	if err := st.pool.QueryRow(ctx, `
		select count(*) from poll_runs where service_id = $1 and not ok and error = $2`,
		id, "no profile matched").Scan(&runs); err != nil {
		t.Fatalf("count poll runs: %v", err)
	}
	if runs != 1 {
		t.Errorf("failed poll runs = %d, want 1", runs)
	}

	// A row that is no longer proposed cannot be recorded as a proposal failure.
	publishedSlug, err := st.CreateService(ctx, NewService{
		Name: uniqueName("not proposed"), URL: "https://status.example.com",
		Profile: "statuspage-v2", PollIntervalSeconds: 300, ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { dropServices(context.Background(), st, publishedSlug) })
	var publishedID int64
	if err := st.pool.QueryRow(ctx, `select id from services where slug = $1`, publishedSlug).Scan(&publishedID); err != nil {
		t.Fatalf("read published id: %v", err)
	}
	if _, err := st.RecordProposedCheckFailure(ctx, publishedID, "nope", nil); !errors.Is(err, ErrNotProposed) {
		t.Errorf("failure on published row = %v, want ErrNotProposed", err)
	}
}

func TestFinishBulkCheckItemCountsAndCompletesTheJob(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	first, _ := proposedService(t, st, uniqueName("bulk finish one"), "https://status.example.com")
	second, _ := proposedService(t, st, uniqueName("bulk finish two"), "https://status.example.com")
	job, _, err := st.CreateBulkCheckJob(ctx, nil, []int64{first, second})
	if err != nil {
		t.Fatalf("CreateBulkCheckJob: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `delete from bulk_check_jobs where id = $1`, job.ID)
	})

	now := time.Now().UTC()
	if err := st.FinishBulkCheckItem(ctx, job.ID, first, BulkOutcomePublished, "statuspage-v2", "", &now); err != nil {
		t.Fatalf("FinishBulkCheckItem first: %v", err)
	}
	// A repeated result for the same item is ignored, so counters stay right.
	if err := st.FinishBulkCheckItem(ctx, job.ID, first, BulkOutcomeFailed, "", "again", nil); err != nil {
		t.Fatalf("FinishBulkCheckItem repeat: %v", err)
	}

	mid, err := st.GetBulkCheckJob(ctx, job.ID)
	if err != nil {
		t.Fatalf("GetBulkCheckJob mid: %v", err)
	}
	if mid.Status != BulkJobRunning || mid.Processed != 1 || mid.Published != 1 || mid.Failed != 0 {
		t.Errorf("mid job = %+v, want running 1 processed and 1 published", mid)
	}

	if err := st.FinishBulkCheckItem(ctx, job.ID, second, BulkOutcomeUnmatched, "", "no adapter", &now); err != nil {
		t.Fatalf("FinishBulkCheckItem second: %v", err)
	}
	done, err := st.GetBulkCheckJob(ctx, job.ID)
	if err != nil {
		t.Fatalf("GetBulkCheckJob done: %v", err)
	}
	if done.Status != BulkJobCompleted || done.Processed != 2 || done.Unmatched != 1 || done.FinishedAt == nil {
		t.Errorf("done job = %+v, want completed with 1 unmatched", done)
	}
}

func TestInterruptRunningBulkChecksClosesTheSlot(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	id, _ := proposedService(t, st, uniqueName("bulk interrupted"), "https://status.example.com")
	job, _, err := st.CreateBulkCheckJob(ctx, nil, []int64{id})
	if err != nil {
		t.Fatalf("CreateBulkCheckJob: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `delete from bulk_check_jobs where id = $1`, job.ID)
	})

	if _, err := st.InterruptRunningBulkChecks(ctx); err != nil {
		t.Fatalf("InterruptRunningBulkChecks: %v", err)
	}
	after, err := st.GetBulkCheckJob(ctx, job.ID)
	if err != nil {
		t.Fatalf("GetBulkCheckJob: %v", err)
	}
	if after.Status != BulkJobInterrupted || after.FinishedAt == nil {
		t.Errorf("interrupted job = %+v, want interrupted with finished_at", after)
	}
	if _, err := st.GetActiveBulkCheckJob(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("active job after interrupt = %v, want ErrNotFound", err)
	}

	// The unprocessed row is still proposed and a new job can start.
	row, err := st.AdminGetService(ctx, job.Items[0].Slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if row.Status != string(StatusProposed) {
		t.Errorf("service status = %q, want still proposed", row.Status)
	}
	next, targets, err := st.CreateBulkCheckJob(ctx, nil, []int64{id})
	if err != nil {
		t.Fatalf("CreateBulkCheckJob after interrupt: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `delete from bulk_check_jobs where id = $1`, next.ID)
	})
	if len(targets) != 1 {
		t.Errorf("targets after restart = %d, want 1", len(targets))
	}
}
