package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func boolPointer(value bool) *bool { return &value }

func monitorAlertRows(t *testing.T, st *Store, serviceID int64) (subscriptions, channels, targets int) {
	t.Helper()
	subscriptions = countRows(t, st, `select count(*) from alert_subscriptions where service_id = $1`, serviceID)
	channels = countRows(t, st, `
		select count(*) from alert_channels c
		join alert_subscriptions a on a.id = c.subscription_id
		where a.service_id = $1`, serviceID)
	targets = countRows(t, st, `select count(*) from alert_targets where service_id = $1`, serviceID)
	return
}

func TestCreateMonitorCreatesDefaultOwnerEmailAlert(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	created, err := st.CreateMonitorWithResult(ctx, viewer, NewMonitor{
		Name:       uniqueName("default alert"),
		Visibility: VisibilityPrivate,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://default-alert.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)

	if !created.Alert.Created || created.Alert.Reason != "" {
		t.Errorf("alert result = %+v, want created with no reason", created.Alert)
	}
	if created.Alert.Channel != ChannelEmail || created.Alert.Email != owner.Email || created.Alert.Paused {
		t.Errorf("alert result = %+v, want active email to %s", created.Alert, owner.Email)
	}
	if created.Alert.ManagePath != "/alerts/"+created.Slug {
		t.Errorf("managePath = %q, want /alerts/%s", created.Alert.ManagePath, created.Slug)
	}
	if created.Alert.Limit != nil {
		t.Errorf("limit = %v, want nil when created", *created.Alert.Limit)
	}

	subs, channels, targets := monitorAlertRows(t, st, serviceID)
	if subs != 1 || channels != 1 || targets != 1 {
		t.Fatalf("alert rows = %d subscriptions, %d channels, %d targets; want 1/1/1", subs, channels, targets)
	}

	var (
		userID, subServiceID     int64
		eventKinds               []string
		kind, address, token     string
		pausedAt, unsubscribedAt *time.Time
		targetComponentID        *int64
		targetServiceID          int64
	)
	err = st.pool.QueryRow(ctx, `
		select a.user_id, a.service_id, a.event_kinds,
		       c.kind, c.address, c.token, c.paused_at, c.unsubscribed_at,
		       t.component_id, t.service_id
		from alert_subscriptions a
		join alert_channels c on c.subscription_id = a.id
		join alert_targets t on t.subscription_id = a.id
		where a.service_id = $1`, serviceID,
	).Scan(&userID, &subServiceID, &eventKinds, &kind, &address, &token,
		&pausedAt, &unsubscribedAt, &targetComponentID, &targetServiceID)
	if err != nil {
		t.Fatalf("read default alert: %v", err)
	}
	if userID != owner.ID || subServiceID != serviceID {
		t.Errorf("subscription owner/service = %d/%d, want %d/%d", userID, subServiceID, owner.ID, serviceID)
	}
	if len(eventKinds) != 1 || eventKinds[0] != EventStatus {
		t.Errorf("eventKinds = %v, want [status]", eventKinds)
	}
	if kind != ChannelEmail || address != owner.Email || token == "" {
		t.Errorf("channel = %q/%q token %q, want email to %s with a token", kind, address, token, owner.Email)
	}
	if pausedAt != nil || unsubscribedAt != nil {
		t.Errorf("channel state = paused %v unsubscribed %v, want active", pausedAt, unsubscribedAt)
	}
	if targetComponentID != nil || targetServiceID != serviceID {
		t.Errorf("target component/service = %v/%d, want nil/%d", targetComponentID, targetServiceID, serviceID)
	}

	tokenView, err := st.AlertByToken(ctx, token)
	if err != nil {
		t.Fatalf("AlertByToken: %v", err)
	}
	if tokenView.VendorSlug != created.Slug || tokenView.Email != owner.Email ||
		tokenView.UserID == nil || *tokenView.UserID != owner.ID {
		t.Errorf("token view = %+v, want owner alert on %s", tokenView, created.Slug)
	}

	detail, err := st.AdminGetService(ctx, created.Slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if detail.Alert == nil || detail.Alert.State != AlertActive ||
		len(detail.Alert.Channels) != 1 || detail.Alert.Channels[0] != ChannelEmail ||
		!detail.Alert.WholeService {
		t.Errorf("detail alert = %+v, want active email whole monitor", detail.Alert)
	}
}

func TestCreateMonitorCanOptOutOfDefaultAlert(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	created, err := st.CreateMonitorWithResult(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:        uniqueName("no default alert"),
		Components:  []MonitorComponentInput{{Name: "Home", URL: "https://no-default.example.com/"}},
		CreateAlert: boolPointer(false),
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)

	if created.Alert.Created || created.Alert.Reason != MonitorAlertDisabled {
		t.Errorf("alert result = %+v, want created=false reason=disabled", created.Alert)
	}
	if created.Alert.Channel != "" || created.Alert.Email != "" || created.Alert.Limit != nil {
		t.Errorf("alert result = %+v, want no channel/email/limit", created.Alert)
	}
	if created.Alert.ManagePath != "/alerts/"+created.Slug {
		t.Errorf("managePath = %q, want the alert page", created.Alert.ManagePath)
	}
	if subs, channels, targets := monitorAlertRows(t, st, serviceID); subs != 0 || channels != 0 || targets != 0 {
		t.Errorf("alert rows = %d/%d/%d, want none", subs, channels, targets)
	}

	detail, err := st.AdminGetService(ctx, created.Slug)
	if err != nil {
		t.Fatalf("AdminGetService: %v", err)
	}
	if detail.Alert == nil || detail.Alert.State != "none" || len(detail.Alert.Channels) != 0 {
		t.Errorf("detail alert = %+v, want state none and no channels", detail.Alert)
	}

	// Editing an existing monitor never backfills an alert.
	newName := uniqueName("no default alert edited")
	if err := st.UpdateMonitor(ctx, Viewer{UserID: owner.ID}, created.Slug, MonitorPatch{Name: &newName}); err != nil {
		t.Fatalf("UpdateMonitor: %v", err)
	}
	if subs, channels, targets := monitorAlertRows(t, st, serviceID); subs != 0 || channels != 0 || targets != 0 {
		t.Errorf("alert rows after editing opted-out monitor = %d/%d/%d, want none", subs, channels, targets)
	}
}

func TestCreateMonitorSkipsAlertGracefullyAtLimitAndStaffAreUncapped(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	if err := st.SetUserLimits(ctx, owner.ID, map[string]int{LimitAlert: 1}); err != nil {
		t.Fatalf("SetUserLimits: %v", err)
	}
	viewer := Viewer{UserID: owner.ID}

	first, err := st.CreateMonitorWithResult(ctx, viewer, NewMonitor{
		Name:       uniqueName("alert quota first"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://quota-one.example.com/"}},
	})
	if err != nil {
		t.Fatalf("first CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, first.Slug)
	if !first.Alert.Created {
		t.Fatalf("first alert = %+v, want created", first.Alert)
	}

	second, err := st.CreateMonitorWithResult(ctx, viewer, NewMonitor{
		Name:       uniqueName("alert quota second"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://quota-two.example.com/"}},
	})
	if err != nil {
		t.Fatalf("second CreateMonitorWithResult (at limit): %v", err)
	}
	cleanupMonitorSlug(t, st, second.Slug)
	if second.Alert.Created || second.Alert.Reason != MonitorAlertLimit {
		t.Errorf("second alert = %+v, want created=false reason=alert_limit", second.Alert)
	}
	if second.Alert.Limit == nil || *second.Alert.Limit != 1 {
		t.Errorf("second alert limit = %v, want 1", second.Alert.Limit)
	}
	secondID := monitorServiceID(t, st, second.Slug)
	if subs, channels, targets := monitorAlertRows(t, st, secondID); subs != 0 || channels != 0 || targets != 0 {
		t.Errorf("second monitor alert rows = %d/%d/%d, want none", subs, channels, targets)
	}
	var active bool
	if err := st.pool.QueryRow(ctx, `select active from services where id = $1`, secondID).Scan(&active); err != nil || !active {
		t.Errorf("second monitor active = %v (err %v), want created and active", active, err)
	}
	watched, err := st.WatchedServiceCount(ctx, owner.ID)
	if err != nil {
		t.Fatalf("WatchedServiceCount: %v", err)
	}
	if watched != 1 {
		t.Errorf("watched services = %d, want still 1 and never silently over the limit", watched)
	}

	// Staff are not held to the alert cap, even with a zero limit row.
	staff := monitorTestUser(t, st, "admin")
	if err := st.SetUserLimits(ctx, staff.ID, map[string]int{
		LimitAlert:   0,
		LimitMonitor: 0,
	}); err != nil {
		t.Fatalf("SetUserLimits staff: %v", err)
	}
	staffAlert, err := st.CreateMonitorWithResult(ctx, Viewer{UserID: staff.ID, IsStaff: true}, NewMonitor{
		Name:       uniqueName("staff alert uncapped"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://staff-quota.example.com/"}},
	})
	if err != nil {
		t.Fatalf("staff CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, staffAlert.Slug)
	if !staffAlert.Alert.Created || staffAlert.Alert.Email != staff.Email {
		t.Errorf("staff alert = %+v, want created email to %s", staffAlert.Alert, staff.Email)
	}
}

func TestCreateMonitorRollsBackWhenDefaultAlertWriteFails(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	email := fmt.Sprintf("zz-rollback-%d@example.com", time.Now().UnixNano())
	owner, err := st.CreateUser(ctx, email, "Rollback Owner", "subscriber", "h")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteUser(context.Background(), owner.ID) })

	if _, err := st.pool.Exec(ctx, `
		create or replace function zz_fail_monitor_alert() returns trigger as $$
		begin
			if new.address = '`+email+`' then
				raise exception 'forced alert write failure';
			end if;
			return new;
		end;
		$$ language plpgsql`); err != nil {
		t.Fatalf("create failure function: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		create trigger zz_fail_monitor_alert before insert on alert_channels
		for each row execute function zz_fail_monitor_alert()`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `drop trigger if exists zz_fail_monitor_alert on alert_channels`)
		_, _ = st.pool.Exec(context.Background(), `drop function if exists zz_fail_monitor_alert()`)
	})

	name := uniqueName("rollback alert failure")
	_, err = st.CreateMonitorWithResult(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       name,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://rollback-alert.example.com/"}},
	})
	if err == nil {
		t.Fatal("CreateMonitorWithResult succeeded despite alert write failure, want error")
	}
	if !strings.Contains(err.Error(), "alert email channel") {
		t.Errorf("error = %v, want the alert channel failure", err)
	}

	if got := countRows(t, st, `select count(*) from services where name = $1 and owner_id = $2`, name, owner.ID); got != 0 {
		t.Errorf("services left after rollback = %d, want 0", got)
	}
	if got := countRows(t, st, `
		select count(*) from alert_channels where address = $1`, email); got != 0 {
		t.Errorf("alert channels left after rollback = %d, want 0", got)
	}
	if got := countRows(t, st, `
		select count(*) from alert_subscriptions where user_id = $1`, owner.ID); got != 0 {
		t.Errorf("alert subscriptions left after rollback = %d, want 0", got)
	}
}

func TestUpdateMonitorDoesNotCreateOrTouchTheAlert(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	created, err := st.CreateMonitorWithResult(ctx, viewer, NewMonitor{
		Name:       uniqueName("edit keeps alert"),
		Visibility: VisibilityPublic,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://edit-alert.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)

	var alertID int64
	var tokenBefore string
	if err := st.pool.QueryRow(ctx, `
		select a.id, c.token
		from alert_subscriptions a
		join alert_channels c on c.subscription_id = a.id
		where a.service_id = $1`, serviceID).Scan(&alertID, &tokenBefore); err != nil {
		t.Fatalf("read alert before edit: %v", err)
	}

	newName := uniqueName("edit keeps alert renamed")
	private := VisibilityPrivate
	if err := st.UpdateMonitor(ctx, viewer, created.Slug, MonitorPatch{Name: &newName, Visibility: &private}); err != nil {
		t.Fatalf("UpdateMonitor: %v", err)
	}
	if subs, channels, targets := monitorAlertRows(t, st, serviceID); subs != 1 || channels != 1 || targets != 1 {
		t.Errorf("alert rows after edit = %d/%d/%d, want still 1/1/1", subs, channels, targets)
	}
	var tokenAfter string
	if err := st.pool.QueryRow(ctx, `
		select c.token from alert_channels c
		join alert_subscriptions a on a.id = c.subscription_id
		where a.id = $1`, alertID).Scan(&tokenAfter); err != nil {
		t.Fatalf("read alert token after edit: %v", err)
	}
	if tokenAfter != tokenBefore {
		t.Errorf("alert token changed on edit: %q -> %q", tokenBefore, tokenAfter)
	}

	// Removing the alert is the owner's choice and editing must not bring it back.
	if err := st.DeleteUserAlert(ctx, owner.ID, alertID); err != nil {
		t.Fatalf("DeleteUserAlert: %v", err)
	}
	if err := st.UpdateMonitor(ctx, viewer, created.Slug, MonitorPatch{Name: &newName}); err != nil {
		t.Fatalf("UpdateMonitor after delete: %v", err)
	}
	if subs, channels, targets := monitorAlertRows(t, st, serviceID); subs != 0 || channels != 0 || targets != 0 {
		t.Errorf("alert rows after edit without alert = %d/%d/%d, want none", subs, channels, targets)
	}
}

func TestDeletingAMonitorRemovesItsAlertsAndRestoreDoesNotBringThemBack(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	other := monitorTestUser(t, st, "subscriber")
	viewer := Viewer{UserID: owner.ID}

	created, err := st.CreateMonitorWithResult(ctx, viewer, NewMonitor{
		Name:       uniqueName("delete removes alert"),
		Visibility: VisibilityPublic,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://delete-alert.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)

	if err := st.SubscribeAlert(ctx, serviceID, &other.ID,
		EmailOnly("other-delete@example.com", "token-other-delete-"+created.Slug, WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert other: %v", err)
	}
	if subs, _, _ := monitorAlertRows(t, st, serviceID); subs != 2 {
		t.Fatalf("subscriptions before delete = %d, want 2", subs)
	}

	if err := st.DeleteMonitor(ctx, viewer, created.Slug); err != nil {
		t.Fatalf("DeleteMonitor: %v", err)
	}
	if subs, channels, targets := monitorAlertRows(t, st, serviceID); subs != 0 || channels != 0 || targets != 0 {
		t.Errorf("alert rows after soft delete = %d/%d/%d, want none", subs, channels, targets)
	}
	if got := countRows(t, st, `
		select count(*) from alert_deliveries where service_id = $1`, serviceID); got != 0 {
		t.Errorf("deliveries after soft delete = %d, want none", got)
	}

	// Restoring the monitor row keeps it working but does not recreate old alerts.
	active := true
	if err := st.UpdateMonitor(ctx, viewer, created.Slug, MonitorPatch{Active: &active}); err != nil {
		t.Fatalf("restore monitor: %v", err)
	}
	if subs, _, _ := monitorAlertRows(t, st, serviceID); subs != 0 {
		t.Errorf("subscriptions after restore = %d, want none", subs)
	}

	// Removing through the staff active flag also clears alerts in that transaction.
	if err := st.SubscribeAlert(ctx, serviceID, &owner.ID,
		EmailOnly(owner.Email, "token-owner-restore-"+created.Slug, WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert owner after restore: %v", err)
	}
	inactive := false
	if err := st.UpdateMonitor(ctx, viewer, created.Slug, MonitorPatch{Active: &inactive}); err != nil {
		t.Fatalf("deactivate monitor: %v", err)
	}
	if subs, channels, targets := monitorAlertRows(t, st, serviceID); subs != 0 || channels != 0 || targets != 0 {
		t.Errorf("alert rows after active=false = %d/%d/%d, want none", subs, channels, targets)
	}
}

func TestPurgingAMonitorCascadesItsAlerts(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	slug, err := st.CreateMonitor(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("purge cascades alert"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://purge-alert.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	serviceID := monitorServiceID(t, st, slug)
	if subs, _, _ := monitorAlertRows(t, st, serviceID); subs != 1 {
		t.Fatalf("subscriptions before purge = %d, want 1", subs)
	}
	if err := st.PurgeService(ctx, slug); err != nil {
		t.Fatalf("PurgeService: %v", err)
	}
	if got := countRows(t, st, `select count(*) from alert_subscriptions where service_id = $1`, serviceID); got != 0 {
		t.Errorf("subscriptions after purge = %d, want 0", got)
	}
	if got := countRows(t, st, `
		select count(*) from alert_channels where address = $1`, owner.Email); got != 0 {
		t.Errorf("channels after purge = %d, want 0", got)
	}
}

func TestMonitorFirstCheckDownNotifiesOnceAfterSettleWindow(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	created, err := st.CreateMonitorWithResult(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("first check down"),
		Visibility: VisibilityPublic,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://first-down.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)
	components := monitorComponentIDs(t, st, created.Slug)

	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	changed, err := st.ApplyMonitorResults(ctx, serviceID, base, []MonitorCheckResult{
		{ComponentID: components["c1"], Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
	})
	if err != nil {
		t.Fatalf("ApplyMonitorResults first down: %v", err)
	}
	if !changed {
		t.Error("first check down reported no state change, want baseline set")
	}

	var from, to string
	var deliverAfter time.Time
	if err := st.pool.QueryRow(ctx, `
		select from_status, to_status, deliver_after
		from alert_deliveries
		where service_id = $1 and sent_at is null`, serviceID,
	).Scan(&from, &to, &deliverAfter); err != nil {
		t.Fatalf("read first-check delivery: %v", err)
	}
	if from != FromFirstCheck || to != string(adapters.HealthMajor) {
		t.Errorf("delivery = %s -> %s, want %s -> major", from, to, FromFirstCheck)
	}
	if want := base.Add(alertSettleWindow); !deliverAfter.Equal(want) {
		t.Errorf("deliver_after = %v, want %v (the normal settle window)", deliverAfter, want)
	}
	if queued := queuedFor(t, st, serviceID); queued != 1 {
		t.Fatalf("pending deliveries after first check down = %d, want 1", queued)
	}

	// The same down state again is not a second notice.
	if _, err := st.ApplyMonitorResults(ctx, serviceID, base.Add(time.Minute), []MonitorCheckResult{
		{ComponentID: components["c1"], Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults unchanged: %v", err)
	}
	if queued := queuedFor(t, st, serviceID); queued != 1 {
		t.Errorf("pending deliveries after unchanged poll = %d, want still 1", queued)
	}
}

func TestMonitorFirstCheckOKIsBaselineAndNormalTransitionStillAlerts(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	created, err := st.CreateMonitorWithResult(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("first check ok"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://first-ok.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)
	components := monitorComponentIDs(t, st, created.Slug)

	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	if _, err := st.ApplyMonitorResults(ctx, serviceID, base, []MonitorCheckResult{
		{ComponentID: components["c1"], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults first ok: %v", err)
	}
	if queued := queuedFor(t, st, serviceID); queued != 0 {
		t.Fatalf("first ok queued %d deliveries, want none", queued)
	}

	if _, err := st.ApplyMonitorResults(ctx, serviceID, base.Add(time.Minute), []MonitorCheckResult{
		{ComponentID: components["c1"], Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults transition: %v", err)
	}
	var from, to string
	if err := st.pool.QueryRow(ctx, `
		select from_status, to_status from alert_deliveries
		where service_id = $1 and sent_at is null`, serviceID).Scan(&from, &to); err != nil {
		t.Fatalf("read transition delivery: %v", err)
	}
	if from != string(adapters.HealthOK) || to != string(adapters.HealthMajor) {
		t.Errorf("transition delivery = %s -> %s, want ok -> major", from, to)
	}
}

func TestMonitorFirstCheckDownThatRecoversBeforeSettleSendsNothing(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")

	created, err := st.CreateMonitorWithResult(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("first check recovers"),
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://first-recover.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)
	components := monitorComponentIDs(t, st, created.Slug)

	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	if _, err := st.ApplyMonitorResults(ctx, serviceID, base, []MonitorCheckResult{
		{ComponentID: components["c1"], Status: adapters.HealthMajor, OK: true, HTTPStatus: 500},
	}); err != nil {
		t.Fatalf("first down: %v", err)
	}
	if _, err := st.ApplyMonitorResults(ctx, serviceID, base.Add(time.Minute), []MonitorCheckResult{
		{ComponentID: components["c1"], Status: adapters.HealthOK, OK: true, HTTPStatus: 200},
	}); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if queued := queuedFor(t, st, serviceID); queued != 0 {
		t.Errorf("pending deliveries after early recovery = %d, want none", queued)
	}
}

func TestMonitorFirstCheckDownAlsoAlertsPublicSubscribersOnce(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	owner := monitorTestUser(t, st, "subscriber")
	other := monitorTestUser(t, st, "subscriber")

	created, err := st.CreateMonitorWithResult(ctx, Viewer{UserID: owner.ID}, NewMonitor{
		Name:       uniqueName("first check public"),
		Visibility: VisibilityPublic,
		Components: []MonitorComponentInput{{Name: "Home", URL: "https://first-public.example.com/"}},
	})
	if err != nil {
		t.Fatalf("CreateMonitorWithResult: %v", err)
	}
	cleanupMonitorSlug(t, st, created.Slug)
	serviceID := monitorServiceID(t, st, created.Slug)
	components := monitorComponentIDs(t, st, created.Slug)
	if err := st.SubscribeAlert(ctx, serviceID, &other.ID,
		EmailOnly("public-first-check@example.com", "token-public-first-"+created.Slug, WholeVendor)); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}

	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	if _, err := st.ApplyMonitorResults(ctx, serviceID, base, []MonitorCheckResult{
		{ComponentID: components["c1"], Status: adapters.HealthMajor, OK: true, HTTPStatus: 503},
	}); err != nil {
		t.Fatalf("ApplyMonitorResults: %v", err)
	}
	if queued := queuedFor(t, st, serviceID); queued != 2 {
		t.Errorf("pending deliveries after first check down = %d, want 2 (owner and public subscriber)", queued)
	}
}
