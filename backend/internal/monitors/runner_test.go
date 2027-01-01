package monitors

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/checks"
	"downradar.info/backend/internal/outbound"
	"downradar.info/backend/internal/store"
)

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type runnerEnv struct {
	st   *store.Store
	pool *pgxpool.Pool
	user *store.User
}

func newRunnerEnv(t *testing.T) *runnerEnv {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set, skipping the integration test")
	}
	ctx := context.Background()
	st, err := store.New(ctx, dsn, store.Options{AppKey: "test-app-key"})
	if err != nil {
		t.Fatalf("connect store: %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	t.Cleanup(pool.Close)

	user, err := st.CreateUser(ctx, fmt.Sprintf("zz-runner-%d@example.com", time.Now().UnixNano()),
		"Runner Test", "subscriber", "h")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteUser(context.Background(), user.ID) })
	return &runnerEnv{st: st, pool: pool, user: user}
}

func (e *runnerEnv) createMonitor(t *testing.T, components ...store.MonitorComponentInput) (string, int64) {
	t.Helper()
	return e.createMonitorWithAlert(t, nil, components...)
}

func (e *runnerEnv) createMonitorWithAlert(t *testing.T, createAlert *bool, components ...store.MonitorComponentInput) (string, int64) {
	t.Helper()
	ctx := context.Background()
	slug, err := e.st.CreateMonitor(ctx, store.Viewer{UserID: e.user.ID}, store.NewMonitor{
		Name:                fmt.Sprintf("runner %d", time.Now().UnixNano()),
		Visibility:          store.VisibilityPrivate,
		PollIntervalSeconds: 300,
		Components:          components,
		CreateAlert:         createAlert,
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	service, err := e.st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	return slug, service.ID
}

func (e *runnerEnv) count(ctx context.Context, t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

type testTarget struct {
	srv         *httptest.Server
	mu          sync.Mutex
	statuses    map[string]int
	hits        map[string]int
	userAgent   string
	method      string
	apiKey      string
	auth        string
	body        string
	contentType string
}

func newTestTarget(t *testing.T) *testTarget {
	t.Helper()
	target := &testTarget{statuses: map[string]int{}, hits: map[string]int{}}
	target.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		target.mu.Lock()
		target.hits[r.URL.Path]++
		target.userAgent = r.Header.Get("User-Agent")
		target.method = r.Method
		target.apiKey = r.Header.Get("X-Api-Key")
		target.auth = r.Header.Get("Authorization")
		target.body = string(body)
		target.contentType = r.Header.Get("Content-Type")
		status, ok := target.statuses[r.URL.Path]
		target.mu.Unlock()
		if r.URL.Path == "/slow" {
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
			return
		}
		if !ok {
			status = http.StatusOK
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(target.srv.Close)
	return target
}

func (c *testTarget) setStatus(path string, status int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.statuses[path] = status
}

func (c *testTarget) hitsFor(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits[path]
}

func (c *testTarget) seenUserAgent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userAgent
}

func (c *testTarget) seenRequest() (method, apiKey, auth, body, contentType string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.method, c.apiKey, c.auth, c.body, c.contentType
}

// registryFor points the safe outbound client at the local test server while it
// still resolves monitor.example to a public address, the way the runner would
// in production.
func registryFor(t *testing.T, srv *httptest.Server) *checks.Registry {
	t.Helper()
	addr := srv.Listener.Addr().String()
	client := outbound.NewClient(outbound.Options{
		LookupIP: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, addr)
		},
	})
	return checks.DefaultRegistry(client)
}

func monitorURL(path string) string {
	return "http://monitor.example" + path
}

func TestRunnerChecksComponentsAcrossStatuses(t *testing.T) {
	env := newRunnerEnv(t)
	ctx := context.Background()
	target := newTestTarget(t)
	target.setStatus("/error", http.StatusInternalServerError)
	target.setStatus("/missing", http.StatusNotFound)

	slug, serviceID := env.createMonitor(t,
		store.MonitorComponentInput{Name: "Home", URL: monitorURL("/ok")},
		store.MonitorComponentInput{Name: "API", URL: monitorURL("/error")},
		store.MonitorComponentInput{Name: "Old", URL: monitorURL("/missing")},
		store.MonitorComponentInput{Name: "Slow", URL: monitorURL("/slow"), TimeoutMS: 50},
	)

	runner := New(env.st, registryFor(t, target.srv), 2, time.Second, quietLog())
	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("runOnce: %v", err)
	}

	detail, err := env.st.GetVendor(ctx, slug, store.Viewer{UserID: env.user.ID})
	if err != nil {
		t.Fatalf("GetVendor: %v", err)
	}
	if detail.Kind != store.ServiceKindMonitor {
		t.Errorf("kind = %q, want monitor", detail.Kind)
	}
	if detail.Status != string(adapters.HealthMajor) {
		t.Errorf("service status = %q, want major from the worst component", detail.Status)
	}
	want := map[string]string{
		"Home": string(adapters.HealthOK),
		"API":  string(adapters.HealthMajor),
		"Old":  string(adapters.HealthUnknown),
		"Slow": string(adapters.HealthMajor),
	}
	if len(detail.ComponentsList) != len(want) {
		t.Fatalf("components = %d, want %d", len(detail.ComponentsList), len(want))
	}
	for _, component := range detail.ComponentsList {
		if component.Status != want[component.Name] {
			t.Errorf("%s = %q, want %q", component.Name, component.Status, want[component.Name])
		}
	}
	if got := target.hitsFor("/ok"); got != 1 {
		t.Errorf("hits on /ok = %d, want 1", got)
	}
	if got := target.seenUserAgent(); got != adapters.UserAgent {
		t.Errorf("User-Agent = %q, want %q", got, adapters.UserAgent)
	}

	runs, err := env.st.RecentPollRuns(ctx, slug, 10)
	if err != nil {
		t.Fatalf("RecentPollRuns: %v", err)
	}
	if len(runs) != 4 {
		t.Fatalf("poll runs = %d, want one per component", len(runs))
	}
	byName := map[string]store.PollRunView{}
	for _, run := range runs {
		if run.ComponentID == nil {
			t.Errorf("poll run %d has no component id", run.ID)
		}
		byName[run.Component] = run
	}
	for _, name := range []string{"Home", "API", "Old", "Slow"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("no poll run for component %s", name)
		}
	}
	if run, ok := byName["Home"]; ok {
		if !run.OK || run.HTTPStatus == nil || *run.HTTPStatus != 200 || run.Error != "" {
			t.Errorf("Home run = %+v", run)
		}
	}
	if run, ok := byName["API"]; ok {
		if !run.OK || run.HTTPStatus == nil || *run.HTTPStatus != 500 {
			t.Errorf("API run = %+v", run)
		}
	}
	if run, ok := byName["Old"]; ok {
		if !run.OK || run.HTTPStatus == nil || *run.HTTPStatus != 404 {
			t.Errorf("Old run = %+v", run)
		}
	}
	if run, ok := byName["Slow"]; ok {
		if run.OK || run.HTTPStatus != nil || run.Error != "request timed out" {
			t.Errorf("Slow run = %+v", run)
		}
	}

	if got := env.count(ctx, t, `select count(*) from status_events where service_id = $1`, serviceID); got != 5 {
		t.Errorf("status_events = %d, want four component events and one service event", got)
	}

	// An error result still keeps the chosen interval; it is a check result,
	// not a refusal to back off from.
	service, err := env.st.AdminGetService(ctx, slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if service.LastPolledAt == nil {
		t.Fatal("last_polled_at is nil after the check")
	}
	before, err := env.st.DueMonitors(ctx, service.LastPolledAt.Add(299*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors before interval: %v", err)
	}
	if monitorInDue(before, slug) != nil {
		t.Error("monitor became due before its interval after error results")
	}
	after, err := env.st.DueMonitors(ctx, service.LastPolledAt.Add(301*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors after interval: %v", err)
	}
	if monitorInDue(after, slug) == nil {
		t.Error("monitor was not due one interval after error results")
	}
}

func monitorInDue(list []store.DueMonitor, slug string) *store.DueMonitor {
	for i := range list {
		if list[i].Slug == slug {
			return &list[i]
		}
	}
	return nil
}

func TestRunnerQueuesAlertOnlyWhenStateChanges(t *testing.T) {
	env := newRunnerEnv(t)
	ctx := context.Background()
	target := newTestTarget(t)
	noAlert := false
	slug, serviceID := env.createMonitorWithAlert(t, &noAlert,
		store.MonitorComponentInput{Name: "Home", URL: monitorURL("/a")})

	token := fmt.Sprintf("tok-%d", time.Now().UnixNano())
	if err := env.st.SubscribeAlert(ctx, serviceID, nil,
		store.EmailOnly("owner@example.com", token, store.WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}

	t0 := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	current := t0
	runner := New(env.st, registryFor(t, target.srv), 1, time.Second, quietLog())
	runner.now = func() time.Time { return current }

	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("first runOnce: %v", err)
	}
	if got := env.count(ctx, t, `select count(*) from status_events where service_id = $1`, serviceID); got != 2 {
		t.Errorf("events after first sighting = %d, want 2", got)
	}
	if got := env.count(ctx, t, `
		select count(*) from alert_deliveries where service_id = $1 and sent_at is null`, serviceID); got != 0 {
		t.Errorf("queued alerts after first sighting = %d, want 0", got)
	}

	target.setStatus("/a", http.StatusInternalServerError)
	current = t0.Add(301 * time.Second)
	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("transition runOnce: %v", err)
	}
	if got := env.count(ctx, t, `select count(*) from status_events where service_id = $1`, serviceID); got != 4 {
		t.Errorf("events after transition = %d, want 4", got)
	}
	if got := env.count(ctx, t, `
		select count(*) from alert_deliveries where service_id = $1 and sent_at is null and component_id is null`,
		serviceID); got != 1 {
		t.Errorf("queued alerts after transition = %d, want 1", got)
	}
	var from, to string
	if err := env.pool.QueryRow(ctx, `
		select from_status, to_status from alert_deliveries
		where service_id = $1 and sent_at is null and component_id is null`, serviceID).Scan(&from, &to); err != nil {
		t.Fatalf("read alert delivery: %v", err)
	}
	if from != "ok" || to != "major" {
		t.Errorf("alert delivery = %s -> %s, want ok -> major", from, to)
	}

	// The same state again writes no event and no extra delivery.
	current = t0.Add(602 * time.Second)
	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("unchanged runOnce: %v", err)
	}
	if got := env.count(ctx, t, `select count(*) from status_events where service_id = $1`, serviceID); got != 4 {
		t.Errorf("events after unchanged poll = %d, want 4", got)
	}
	if got := env.count(ctx, t, `
		select count(*) from alert_deliveries where service_id = $1 and sent_at is null and component_id is null`,
		serviceID); got != 1 {
		t.Errorf("queued alerts after unchanged poll = %d, want 1", got)
	}
	runs, err := env.st.RecentPollRuns(ctx, slug, 10)
	if err != nil {
		t.Fatalf("RecentPollRuns: %v", err)
	}
	if len(runs) != 3 {
		t.Errorf("poll runs = %d, want 3", len(runs))
	}
}

func TestRunnerSkipsPausedMonitorAndResumesImmediately(t *testing.T) {
	env := newRunnerEnv(t)
	ctx := context.Background()
	target := newTestTarget(t)
	slug, _ := env.createMonitor(t, store.MonitorComponentInput{Name: "Home", URL: monitorURL("/a")})
	viewer := store.Viewer{UserID: env.user.ID}

	t0 := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	current := t0
	runner := New(env.st, registryFor(t, target.srv), 1, time.Second, quietLog())
	runner.now = func() time.Time { return current }

	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("first runOnce: %v", err)
	}
	if got := target.hitsFor("/a"); got != 1 {
		t.Fatalf("hits after first check = %d, want 1", got)
	}

	paused := true
	if err := env.st.UpdateMonitor(ctx, viewer, slug, store.MonitorPatch{Paused: &paused}); err != nil {
		t.Fatalf("pause: %v", err)
	}
	current = t0.Add(301 * time.Second)
	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("runOnce while paused: %v", err)
	}
	if got := target.hitsFor("/a"); got != 1 {
		t.Errorf("paused monitor was checked: hits = %d", got)
	}
	if runs, err := env.st.RecentPollRuns(ctx, slug, 10); err != nil || len(runs) != 1 {
		t.Errorf("poll runs while paused = %d (err %v), want 1", len(runs), err)
	}

	running := false
	if err := env.st.UpdateMonitor(ctx, viewer, slug, store.MonitorPatch{Paused: &running}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	// This is inside the interval since the last check, so only resuming
	// immediately can make the monitor due now.
	current = t0.Add(120 * time.Second)
	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("runOnce after resume: %v", err)
	}
	if got := target.hitsFor("/a"); got != 2 {
		t.Errorf("hits after resume = %d, want an immediate second check", got)
	}
	if runs, err := env.st.RecentPollRuns(ctx, slug, 10); err != nil || len(runs) != 2 {
		t.Errorf("poll runs after resume = %d (err %v), want 2", len(runs), err)
	}
}

func TestRunnerStopsWhenContextIsCancelled(t *testing.T) {
	env := newRunnerEnv(t)
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()

	_, _ = env.createMonitor(t, store.MonitorComponentInput{Name: "Slow", URL: monitorURL("/slow"), TimeoutMS: 5000})
	runner := New(env.st, registryFor(t, srv), 1, 10*time.Millisecond, quietLog())

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runner.Run(runCtx)
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("the check never reached the test server")
	}
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not stop after the context was cancelled")
	}
}

func TestRunnerSendsTheConfiguredRequest(t *testing.T) {
	env := newRunnerEnv(t)
	ctx := context.Background()
	target := newTestTarget(t)
	_, _ = env.createMonitor(t, store.MonitorComponentInput{
		Name:      "Hook",
		URL:       monitorURL("/hook"),
		Method:    "POST",
		Headers:   map[string]string{"X-Api-Key": "header-secret"},
		AuthType:  "bearer",
		AuthToken: "token-secret",
		Body:      `{"ping":true}`,
		BodyType:  "application/json",
	})

	runner := New(env.st, registryFor(t, target.srv), 1, time.Second, quietLog())
	if err := runner.runOnce(ctx); err != nil {
		t.Fatalf("runOnce: %v", err)
	}

	method, apiKey, auth, body, contentType := target.seenRequest()
	if method != http.MethodPost || apiKey != "header-secret" || auth != "Bearer token-secret" {
		t.Errorf("request = %s key=%q auth=%q", method, apiKey, auth)
	}
	if body != `{"ping":true}` || contentType != "application/json" {
		t.Errorf("body = type %q, %q", contentType, body)
	}
}

func TestJitteredWaitStaysWithinBounds(t *testing.T) {
	base := 5 * time.Second
	max := base + time.Duration(float64(base)*jitterShare)

	for _, fraction := range []float64{-1, 0, 0.25, 0.5, 1, 2} {
		wait := jitteredWait(base, fraction)
		if wait < base || wait > max {
			t.Errorf("jitteredWait(%s, %v) = %s, want within [%s, %s]", base, fraction, wait, base, max)
		}
	}
	if got := jitteredWait(base, 0); got != base {
		t.Errorf("jitteredWait at 0 = %s, want %s", got, base)
	}
	if got := jitteredWait(base, 1); got != max {
		t.Errorf("jitteredWait at 1 = %s, want %s", got, max)
	}
	if got := jitteredWait(0, 0.5); got != 0 {
		t.Errorf("jitteredWait(0) = %s, want 0", got)
	}
}

func TestRunnerDefaults(t *testing.T) {
	runner := New(nil, checks.NewRegistry(), 0, 0, quietLog())
	if runner.concurrency != defaultConcurrency {
		t.Errorf("default concurrency = %d, want %d", runner.concurrency, defaultConcurrency)
	}
	if runner.tick != defaultTick {
		t.Errorf("default tick = %s, want %s", runner.tick, defaultTick)
	}
}
