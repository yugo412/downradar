package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func monitorTestUser(t *testing.T, st *Store, role string) *User {
	t.Helper()
	user, err := st.CreateUser(context.Background(), uniqueTestEmail(), "Monitor Owner", role, "h")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteUser(context.Background(), user.ID) })
	return user
}

func cleanupMonitorSlug(t *testing.T, st *Store, slug string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `delete from services where slug = $1`, slug)
	})
}

func monitorServiceID(t *testing.T, st *Store, slug string) int64 {
	t.Helper()
	var id int64
	if err := st.pool.QueryRow(context.Background(),
		`select id from services where slug = $1`, slug).Scan(&id); err != nil {
		t.Fatalf("read service %s: %v", slug, err)
	}
	return id
}

func monitorComponentIDs(t *testing.T, st *Store, slug string) map[string]int64 {
	t.Helper()
	rows, err := st.pool.Query(context.Background(), `
		select c.source_id, c.id
		from components c
		join services s on s.id = c.service_id
		where s.slug = $1`, slug)
	if err != nil {
		t.Fatalf("read components: %v", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var sourceID string
		var id int64
		if err := rows.Scan(&sourceID, &id); err != nil {
			t.Fatalf("scan component: %v", err)
		}
		out[sourceID] = id
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("components rows: %v", err)
	}
	return out
}

func TestCreateMonitorStoresTheServiceAndChecks(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	name := uniqueName("monitor site")
	slug, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:                name,
		Visibility:          VisibilityPublic,
		PollIntervalSeconds: 1800,
		Components: []MonitorComponentInput{
			{Name: "Home", URL: "https://example.com/"},
			{Name: "API", URL: "https://api.example.com/health", TimeoutMS: 5000},
		},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	var (
		kind, status, visibility, url, profile string
		active, paused                         bool
		pollSeconds, activeSeconds             int
		ownerID                                int64
		nextPollAt                             *time.Time
	)
	err = st.pool.QueryRow(ctx, `
		select kind, status, visibility, coalesce(url, ''), coalesce(profile, ''),
		       active, paused, poll_interval_seconds, active_interval_seconds, owner_id, next_poll_at
		from services where slug = $1`, slug,
	).Scan(&kind, &status, &visibility, &url, &profile,
		&active, &paused, &pollSeconds, &activeSeconds, &ownerID, &nextPollAt)
	if err != nil {
		t.Fatalf("read service: %v", err)
	}
	if kind != ServiceKindMonitor {
		t.Errorf("kind = %q, want monitor", kind)
	}
	if status != string(StatusPublished) || !active || paused {
		t.Errorf("status/active/paused = %s/%v/%v, want published/true/false", status, active, paused)
	}
	if visibility != VisibilityPublic {
		t.Errorf("visibility = %q, want public", visibility)
	}
	if url != "https://example.com/" {
		t.Errorf("url = %q, want the first component's url", url)
	}
	if profile != "" {
		t.Errorf("profile = %q, want empty for a monitor", profile)
	}
	if pollSeconds != 1800 || activeSeconds != MonitorActiveIntervalSeconds {
		t.Errorf("intervals = %d/%d, want 1800/%d", pollSeconds, activeSeconds, MonitorActiveIntervalSeconds)
	}
	if ownerID != owner.ID {
		t.Errorf("owner = %d, want %d", ownerID, owner.ID)
	}
	if nextPollAt == nil {
		t.Error("next_poll_at is null, want the monitor due for its first check")
	}

	rows, err := st.pool.Query(ctx, `
		select c.source_id, c.name, c.position, c.active, cc.kind, cc.url, cc.timeout_ms
		from components c
		join services s on s.id = c.service_id
		join component_checks cc on cc.component_id = c.id
		where s.slug = $1
		order by c.position`, slug)
	if err != nil {
		t.Fatalf("read checks: %v", err)
	}
	defer rows.Close()
	type wantComponent struct {
		source, name, kind, url string
		position, timeout       int
	}
	want := []wantComponent{
		{"c1", "Home", CheckKindHTTP, "https://example.com/", 1, DefaultMonitorCheckTimeoutMS},
		{"c2", "API", CheckKindHTTP, "https://api.example.com/health", 2, 5000},
	}
	i := 0
	for rows.Next() {
		var source, componentName, checkKind, checkURL string
		var position, timeout int
		var componentActive bool
		if err := rows.Scan(&source, &componentName, &position, &componentActive, &checkKind, &checkURL, &timeout); err != nil {
			t.Fatalf("scan check: %v", err)
		}
		if i >= len(want) {
			t.Fatalf("more components than expected")
		}
		w := want[i]
		if source != w.source || componentName != w.name || position != w.position ||
			checkKind != w.kind || checkURL != w.url || timeout != w.timeout || !componentActive {
			t.Errorf("component %d = %s/%s/%d/%v/%s/%s/%d, want %+v",
				i, source, componentName, position, componentActive, checkKind, checkURL, timeout, w)
		}
		i++
	}
	if i != len(want) {
		t.Fatalf("components = %d, want %d", i, len(want))
	}

	serviceID := monitorServiceID(t, st, slug)
	if got := countRows(t, st, `select count(*) from component_state cs join components c on c.id = cs.component_id where c.service_id = $1`, serviceID); got != 0 {
		t.Errorf("component_state rows = %d, want none before the first check", got)
	}
	if got := countRows(t, st, `select count(*) from service_state where service_id = $1`, serviceID); got != 0 {
		t.Errorf("service_state rows = %d, want none before the first check", got)
	}
}

// A monitor defaults to private and to the shortest offered cadence.
func TestCreateMonitorDefaults(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	slug, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("private monitor"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://private.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	var visibility string
	var pollSeconds int
	if err := st.pool.QueryRow(ctx,
		`select visibility, poll_interval_seconds from services where slug = $1`, slug,
	).Scan(&visibility, &pollSeconds); err != nil {
		t.Fatalf("read service: %v", err)
	}
	if visibility != VisibilityPrivate {
		t.Errorf("visibility = %q, want private", visibility)
	}
	if pollSeconds != DefaultMonitorIntervalSeconds {
		t.Errorf("interval = %d, want %d", pollSeconds, DefaultMonitorIntervalSeconds)
	}
}

func TestCreateMonitorUsesConfiguredDefaultInterval(t *testing.T) {
	st := integrationStoreWith(t, Options{MonitorDefaultIntervalSeconds: 1800})
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	if got := st.MonitorDefaultIntervalSeconds(); got != 1800 {
		t.Errorf("configured default = %d, want 1800", got)
	}

	slug, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("configured default monitor"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://configured-default.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	var pollSeconds, activeSeconds int
	if err := st.pool.QueryRow(ctx, `
		select poll_interval_seconds, active_interval_seconds
		from services where slug = $1`, slug,
	).Scan(&pollSeconds, &activeSeconds); err != nil {
		t.Fatalf("read intervals: %v", err)
	}
	if pollSeconds != 1800 || activeSeconds != MonitorActiveIntervalSeconds {
		t.Errorf("intervals = %d/%d, want 1800/%d", pollSeconds, activeSeconds, MonitorActiveIntervalSeconds)
	}
}

// An interval outside the normal picker is not a useful deployment default; the
// store falls back to the built-in quiet default instead of refusing every create.
func TestInvalidConfiguredDefaultFallsBack(t *testing.T) {
	st := integrationStoreWith(t, Options{MonitorDefaultIntervalSeconds: 123})
	if got := st.MonitorDefaultIntervalSeconds(); got != DefaultMonitorIntervalSeconds {
		t.Errorf("invalid configured default = %d, want fallback %d", got, DefaultMonitorIntervalSeconds)
	}
}

func TestMonitorLimitsAreEnforcedAndStaffAreUncapped(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	if err := st.SetUserLimits(ctx, owner.ID, map[string]int{
		LimitMonitor:          1,
		LimitMonitorComponent: 2,
	}); err != nil {
		t.Fatalf("SetUserLimits: %v", err)
	}

	first, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("limited"),
		Components: []MonitorComponentInput{{Name: "A", URL: "https://a.example.com/"}, {Name: "B", URL: "https://b.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, first)

	if _, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("over limit"),
		Components: []MonitorComponentInput{{Name: "A", URL: "https://a.example.com/"}},
	}); !errors.Is(err, ErrMonitorLimit) {
		t.Errorf("second monitor = %v, want ErrMonitorLimit", err)
	}

	if _, err := st.AddMonitorComponent(ctx, Viewer{UserID: owner.ID}, first,
		MonitorComponentInput{Name: "C", URL: "https://c.example.com/"}); !errors.Is(err, ErrMonitorComponentLimit) {
		t.Errorf("third component = %v, want ErrMonitorComponentLimit", err)
	}

	// Staff are not held to the account limits.
	staff := monitorTestUser(t, st, "admin")
	if err := st.SetUserLimits(ctx, staff.ID, map[string]int{
		LimitMonitor:          0,
		LimitMonitorComponent: 0,
	}); err != nil {
		t.Fatalf("SetUserLimits staff: %v", err)
	}
	staffViewer := Viewer{UserID: staff.ID, IsStaff: true}
	for i := 0; i < 2; i++ {
		slug, err := st.CreateMonitor(ctx, staffViewer, NewMonitor{
			Name: uniqueName("staff monitor"),
			Components: []MonitorComponentInput{
				{Name: "A", URL: "https://a.example.com/"},
				{Name: "B", URL: "https://b.example.com/"},
				{Name: "C", URL: "https://c.example.com/"},
			},
		})
		if err != nil {
			t.Fatalf("staff CreateMonitor %d: %v", i, err)
		}
		cleanupMonitorSlug(t, st, slug)
	}

	// A deleted monitor no longer counts against the limit.
	if err := st.DeleteMonitor(ctx, Viewer{UserID: owner.ID}, first); err != nil {
		t.Fatalf("DeleteMonitor: %v", err)
	}
	again, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("after delete"),
		Components: []MonitorComponentInput{{Name: "A", URL: "https://a.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor after delete: %v", err)
	}
	cleanupMonitorSlug(t, st, again)
}

func TestMonitorValidationRefusesBadInput(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}
	goodComponent := MonitorComponentInput{Name: "Home", URL: "https://example.com/"}

	cases := []struct {
		name string
		in   NewMonitor
		want error
	}{
		{"missing owner", NewMonitor{Name: "x", Components: []MonitorComponentInput{goodComponent}}, ErrMonitorOwner},
		{"empty name", NewMonitor{Visibility: VisibilityPublic, Components: []MonitorComponentInput{goodComponent}}, ErrMonitorName},
		{"bad visibility", NewMonitor{Name: "x", Visibility: "friends", Components: []MonitorComponentInput{goodComponent}}, ErrMonitorVisibility},
		{"short interval", NewMonitor{Name: "x", PollIntervalSeconds: 120, Components: []MonitorComponentInput{goodComponent}}, ErrMonitorInterval},
		{"odd interval", NewMonitor{Name: "x", PollIntervalSeconds: 3000, Components: []MonitorComponentInput{goodComponent}}, ErrMonitorInterval},
		{"old five minute interval", NewMonitor{Name: "x", PollIntervalSeconds: 300, Components: []MonitorComponentInput{goodComponent}}, ErrMonitorInterval},
		{"old ten minute interval", NewMonitor{Name: "x", PollIntervalSeconds: 600, Components: []MonitorComponentInput{goodComponent}}, ErrMonitorInterval},
		{"no components", NewMonitor{Name: "x"}, ErrMonitorNeedsComponent},
		{"empty component name", NewMonitor{Name: "x", Components: []MonitorComponentInput{{URL: "https://example.com/"}}}, ErrMonitorComponent},
		{"empty component url", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home"}}}, ErrMonitorComponent},
		{"unknown check kind", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "https://example.com/", Kind: "ssl"}}}, ErrMonitorComponent},
		{"unsupported scheme", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "ftp://example.com/"}}}, ErrMonitorURL},
		{"loopback target", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "http://127.0.0.1/"}}}, ErrMonitorURL},
		{"metadata target", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "http://169.254.169.254/"}}}, ErrMonitorURL},
		{"credentials in url", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "https://user:pass@example.com/"}}}, ErrMonitorURL},
		{"internal host", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "http://plant.internal/"}}}, ErrMonitorURL},
		{"overlong url", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "https://example.com/" + strings.Repeat("a", 3000)}}}, ErrMonitorURL},
		{"timeout too large", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "https://example.com/", TimeoutMS: MaxMonitorCheckTimeoutMS + 1}}}, ErrMonitorCheckTimeout},
		{"negative timeout", NewMonitor{Name: "x", Components: []MonitorComponentInput{{Name: "Home", URL: "https://example.com/", TimeoutMS: -1}}}, ErrMonitorCheckTimeout},
		{"duplicate target", NewMonitor{Name: "x", Components: []MonitorComponentInput{goodComponent, {Name: "Again", URL: "https://example.com/"}}}, ErrMonitorTargetTaken},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			actor := viewer
			if tc.want == ErrMonitorOwner {
				actor = Viewer{}
			}
			_, err := st.CreateMonitor(ctx, actor, tc.in)
			if !errors.Is(err, tc.want) {
				t.Errorf("CreateMonitor = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestMonitorSlugsAvoidReservedPathsAndExistingRows(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	about, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:       "About",
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://about.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor About: %v", err)
	}
	cleanupMonitorSlug(t, st, about)
	if about == "about" || reservedServiceSlugs[about] {
		t.Errorf("slug = %q, want a non-reserved slug", about)
	}

	servicesSlug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:       "Services",
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://services.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor Services: %v", err)
	}
	cleanupMonitorSlug(t, st, servicesSlug)
	if servicesSlug == "services" || reservedServiceSlugs[servicesSlug] {
		t.Errorf("slug = %q, want a non-reserved slug", servicesSlug)
	}

	base := uniqueName("same monitor")
	first, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:       base,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://same1.example.com/"}},
	})
	if err != nil {
		t.Fatalf("first CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, first)
	second, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:       base,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://same2.example.com/"}},
	})
	if err != nil {
		t.Fatalf("second CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, second)
	if second != first+"-2" {
		t.Errorf("second slug = %q, want %q", second, first+"-2")
	}

	taken := Slugify(uniqueName("taken"))
	testService(t, st, taken)
	next, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:       taken,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://taken.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor over taken slug: %v", err)
	}
	cleanupMonitorSlug(t, st, next)
	if want := taken + "-2"; next != want {
		t.Errorf("slug over a taken one = %q, want %q", next, want)
	}
}

func TestMonitorDueUsesNormalIntervalUnlessAnIssue(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:                uniqueName("cadence monitor"),
		PollIntervalSeconds: 900,
		Components:          []MonitorComponentInput{{Name: "Home", URL: "https://cadence.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)
	serviceID := monitorServiceID(t, st, slug)
	componentID := monitorComponentIDs(t, st, slug)["c1"]

	checkedAt := time.Now().UTC().Truncate(time.Second)
	if _, err := st.ApplyMonitorResults(ctx, serviceID, checkedAt, []MonitorCheckResult{{
		ComponentID: componentID, Status: adapters.HealthOK, OK: true, HTTPStatus: 200,
	}}); err != nil {
		t.Fatalf("ApplyMonitorResults OK: %v", err)
	}

	notYet, err := st.DueMonitors(ctx, checkedAt.Add(899*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors healthy before 15 minutes: %v", err)
	}
	if monitorInDue(notYet, slug) != nil {
		t.Error("a healthy monitor was due before its normal interval")
	}
	dueHealthy, err := st.DueMonitors(ctx, checkedAt.Add(901*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors healthy after 15 minutes: %v", err)
	}
	if monitorInDue(dueHealthy, slug) == nil {
		t.Error("a healthy monitor was not due after its normal interval")
	}
	claimed, err := st.ClaimDueMonitors(ctx, checkedAt.Add(901*time.Second))
	if err != nil {
		t.Fatalf("ClaimDueMonitors healthy: %v", err)
	}
	healthyClaim := monitorInDue(claimed, slug)
	if healthyClaim == nil || healthyClaim.NextPollAt == nil {
		t.Fatalf("healthy claim = %+v, want next_poll_at", healthyClaim)
	}
	if diff := healthyClaim.NextPollAt.Sub(checkedAt.Add(1801 * time.Second)); diff < -time.Second || diff > time.Second {
		t.Errorf("healthy next_poll_at = %s, want about %s", healthyClaim.NextPollAt, checkedAt.Add(1801*time.Second))
	}

	issueAt := checkedAt.Add(20 * time.Minute)
	if _, err := st.ApplyMonitorResults(ctx, serviceID, issueAt, []MonitorCheckResult{{
		ComponentID: componentID, Status: adapters.HealthMajor, OK: true, HTTPStatus: 500,
	}}); err != nil {
		t.Fatalf("ApplyMonitorResults major: %v", err)
	}
	notYet, err = st.DueMonitors(ctx, issueAt.Add(299*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors issue before 5 minutes: %v", err)
	}
	if monitorInDue(notYet, slug) != nil {
		t.Error("a monitor with an issue was due before its active interval")
	}
	dueIssue, err := st.DueMonitors(ctx, issueAt.Add(301*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors issue after 5 minutes: %v", err)
	}
	if monitorInDue(dueIssue, slug) == nil {
		t.Error("a monitor with an issue was not due after its active interval")
	}
	claimed, err = st.ClaimDueMonitors(ctx, issueAt.Add(301*time.Second))
	if err != nil {
		t.Fatalf("ClaimDueMonitors issue: %v", err)
	}
	issueClaim := monitorInDue(claimed, slug)
	if issueClaim == nil || issueClaim.NextPollAt == nil {
		t.Fatalf("issue claim = %+v, want next_poll_at", issueClaim)
	}
	if diff := issueClaim.NextPollAt.Sub(issueAt.Add(601 * time.Second)); diff < -time.Second || diff > time.Second {
		t.Errorf("issue next_poll_at = %s, want about %s", issueClaim.NextPollAt, issueAt.Add(601*time.Second))
	}
}

func TestMonitorIsExcludedFromStatusPagePaths(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:       uniqueName("isolated monitor"),
		Visibility: VisibilityPublic,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://isolated.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)
	serviceID := monitorServiceID(t, st, slug)

	pages, err := st.Services(ctx)
	if err != nil {
		t.Fatalf("Services: %v", err)
	}
	for _, page := range pages {
		if page.Slug == slug {
			t.Errorf("Services includes monitor %s", slug)
		}
	}

	pending, err := st.PendingDetection(ctx)
	if err != nil {
		t.Fatalf("PendingDetection: %v", err)
	}
	for _, row := range pending {
		if row.Slug == slug {
			t.Errorf("PendingDetection includes monitor %s", slug)
		}
	}

	profile := "statuspage-v2"
	if err := st.UpdateService(ctx, slug, ServicePatch{Profile: &profile}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateService on a monitor = %v, want ErrNotFound", err)
	}
	if err := st.SetDetectedProfile(ctx, serviceID, "statuspage-v2", 300, 60); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetDetectedProfile on a monitor = %v, want ErrNotFound", err)
	}
	if err := st.ResetDetectionAttempts(ctx, serviceID); !errors.Is(err, ErrNotFound) {
		t.Errorf("ResetDetectionAttempts on a monitor = %v, want ErrNotFound", err)
	}
	if _, _, err := st.ParkDetection(ctx, serviceID, "no adapter"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ParkDetection on a monitor = %v, want ErrNotFound", err)
	}
	if _, err := st.ApplyReport(ctx, serviceID, reportWith(adapters.HealthOK)); !errors.Is(err, ErrNotMonitor) {
		t.Errorf("ApplyReport on a monitor = %v, want ErrNotMonitor", err)
	}

	var kind, status, profileValue string
	var active, paused bool
	if err := st.pool.QueryRow(ctx, `
		select kind, status, coalesce(profile, ''), active, paused from services where id = $1`, serviceID,
	).Scan(&kind, &status, &profileValue, &active, &paused); err != nil {
		t.Fatalf("read monitor row: %v", err)
	}
	if kind != ServiceKindMonitor || status != string(StatusPublished) || profileValue != "" || !active || paused {
		t.Errorf("monitor row changed by status-page actions: kind=%s status=%s profile=%q active=%v paused=%v",
			kind, status, profileValue, active, paused)
	}
	if got := countRows(t, st, `select count(*) from poll_runs where service_id = $1`, serviceID); got != 0 {
		t.Errorf("poll_runs written by detection = %d, want 0", got)
	}
	if got := countRows(t, st, `select count(*) from status_events where service_id = $1`, serviceID); got != 0 {
		t.Errorf("status_events written by status-page paths = %d, want 0", got)
	}

	// Summaries belong to official status pages; the store refuses to store one
	// for a monitor and no read attaches it.
	if err := st.SaveGeneratedSummary(ctx, serviceID, "summary text", "model", "hash", time.Now().UTC()); err != nil {
		t.Fatalf("SaveGeneratedSummary: %v", err)
	}
	if got := countRows(t, st, `select count(*) from service_summaries where service_id = $1`, serviceID); got != 0 {
		t.Errorf("service_summaries rows = %d, want 0 for a monitor", got)
	}
	detail, err := st.GetVendor(ctx, slug, viewer)
	if err != nil {
		t.Fatalf("GetVendor: %v", err)
	}
	if detail.GeneratedSummary != nil {
		t.Errorf("GeneratedSummary = %+v, want none for a monitor", detail.GeneratedSummary)
	}
	if detail.Kind != ServiceKindMonitor {
		t.Errorf("detail.Kind = %q, want monitor", detail.Kind)
	}
}

func TestMonitorComponentLifecycleAndChecks(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name:                uniqueName("lifecycle monitor"),
		Visibility:          VisibilityPublic,
		PollIntervalSeconds: 900,
		Components: []MonitorComponentInput{
			{Name: "Home", URL: "https://home.example.com/"},
			{Name: "API", URL: "https://api.example.com/health"},
		},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)
	serviceID := monitorServiceID(t, st, slug)
	componentIDs := monitorComponentIDs(t, st, slug)
	if len(componentIDs) != 2 {
		t.Fatalf("components = %v, want two", componentIDs)
	}

	due, err := st.DueMonitors(ctx, time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors: %v", err)
	}
	var dueMonitor *DueMonitor
	for i := range due {
		if due[i].Slug == slug {
			dueMonitor = &due[i]
		}
	}
	if dueMonitor == nil {
		t.Fatalf("DueMonitors does not contain %s", slug)
	}
	if len(dueMonitor.Components) != 2 || dueMonitor.Components[0].URL != "https://home.example.com/" {
		t.Errorf("due components = %+v", dueMonitor.Components)
	}
	if dueMonitor.PollIntervalSeconds != 900 {
		t.Errorf("interval = %d, want 900", dueMonitor.PollIntervalSeconds)
	}

	checkedAt := time.Now().UTC().Truncate(time.Second)
	results := []MonitorCheckResult{
		{ComponentID: componentIDs["c1"], Status: adapters.HealthOK, OK: true, HTTPStatus: 200, DurationMS: 40},
		{ComponentID: componentIDs["c2"], Status: adapters.HealthMajor, OK: true, HTTPStatus: 503, DurationMS: 90},
	}
	changed, err := st.ApplyMonitorResults(ctx, serviceID, checkedAt, results)
	if err != nil {
		t.Fatalf("ApplyMonitorResults: %v", err)
	}
	if !changed {
		t.Error("first check did not report a change")
	}

	var serviceState string
	var serviceChangedAt time.Time
	if err := st.pool.QueryRow(ctx, `
		select ss.status, ss.changed_at
		from service_state ss where ss.service_id = $1`, serviceID,
	).Scan(&serviceState, &serviceChangedAt); err != nil {
		t.Fatalf("read service_state: %v", err)
	}
	if serviceState != string(adapters.HealthMajor) {
		t.Errorf("service state = %q, want major (the worst component)", serviceState)
	}
	if !serviceChangedAt.Equal(checkedAt) {
		t.Errorf("service changed_at = %s, want %s", serviceChangedAt, checkedAt)
	}
	if got := countRows(t, st, `
		select count(*) from status_events
		where service_id = $1 and component_id is null and status = 'major'`, serviceID); got != 1 {
		t.Errorf("service events = %d, want 1", got)
	}
	if got := countRows(t, st, `
		select count(*) from status_events
		where service_id = $1 and component_id is not null`, serviceID); got != 2 {
		t.Errorf("component events = %d, want 2", got)
	}

	var lastPolled *time.Time
	var nextPoll *time.Time
	if err := st.pool.QueryRow(ctx, `
		select last_polled_at, next_poll_at from services where id = $1`, serviceID,
	).Scan(&lastPolled, &nextPoll); err != nil {
		t.Fatalf("read schedule: %v", err)
	}
	if lastPolled == nil || !lastPolled.Equal(checkedAt) {
		t.Errorf("last_polled_at = %v, want %s", lastPolled, checkedAt)
	}
	if nextPoll != nil {
		t.Errorf("next_poll_at = %v, want null", nextPoll)
	}

	runs, err := st.RecentPollRuns(ctx, slug, 10)
	if err != nil {
		t.Fatalf("RecentPollRuns: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("poll runs = %d, want one per component", len(runs))
	}
	for _, run := range runs {
		if run.ComponentID == nil {
			t.Errorf("poll run %d has no component id", run.ID)
		}
		if run.Component == "" {
			t.Errorf("poll run %d has no component name", run.ID)
		}
	}

	// Not due before the interval, due once it passes.
	notYet, err := st.DueMonitors(ctx, checkedAt.Add(299*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors before interval: %v", err)
	}
	for _, m := range notYet {
		if m.Slug == slug {
			t.Errorf("monitor due before its interval")
		}
	}
	again, err := st.DueMonitors(ctx, checkedAt.Add(301*time.Second))
	if err != nil {
		t.Fatalf("DueMonitors after interval: %v", err)
	}
	foundDue := false
	for _, m := range again {
		if m.Slug == slug {
			foundDue = true
		}
	}
	if !foundDue {
		t.Error("monitor not due after its interval")
	}

	// The same states again change nothing, but each check still logs its run.
	changed, err = st.ApplyMonitorResults(ctx, serviceID, checkedAt.Add(time.Minute), results)
	if err != nil {
		t.Fatalf("second ApplyMonitorResults: %v", err)
	}
	if changed {
		t.Error("unchanged checks reported a change")
	}
	if got := countRows(t, st, `select count(*) from status_events where service_id = $1`, serviceID); got != 3 {
		t.Errorf("events after unchanged poll = %d, want 3", got)
	}
	if got := countRows(t, st, `select count(*) from poll_runs where service_id = $1`, serviceID); got != 4 {
		t.Errorf("poll runs after second check = %d, want 4", got)
	}

	// Removing a component keeps its row, state and history, and the runner
	// stops seeing it; the last component cannot be removed on its own.
	if err := st.RemoveMonitorComponent(ctx, viewer, slug, "c2"); err != nil {
		t.Fatalf("RemoveMonitorComponent: %v", err)
	}
	var apiActive bool
	if err := st.pool.QueryRow(ctx,
		`select active from components where id = $1`, componentIDs["c2"]).Scan(&apiActive); err != nil {
		t.Fatalf("read removed component: %v", err)
	}
	if apiActive {
		t.Error("removed component is still active")
	}
	if got := countRows(t, st, `
		select count(*) from component_state where component_id = $1 and status = 'major'`,
		componentIDs["c2"]); got != 1 {
		t.Errorf("removed component state rows = %d, want history kept", got)
	}
	if got := countRows(t, st, `
		select count(*) from status_events where component_id = $1`, componentIDs["c2"]); got != 1 {
		t.Errorf("removed component events = %d, want history kept", got)
	}
	if err := st.RemoveMonitorComponent(ctx, viewer, slug, "c1"); !errors.Is(err, ErrMonitorNeedsComponent) {
		t.Errorf("removing the last component = %v, want ErrMonitorNeedsComponent", err)
	}

	dueAfter, err := st.DueMonitors(ctx, checkedAt.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("DueMonitors after removal: %v", err)
	}
	for _, m := range dueAfter {
		if m.Slug != slug {
			continue
		}
		if len(m.Components) != 1 || m.Components[0].SourceID != "c1" {
			t.Errorf("due components after removal = %+v, want only c1", m.Components)
		}
	}

	// A new component gets a fresh id rather than taking the removed one's.
	added, err := st.AddMonitorComponent(ctx, viewer, slug,
		MonitorComponentInput{Name: "Docs", URL: "https://docs.example.com/"})
	if err != nil {
		t.Fatalf("AddMonitorComponent: %v", err)
	}
	if added != "c3" {
		t.Errorf("new component id = %q, want c3", added)
	}
	if _, err := st.AddMonitorComponent(ctx, viewer, slug,
		MonitorComponentInput{Name: "Duplicate", URL: "https://home.example.com/"}); !errors.Is(err, ErrMonitorTargetTaken) {
		t.Errorf("duplicate target = %v, want ErrMonitorTargetTaken", err)
	}
	if err := st.UpdateMonitorComponent(ctx, viewer, slug, "c1", MonitorComponentInput{
		Name: "Homepage", URL: "https://home.example.com/new", TimeoutMS: 5000,
	}); err != nil {
		t.Fatalf("UpdateMonitorComponent: %v", err)
	}
	var updatedName, updatedURL string
	var updatedTimeout int
	if err := st.pool.QueryRow(ctx, `
		select c.name, cc.url, cc.timeout_ms
		from components c join component_checks cc on cc.component_id = c.id
		where c.id = $1`, componentIDs["c1"]).Scan(&updatedName, &updatedURL, &updatedTimeout); err != nil {
		t.Fatalf("read updated component: %v", err)
	}
	if updatedName != "Homepage" || updatedURL != "https://home.example.com/new" || updatedTimeout != 5000 {
		t.Errorf("updated component = %s/%s/%d", updatedName, updatedURL, updatedTimeout)
	}
	if err := st.UpdateMonitorComponent(ctx, viewer, slug, "c1", MonitorComponentInput{
		Name: "Homepage", URL: "https://docs.example.com/",
	}); !errors.Is(err, ErrMonitorTargetTaken) {
		t.Errorf("update to a taken target = %v, want ErrMonitorTargetTaken", err)
	}
	if err := st.UpdateMonitorComponent(ctx, viewer, slug, "c1", MonitorComponentInput{
		Name: "Homepage", URL: "https://home.example.com/new", TimeoutMS: MaxMonitorCheckTimeoutMS + 1,
	}); !errors.Is(err, ErrMonitorCheckTimeout) {
		t.Errorf("update with a large timeout = %v, want ErrMonitorCheckTimeout", err)
	}
}

func TestMonitorUpdateAndDeleteAreOwnerScoped(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	other := monitorTestUser(t, st, "subscriber")
	ownerViewer := Viewer{UserID: owner.ID}
	otherViewer := Viewer{UserID: other.ID}

	slug, err := st.CreateMonitor(ctx, ownerViewer, NewMonitor{
		Name:       uniqueName("owned monitor"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://owned.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)
	serviceID := monitorServiceID(t, st, slug)

	statusPageSlug := uniqueName("status page")
	testService(t, st, statusPageSlug)

	newName := uniqueName("renamed monitor")
	public := VisibilityPublic
	interval := 900
	if err := st.UpdateMonitor(ctx, otherViewer, slug, MonitorPatch{Name: &newName}); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-owner UpdateMonitor = %v, want ErrNotFound", err)
	}
	if err := st.UpdateMonitor(ctx, ownerViewer, slug, MonitorPatch{
		Name: &newName, Visibility: &public, PollIntervalSeconds: &interval,
	}); err != nil {
		t.Fatalf("UpdateMonitor: %v", err)
	}
	var storedName, storedVisibility string
	var storedInterval, storedActiveInterval int
	if err := st.pool.QueryRow(ctx, `
		select name, visibility, poll_interval_seconds, active_interval_seconds
		from services where id = $1`, serviceID,
	).Scan(&storedName, &storedVisibility, &storedInterval, &storedActiveInterval); err != nil {
		t.Fatalf("read updated monitor: %v", err)
	}
	if storedName != newName || storedVisibility != VisibilityPublic ||
		storedInterval != 900 || storedActiveInterval != MonitorActiveIntervalSeconds {
		t.Errorf("updated monitor = %s/%s/%d/%d", storedName, storedVisibility, storedInterval, storedActiveInterval)
	}

	badVisibility := "friends"
	if err := st.UpdateMonitor(ctx, ownerViewer, slug, MonitorPatch{Visibility: &badVisibility}); !errors.Is(err, ErrMonitorVisibility) {
		t.Errorf("bad visibility = %v, want ErrMonitorVisibility", err)
	}
	badInterval := 123
	if err := st.UpdateMonitor(ctx, ownerViewer, slug, MonitorPatch{PollIntervalSeconds: &badInterval}); !errors.Is(err, ErrMonitorInterval) {
		t.Errorf("bad interval = %v, want ErrMonitorInterval", err)
	}
	if err := st.UpdateMonitor(ctx, ownerViewer, statusPageSlug, MonitorPatch{Name: &newName}); !errors.Is(err, ErrNotMonitor) {
		t.Errorf("UpdateMonitor on a status page = %v, want ErrNotMonitor", err)
	}

	if _, err := st.AddMonitorComponent(ctx, otherViewer, slug,
		MonitorComponentInput{Name: "Other", URL: "https://other.example.com/"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-owner AddMonitorComponent = %v, want ErrNotFound", err)
	}
	if err := st.UpdateMonitorComponent(ctx, otherViewer, slug, "c1",
		MonitorComponentInput{Name: "Other", URL: "https://other.example.com/"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-owner UpdateMonitorComponent = %v, want ErrNotFound", err)
	}
	if err := st.RemoveMonitorComponent(ctx, otherViewer, slug, "c1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-owner RemoveMonitorComponent = %v, want ErrNotFound", err)
	}
	if err := st.DeleteMonitor(ctx, otherViewer, slug); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-owner DeleteMonitor = %v, want ErrNotFound", err)
	}

	if err := st.DeleteMonitor(ctx, ownerViewer, slug); err != nil {
		t.Fatalf("DeleteMonitor: %v", err)
	}
	var active bool
	if err := st.pool.QueryRow(ctx, `select active from services where id = $1`, serviceID).Scan(&active); err != nil {
		t.Fatalf("read deleted monitor: %v", err)
	}
	if active {
		t.Error("deleted monitor is still active")
	}
	if got := countRows(t, st, `select count(*) from components where service_id = $1`, serviceID); got != 1 {
		t.Errorf("components after delete = %d, want history kept", got)
	}
	if _, err := st.GetVendor(ctx, slug, ownerViewer); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetVendor after delete = %v, want ErrNotFound", err)
	}
}

func TestMonitorVisibilityAndPublicReads(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	other := monitorTestUser(t, st, "subscriber")
	ownerViewer := Viewer{UserID: owner.ID}

	privateSlug, err := st.CreateMonitor(ctx, ownerViewer, NewMonitor{
		Name:       uniqueName("private read"),
		Visibility: VisibilityPrivate,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://private-read.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor private: %v", err)
	}
	cleanupMonitorSlug(t, st, privateSlug)

	publicSlug, err := st.CreateMonitor(ctx, ownerViewer, NewMonitor{
		Name:       uniqueName("public read"),
		Visibility: VisibilityPublic,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://public-read.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor public: %v", err)
	}
	cleanupMonitorSlug(t, st, publicSlug)

	vendors, err := st.ListVendors(ctx)
	if err != nil {
		t.Fatalf("ListVendors: %v", err)
	}
	foundPublic, foundPrivate := false, false
	for _, v := range vendors {
		if v.Slug == privateSlug {
			foundPrivate = true
		}
		if v.Slug == publicSlug {
			foundPublic = true
			if v.Kind != ServiceKindMonitor {
				t.Errorf("public monitor kind = %q, want monitor", v.Kind)
			}
		}
	}
	if foundPrivate {
		t.Errorf("private monitor %s is in the public list", privateSlug)
	}
	if !foundPublic {
		t.Errorf("public monitor %s is missing from the public list", publicSlug)
	}

	if _, err := st.GetVendor(ctx, privateSlug, Public()); !errors.Is(err, ErrNotFound) {
		t.Errorf("public read of private monitor = %v, want ErrNotFound", err)
	}
	if _, err := st.GetVendor(ctx, privateSlug, Viewer{UserID: other.ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user read of private monitor = %v, want ErrNotFound", err)
	}
	if _, err := st.GetVendor(ctx, privateSlug, ownerViewer); err != nil {
		t.Errorf("owner read of private monitor: %v", err)
	}
	if _, err := st.GetVendor(ctx, publicSlug, Public()); err != nil {
		t.Errorf("public read of public monitor: %v", err)
	}

	detail, err := st.AdminGetService(ctx, publicSlug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if detail.Kind != ServiceKindMonitor {
		t.Errorf("AdminGetService kind = %q, want monitor", detail.Kind)
	}

	if _, err := st.ApplyMonitorResults(ctx, monitorServiceID(t, st, privateSlug), time.Now().UTC(), nil); err != nil {
		t.Fatalf("ApplyMonitorResults on private monitor: %v", err)
	}
}

func TestCreateUserWritesMonitorLimits(t *testing.T) {
	st := integrationStoreWith(t, Options{DefaultLimits: map[string]int{
		LimitAlert:            10,
		LimitMonitor:          7,
		LimitMonitorComponent: 3,
	}})
	ctx := context.Background()
	user, err := st.CreateUser(ctx, uniqueTestEmail(), "Monitor Limits", "subscriber", "h")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteUser(ctx, user.ID) })

	if got, ok, err := st.UserLimit(ctx, user.ID, LimitMonitor); err != nil || !ok || got != 7 {
		t.Errorf("monitor limit = %d (found %v, err %v), want 7", got, ok, err)
	}
	if got, ok, err := st.UserLimit(ctx, user.ID, LimitMonitorComponent); err != nil || !ok || got != 3 {
		t.Errorf("monitor component limit = %d (found %v, err %v), want 3", got, ok, err)
	}
}

// Two components may share a host as long as their URLs differ; an unsafe URL
// is refused when a component is added or edited as well as on creation.
func TestMonitorTargetValidation(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	slug, err := st.CreateMonitor(ctx, viewer, NewMonitor{
		Name: uniqueName("paths monitor"),
		Components: []MonitorComponentInput{
			{Name: "App", URL: "https://example.com/app"},
			{Name: "Docs", URL: "https://example.com/docs"},
		},
	})
	if err != nil {
		t.Fatalf("CreateMonitor with two paths on one host: %v", err)
	}
	cleanupMonitorSlug(t, st, slug)

	if _, err := st.AddMonitorComponent(ctx, viewer, slug, MonitorComponentInput{
		Name: "Local", URL: "http://127.0.0.1:8080/",
	}); !errors.Is(err, ErrMonitorURL) {
		t.Errorf("AddMonitorComponent with a loopback URL = %v, want ErrMonitorURL", err)
	}
	if err := st.UpdateMonitorComponent(ctx, viewer, slug, "c1", MonitorComponentInput{
		Name: "App", URL: "http://localhost/",
	}); !errors.Is(err, ErrMonitorURL) {
		t.Errorf("UpdateMonitorComponent with an internal URL = %v, want ErrMonitorURL", err)
	}
}
