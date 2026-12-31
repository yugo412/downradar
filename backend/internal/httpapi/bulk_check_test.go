package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/catalog"
	"downradar.info/backend/internal/store"
)

// isolatedBulkRouter gives a bulk check test its own schema. Jobs hold a single
// running slot and notices reach every staff account, so sharing the dev schema
// with another package would make the tests depend on timing.
func isolatedBulkRouter(t *testing.T, tune func(*Options)) (*store.Store, http.Handler) {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set, skipping the integration test")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	schema := fmt.Sprintf("zz_bulk_http_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, `create schema `+schema); err != nil {
		_ = conn.Close(ctx)
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `drop schema `+schema+` cascade`)
		_ = conn.Close(context.Background())
	})

	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	st, router, _ := testRouterWithDSN(t, dsn+separator+"search_path="+schema, func(opts *Options) {
		opts.Catalog = catalog.Catalog{
			Profiles: catalog.Profiles{
				"statuspage-v2": {
					Kind:                  "statuspage",
					Endpoint:              "/api/v2/summary.json",
					PollIntervalSeconds:   900,
					ActiveIntervalSeconds: 300,
					Visible:               true,
				},
			},
			Detect: []string{"statuspage-v2"},
		}
		opts.DetectionBudget = 5 * time.Second
		opts.BulkCheckWorkers = 4
		if tune != nil {
			tune(opts)
		}
	})
	return st, router
}

func statuspageServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/summary.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"page": {"id": "sp-bulk", "name": "Bulk Example", "updated_at": "2024-05-01T10:00:00Z"},
			"status": {"indicator": "none"},
			"components": [{"id": "c1", "name": "API", "status": "operational", "position": 1}]
		}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func proposedRow(t *testing.T, st *store.Store, name, pageURL string) *store.AdminService {
	t.Helper()
	slug, err := st.ProposeService(context.Background(), name, pageURL, nil)
	if err != nil {
		t.Fatalf("ProposeService: %v", err)
	}
	row, err := st.AdminGetService(context.Background(), slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	return row
}

func startBulkJob(t *testing.T, router http.Handler, cookie string, ids []int64) store.BulkCheckJob {
	t.Helper()
	body, err := json.Marshal(map[string]any{"ids": ids})
	if err != nil {
		t.Fatalf("marshal ids: %v", err)
	}
	rec := call(t, router, http.MethodPost, "/api/v1/staff/services/bulk-check", string(body), cookie)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start bulk check = %d, want 202: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	var answer struct {
		Job store.BulkCheckJob `json:"job"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode start answer: %v", err)
	}
	if answer.Job.ID < 1 {
		t.Fatalf("start answer has no job id: %s", rec.Body.String())
	}
	return answer.Job
}

func waitBulkJob(t *testing.T, router http.Handler, cookie string, id int64) store.BulkCheckJob {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		rec := call(t, router, http.MethodGet, fmt.Sprintf("/api/v1/staff/services/bulk-check/%d", id), "", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("get bulk check = %d, want 200: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
		}
		var answer struct {
			Job store.BulkCheckJob `json:"job"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("decode job: %v", err)
		}
		if answer.Job.Status != store.BulkJobRunning {
			return answer.Job
		}
		if time.Now().After(deadline) {
			t.Fatalf("bulk check job %d did not finish: %+v", id, answer.Job)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestBulkCheckIsStaffOnly(t *testing.T) {
	st, router := isolatedBulkRouter(t, nil)
	subscriber := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, subscriber)

	for _, route := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/v1/staff/services/bulk-check", http.StatusForbidden},
		{http.MethodGet, "/api/v1/staff/services/bulk-check/active", http.StatusForbidden},
		{http.MethodGet, "/api/v1/staff/services/bulk-check/1", http.StatusForbidden},
	} {
		rec := call(t, router, route.method, route.path, `{"ids":[1]}`, cookie)
		if rec.Code != route.want {
			t.Errorf("%s %s = %d, want %d", route.method, route.path, rec.Code, route.want)
		}
	}
	rec := call(t, router, http.MethodPost, "/api/v1/staff/services/bulk-check", `{"ids":[1]}`, "")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("bulk check without a session = %d, want 401", rec.Code)
	}
}

func TestBulkCheckValidatesItsBatch(t *testing.T) {
	st, router := isolatedBulkRouter(t, nil)
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)

	tooMany := make([]int64, maxBulkCheckIDs+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	body, _ := json.Marshal(map[string]any{"ids": tooMany})

	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty object", `{}`},
		{"empty list", `{"ids":[]}`},
		{"zero id", `{"ids":[0]}`},
		{"too many", string(body)},
		{"invalid json", `{"ids":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := call(t, router, http.MethodPost, "/api/v1/staff/services/bulk-check", tc.body, cookie)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
			}
		})
	}

	rec := call(t, router, http.MethodGet, "/api/v1/staff/services/bulk-check/active", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("active = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"job":null`) {
		t.Errorf("active without a job = %s, want job null", rec.Body.String())
	}
}

func TestBulkCheckPublishesDetectedAndNotifiesStaff(t *testing.T) {
	st, router := isolatedBulkRouter(t, nil)
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)
	subscriber := testUser(t, st, auth.RoleSubscriber)
	subscriberCookie := sessionFor(t, st, subscriber)

	good := statuspageServer(t)
	bad := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(bad.Close)

	goodRow := proposedRow(t, st, fmt.Sprintf("zz-bulk-good-%d", time.Now().UnixNano()), good.URL)
	badRow := proposedRow(t, st, fmt.Sprintf("zz-bulk-bad-%d", time.Now().UnixNano()), bad.URL)

	started := startBulkJob(t, router, cookie, []int64{goodRow.ID, badRow.ID})
	if started.Total != 2 || started.Status != store.BulkJobRunning {
		t.Fatalf("started = %+v, want running with total 2", started)
	}
	done := waitBulkJob(t, router, cookie, started.ID)
	if done.Status != store.BulkJobCompleted || done.Processed != 2 || done.Published != 1 || done.Unmatched != 1 {
		t.Fatalf("done = %+v, want completed with 1 published and 1 unmatched", done)
	}

	outcome := map[int64]store.BulkCheckItem{}
	for _, item := range done.Items {
		outcome[item.ServiceID] = item
	}
	if item := outcome[goodRow.ID]; item.Outcome != store.BulkOutcomePublished || item.Profile != "statuspage-v2" || item.LastDetectedAt == nil {
		t.Errorf("good item = %+v, want published with profile and last detect", item)
	}
	if item := outcome[badRow.ID]; item.Outcome != store.BulkOutcomeUnmatched || item.Error == "" || item.LastDetectedAt == nil {
		t.Errorf("bad item = %+v, want unmatched with an error and last detect", item)
	}

	published, err := st.AdminGetService(context.Background(), goodRow.Slug)
	if err != nil {
		t.Fatalf("AdminGetService good: %v", err)
	}
	if published.Status != string(store.StatusPublished) || published.Visibility != store.VisibilityPublic {
		t.Errorf("published status/visibility = %q/%q, want published/public", published.Status, published.Visibility)
	}
	if !published.Active || published.Paused {
		t.Errorf("published active/paused = %v/%v, want active and not paused", published.Active, published.Paused)
	}
	if published.Profile != "statuspage-v2" || published.PollIntervalSeconds != 900 || published.ActiveIntervalSeconds != 300 {
		t.Errorf("published profile/intervals = %q/%d/%d", published.Profile, published.PollIntervalSeconds, published.ActiveIntervalSeconds)
	}
	if published.LastDetectedAt == nil {
		t.Error("published lastDetectedAt is null")
	}
	if published.State != string("ok") {
		t.Errorf("published state = %q, want the first report applied", published.State)
	}

	unmatched, err := st.AdminGetService(context.Background(), badRow.Slug)
	if err != nil {
		t.Fatalf("AdminGetService bad: %v", err)
	}
	if unmatched.Status != string(store.StatusProposed) || unmatched.Profile != "" {
		t.Errorf("unmatched status/profile = %q/%q, want still proposed with no profile", unmatched.Status, unmatched.Profile)
	}
	if unmatched.LastDetectedAt == nil {
		t.Error("unmatched lastDetectedAt is null after the check")
	}

	// The admin feed gets one notice for the published service with a link to
	// its public page; the subscriber gets nothing.
	rec := call(t, router, http.MethodGet, "/api/v1/notifications", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("notifications = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var feed notificationFeed
	if err := json.Unmarshal(rec.Body.Bytes(), &feed); err != nil {
		t.Fatalf("decode notifications: %v", err)
	}
	var notice *store.NotificationView
	for i := range feed.Notifications {
		item := &feed.Notifications[i]
		if item.ServiceSlug == goodRow.Slug {
			notice = item
			break
		}
	}
	if notice == nil {
		t.Fatalf("no notice for %s in admin feed: %+v", goodRow.Slug, feed.Notifications)
	}
	if !strings.Contains(notice.Title, goodRow.Name) {
		t.Errorf("notice title = %q, want the service name", notice.Title)
	}
	if !strings.Contains(notice.Body, goodRow.Name) || !strings.Contains(notice.Body, "/"+goodRow.Slug) {
		t.Errorf("notice body = %q, want the service name and link path", notice.Body)
	}
	if notice.ServiceName != goodRow.Name || notice.ServiceVisibility != store.VisibilityPublic {
		t.Errorf("notice service = %q/%q, want %q/public", notice.ServiceName, notice.ServiceVisibility, goodRow.Name)
	}
	for _, item := range feed.Notifications {
		if item.ServiceSlug == badRow.Slug {
			t.Errorf("an unmatched service should not get a publish notice: %+v", item)
		}
	}

	rec = call(t, router, http.MethodGet, "/api/v1/notifications", "", subscriberCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscriber notifications = %d, want 200", rec.Code)
	}
	var subscriberFeed notificationFeed
	if err := json.Unmarshal(rec.Body.Bytes(), &subscriberFeed); err != nil {
		t.Fatalf("decode subscriber notifications: %v", err)
	}
	if subscriberFeed.Count != 0 {
		t.Errorf("subscriber feed = %+v, want no staff notices", subscriberFeed.Notifications)
	}
}

func TestBulkCheckSkipsNonProposedIDs(t *testing.T) {
	st, router := isolatedBulkRouter(t, nil)
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)
	good := statuspageServer(t)
	ctx := context.Background()

	publishedSlug, err := st.CreateService(ctx, store.NewService{
		Name: fmt.Sprintf("zz-bulk-published-%d", time.Now().UnixNano()),
		URL:  good.URL, Profile: "statuspage-v2",
		PollIntervalSeconds: 900, ActiveIntervalSeconds: 300,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	publishedRow, err := st.AdminGetService(ctx, publishedSlug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	proposed := proposedRow(t, st, fmt.Sprintf("zz-bulk-proposed-%d", time.Now().UnixNano()), good.URL)

	started := startBulkJob(t, router, cookie, []int64{publishedRow.ID, proposed.ID})
	done := waitBulkJob(t, router, cookie, started.ID)
	if done.Total != 2 || done.Skipped != 1 || done.Published != 1 || done.Processed != 2 {
		t.Fatalf("done = %+v, want 1 skipped and 1 published", done)
	}
	for _, item := range done.Items {
		if item.ServiceID == publishedRow.ID && item.Outcome != store.BulkOutcomeSkipped {
			t.Errorf("non-proposed item = %+v, want skipped", item)
		}
	}

	// The published row was not re-checked or changed.
	after, err := st.AdminGetService(ctx, publishedSlug)
	if err != nil {
		t.Fatalf("AdminGetService after: %v", err)
	}
	if after.LastDetectedAt != nil {
		t.Errorf("a skipped non-proposed row got lastDetectedAt = %v", after.LastDetectedAt)
	}
	if after.Profile != "statuspage-v2" {
		t.Errorf("a skipped non-proposed row changed profile to %q", after.Profile)
	}
}

func TestBulkCheckRunsInBackgroundAndSurvivesClientDisconnect(t *testing.T) {
	st, router := isolatedBulkRouter(t, nil)
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)

	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/summary.json" {
			http.NotFound(w, r)
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":{"id":"sp-bg","name":"BG","updated_at":"2024-05-01T10:00:00Z"},"status":{"indicator":"none"},"components":[]}`))
	}))
	t.Cleanup(srv.Close)

	row := proposedRow(t, st, fmt.Sprintf("zz-bulk-bg-%d", time.Now().UnixNano()), srv.URL)
	body, _ := json.Marshal(map[string]any{"ids": []int64{row.ID}})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/staff/services/bulk-check", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie)
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		router.ServeHTTP(rec, req)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the start request waited for detection instead of returning a job")
	}
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	// The client goes away while the page it is checking is still hanging.
	cancel()

	var answer struct {
		Job store.BulkCheckJob `json:"job"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	once.Do(func() { close(release) })

	finished := waitBulkJob(t, router, cookie, answer.Job.ID)
	if finished.Status != store.BulkJobCompleted || finished.Published != 1 {
		t.Fatalf("finished = %+v, want one published after the client left", finished)
	}
}

func TestBulkCheckRejectsASecondRunningJob(t *testing.T) {
	st, router := isolatedBulkRouter(t, nil)
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)

	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":{"id":"sp-conflict","name":"Conflict","updated_at":"2024-05-01T10:00:00Z"},"status":{"indicator":"none"},"components":[]}`))
	}))
	t.Cleanup(srv.Close)

	first := proposedRow(t, st, fmt.Sprintf("zz-bulk-first-%d", time.Now().UnixNano()), srv.URL)
	second := proposedRow(t, st, fmt.Sprintf("zz-bulk-second-%d", time.Now().UnixNano()), srv.URL)
	started := startBulkJob(t, router, cookie, []int64{first.ID})

	body, _ := json.Marshal(map[string]any{"ids": []int64{second.ID}})
	rec := call(t, router, http.MethodPost, "/api/v1/staff/services/bulk-check", string(body), cookie)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second start = %d, want 409: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	var conflict struct {
		Job store.BulkCheckJob `json:"job"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("decode conflict: %v", err)
	}
	if conflict.Job.ID != started.ID {
		t.Errorf("conflict job id = %d, want %d", conflict.Job.ID, started.ID)
	}

	activeRec := call(t, router, http.MethodGet, "/api/v1/staff/services/bulk-check/active", "", cookie)
	if activeRec.Code != http.StatusOK {
		t.Fatalf("active = %d, want 200", activeRec.Code)
	}
	var active struct {
		Job *store.BulkCheckJob `json:"job"`
	}
	if err := json.Unmarshal(activeRec.Body.Bytes(), &active); err != nil {
		t.Fatalf("decode active: %v", err)
	}
	if active.Job == nil || active.Job.ID != started.ID {
		t.Errorf("active job = %+v, want %d", active.Job, started.ID)
	}

	once.Do(func() { close(release) })
	if done := waitBulkJob(t, router, cookie, started.ID); done.Status != store.BulkJobCompleted {
		t.Fatalf("first job = %+v, want completed", done)
	}

	// After the first job finishes the slot is free again.
	next := startBulkJob(t, router, cookie, []int64{second.ID})
	if done := waitBulkJob(t, router, cookie, next.ID); done.Status != store.BulkJobCompleted {
		t.Fatalf("next job = %+v, want completed", done)
	}
}

func TestBulkCheckBoundsConcurrencyAndRecordsTimeouts(t *testing.T) {
	st, router := isolatedBulkRouter(t, func(opts *Options) {
		opts.BulkCheckWorkers = 2
		opts.DetectionBudget = 2 * time.Second
	})
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)

	var active, peak atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := active.Add(1)
		for {
			seen := peak.Load()
			if current <= seen || peak.CompareAndSwap(seen, current) {
				break
			}
		}
		time.Sleep(45 * time.Millisecond)
		active.Add(-1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":{"id":"sp-conc","name":"Conc","updated_at":"2024-05-01T10:00:00Z"},"status":{"indicator":"none"},"components":[]}`))
	}))
	t.Cleanup(srv.Close)

	ids := make([]int64, 6)
	for i := range ids {
		row := proposedRow(t, st, fmt.Sprintf("zz-bulk-conc-%d-%d", i, time.Now().UnixNano()), srv.URL)
		ids[i] = row.ID
	}
	started := startBulkJob(t, router, cookie, ids)
	done := waitBulkJob(t, router, cookie, started.ID)
	if done.Status != store.BulkJobCompleted || done.Published != 6 {
		t.Fatalf("done = %+v, want all six published", done)
	}
	if got := peak.Load(); got > 2 {
		t.Errorf("peak concurrent detection fetches = %d, want at most 2", got)
	} else if got < 2 {
		t.Errorf("peak concurrent detection fetches = %d, want the worker pool to run in parallel", got)
	}
}

func TestBulkCheckTimeoutLeavesTheRowProposedAndRecordsFailure(t *testing.T) {
	st, router := isolatedBulkRouter(t, func(opts *Options) {
		opts.DetectionBudget = 40 * time.Millisecond
	})
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":{"id":"sp-late","name":"Late","updated_at":"2024-05-01T10:00:00Z"},"status":{"indicator":"none"},"components":[]}`))
	}))
	t.Cleanup(srv.Close)

	row := proposedRow(t, st, fmt.Sprintf("zz-bulk-timeout-%d", time.Now().UnixNano()), srv.URL)
	started := startBulkJob(t, router, cookie, []int64{row.ID})
	done := waitBulkJob(t, router, cookie, started.ID)
	if done.Status != store.BulkJobCompleted || done.Failed != 1 {
		t.Fatalf("done = %+v, want one failed", done)
	}
	if len(done.Items) != 1 || done.Items[0].Outcome != store.BulkOutcomeFailed || done.Items[0].Error == "" || done.Items[0].LastDetectedAt == nil {
		t.Errorf("failed item = %+v, want failed with an error and last detect", done.Items)
	}

	after, err := st.AdminGetService(context.Background(), row.Slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if after.Status != string(store.StatusProposed) || after.LastDetectedAt == nil {
		t.Errorf("row after timeout status/lastDetectedAt = %q/%v, want proposed and set", after.Status, after.LastDetectedAt)
	}
}

func TestSingleRetrySetsLastDetected(t *testing.T) {
	st, router := isolatedBulkRouter(t, nil)
	admin := testUser(t, st, auth.RoleAdmin)
	cookie := sessionFor(t, st, admin)
	ctx := context.Background()

	good := statuspageServer(t)
	slug, err := st.CreateService(ctx, store.NewService{
		Name: fmt.Sprintf("zz-retry-good-%d", time.Now().UnixNano()),
		URL:  good.URL, Status: string(store.StatusNoMatch),
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	rec := call(t, router, http.MethodPost, "/api/v1/services/"+slug+"/detect", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry = %d, want 200: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	row, err := st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if row.LastDetectedAt == nil {
		t.Error("single retry did not set lastDetectedAt on success")
	}
	if row.Status != string(store.StatusPublished) {
		t.Errorf("status after retry = %q, want published", row.Status)
	}

	bad := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(bad.Close)
	badSlug, err := st.CreateService(ctx, store.NewService{
		Name: fmt.Sprintf("zz-retry-bad-%d", time.Now().UnixNano()),
		URL:  bad.URL, Status: string(store.StatusNoMatch),
	})
	if err != nil {
		t.Fatalf("CreateService bad: %v", err)
	}
	rec = call(t, router, http.MethodPost, "/api/v1/services/"+badSlug+"/detect", "", cookie)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("failed retry = %d, want 422: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	badRow, err := st.AdminGetService(ctx, badSlug)
	if err != nil {
		t.Fatalf("AdminGetService bad: %v", err)
	}
	if badRow.LastDetectedAt == nil {
		t.Error("single retry did not set lastDetectedAt on a no-match failure")
	}
	if badRow.Status != string(store.StatusNoMatch) {
		t.Errorf("status after failed retry = %q, want no_match", badRow.Status)
	}
}
