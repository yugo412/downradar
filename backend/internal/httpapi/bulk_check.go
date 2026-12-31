package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"downradar.info/backend/internal/detect"
	"downradar.info/backend/internal/live"
	"downradar.info/backend/internal/store"
)

const (
	// maxBulkCheckIDs keeps one request bounded while leaving room for the whole
	// proposed tab as it grows past its current seven hundred rows.
	maxBulkCheckIDs = 2000
	// bulkCheckWorkers is the default pool size. Detection is mostly waiting on
	// outbound pages, so a few workers make progress without turning one click
	// into a flood of requests.
	bulkCheckWorkers = 4
)

type bulkCheckRequest struct {
	IDs []int64 `json:"ids"`
}

// startBulkCheck creates a persisted job and hands the work to a goroutine. The
// request returns immediately; the page polls the job endpoint for progress.
func (h *handlers) startBulkCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	var body bulkCheckRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}
	if len(body.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Select at least one proposed service"})
		return
	}
	if len(body.IDs) > maxBulkCheckIDs {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("At most %d services can be checked at once", maxBulkCheckIDs),
		})
		return
	}
	for _, id := range body.IDs {
		if id < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid service id"})
			return
		}
	}

	user := h.user(r)
	createdBy := user.ID
	job, targets, err := h.store.CreateBulkCheckJob(r.Context(), &createdBy, body.IDs)
	if errors.Is(err, store.ErrBulkCheckRunning) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "A bulk check is already running",
			"job":   job,
		})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}

	if len(targets) > 0 {
		go h.runBulkCheckJob(job, targets)
	}

	h.log.Info("bulk check started", "job", job.ID, "total", job.Total,
		"pending", len(targets), "by", user.Email)
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (h *handlers) activeBulkCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	job, err := h.store.GetActiveBulkCheckJob(r.Context())
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"job": nil})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}

func (h *handlers) getBulkCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid job id"})
		return
	}
	job, err := h.store.GetBulkCheckJob(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Bulk check not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}

// runBulkCheckJob drains targets through a bounded worker pool. It runs on the
// process's own context rather than the request's, so closing the browser tab or
// losing the connection does not stop the job.
func (h *handlers) runBulkCheckJob(job *store.BulkCheckJob, targets []store.BulkCheckTarget) {
	workers := h.bulkWorkers
	if workers <= 0 {
		workers = bulkCheckWorkers
	}
	if workers > len(targets) {
		workers = len(targets)
	}

	queue := make(chan store.BulkCheckTarget)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for target := range queue {
				h.checkProposedTarget(job, target)
			}
		}()
	}

	for _, target := range targets {
		queue <- target
	}
	close(queue)
	wg.Wait()
}

func (h *handlers) checkProposedTarget(job *store.BulkCheckJob, target store.BulkCheckTarget) {
	budget := h.detectionTimeout
	if budget <= 0 {
		budget = detectionBudget
	}

	started := time.Now()
	detectCtx, cancel := context.WithTimeout(context.Background(), budget)
	var match detect.Match
	var detectErr error
	if problem := checkTargetURL(target.URL); problem != "" {
		detectErr = errors.New(problem)
	} else {
		match, detectErr = h.detector.Detect(detectCtx, target.Name, target.URL)
	}
	cancel()
	durationMS := int(time.Since(started).Milliseconds())

	dbCtx, dbCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer dbCancel()

	if detectErr != nil {
		outcome := store.BulkOutcomeFailed
		var noMatch *detect.NoMatch
		if errors.As(detectErr, &noMatch) {
			outcome = store.BulkOutcomeUnmatched
		}
		h.finishProposedFailure(dbCtx, job, target, outcome, detectErr.Error(), &durationMS)
		return
	}

	profile, ok := h.catalog.Profiles[match.Profile]
	if !ok {
		h.finishProposedFailure(dbCtx, job, target, store.BulkOutcomeFailed,
			"The profile that matched is not available", &durationMS)
		return
	}

	published, err := h.store.PublishDetectedProposed(dbCtx, target.ID, match.Profile,
		profile.PollIntervalSeconds, profile.ActiveIntervalSeconds)
	if errors.Is(err, store.ErrNotProposed) {
		h.finishProposedItem(dbCtx, job, target, store.BulkOutcomeSkipped, "", "Service is no longer proposed", nil)
		return
	}
	if err != nil {
		h.log.Error("bulk check could not publish service", "job", job.ID, "slug", target.Slug, "error", err)
		h.finishProposedFailure(dbCtx, job, target, store.BulkOutcomeFailed,
			"Could not publish the service: "+err.Error(), &durationMS)
		return
	}

	if _, err := h.store.ApplyReport(dbCtx, target.ID, match.Report); err != nil {
		h.log.Warn("the detected profile could not store its first report",
			"job", job.ID, "slug", target.Slug, "profile", match.Profile, "error", err)
	}

	if h.live != nil {
		if summary, err := h.store.VendorSummaryByID(dbCtx, target.ID); err == nil {
			h.live.Publish(live.Event{Type: "vendor", Slug: summary.Slug, Vendor: summary})
		}
	}

	serviceID := target.ID
	if _, err := h.store.CreateNotification(dbCtx, store.NotificationInput{
		Audience:  store.AudienceStaff,
		Title:     fmt.Sprintf("Service published: %s", published.Name),
		Body:      fmt.Sprintf("Bulk check matched %s and published %s at /%s. Open its profile to review the first report.", match.Profile, published.Name, published.Slug),
		ServiceID: &serviceID,
		CreatedBy: job.CreatedBy,
		DedupeKey: fmt.Sprintf("bulk-check:%d:%d", job.ID, target.ID),
	}); err != nil {
		h.log.Error("failed to record the bulk publish notice",
			"job", job.ID, "slug", target.Slug, "error", err)
	}

	h.log.Info("bulk check published service", "job", job.ID, "slug", published.Slug, "profile", match.Profile)
	h.finishProposedItem(dbCtx, job, target, store.BulkOutcomePublished, match.Profile, "", &published.LastDetectedAt)
}

func checkTargetURL(pageURL string) string {
	if pageURL == "" {
		return "A status page url is needed to detect a profile"
	}
	return ""
}

// finishProposedFailure records the attempt on the service without moving it
// out of proposed. A row that left proposed while the worker was running is
// reported as skipped instead.
func (h *handlers) finishProposedFailure(ctx context.Context, job *store.BulkCheckJob, target store.BulkCheckTarget, outcome, reason string, durationMS *int) {
	last, err := h.store.RecordProposedCheckFailure(ctx, target.ID, reason, durationMS)
	if errors.Is(err, store.ErrNotProposed) {
		h.finishProposedItem(ctx, job, target, store.BulkOutcomeSkipped, "", "Service is no longer proposed", nil)
		return
	}
	if err != nil {
		h.log.Error("bulk check could not record failure", "job", job.ID, "slug", target.Slug, "error", err)
		h.finishProposedItem(ctx, job, target, store.BulkOutcomeFailed, "",
			"Could not record the check result: "+err.Error(), nil)
		return
	}
	h.log.Info("bulk check left service proposed", "job", job.ID, "slug", target.Slug, "outcome", outcome)
	h.finishProposedItem(ctx, job, target, outcome, "", bulkCheckError(reason), &last)
}

func (h *handlers) finishProposedItem(ctx context.Context, job *store.BulkCheckJob, target store.BulkCheckTarget, outcome, profile, errText string, lastDetectedAt *time.Time) {
	if err := h.store.FinishBulkCheckItem(ctx, job.ID, target.ID, outcome, profile, errText, lastDetectedAt); err != nil {
		h.log.Error("bulk check could not record item result",
			"job", job.ID, "slug", target.Slug, "outcome", outcome, "error", err)
	}
}

// bulkCheckError keeps one detector reason from bloating every job poll while
// leaving enough of it to tell a missing adapter from a wrong url.
func bulkCheckError(reason string) string {
	const limit = 500
	runes := []rune(reason)
	if len(runes) <= limit {
		return reason
	}
	return string(runes[:limit]) + "..."
}
