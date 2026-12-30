package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func pushUser(t *testing.T, st *Store) *User {
	t.Helper()
	email := fmt.Sprintf("push-%d@example.com", time.Now().UnixNano())
	user, err := st.CreateUser(context.Background(), email, "Push Person", "subscriber", "h")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { _ = st.DeleteUser(context.Background(), user.ID) })
	return user
}

func pushSub(endpoint string) PushSubscriptionInput {
	return PushSubscriptionInput{
		Endpoint:  endpoint,
		P256dh:    "BOr7exampleP256dhKey",
		Auth:      "auth-secret",
		Label:     "Chrome on Linux",
		UserAgent: "Mozilla/5.0 Test",
	}
}

func TestPushSubscriptionRegisterListAndDelete(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	user := pushUser(t, st)

	first, err := st.RegisterPushSubscription(ctx, user.ID, pushSub("https://push.example/one"))
	if err != nil {
		t.Fatalf("RegisterPushSubscription: %v", err)
	}
	if first.ID == 0 || first.Label != "Chrome on Linux" {
		t.Fatalf("first = %+v", first)
	}
	if _, err := st.RegisterPushSubscription(ctx, user.ID, pushSub("https://push.example/two")); err != nil {
		t.Fatalf("second device: %v", err)
	}

	devices, err := st.UserPushSubscriptions(ctx, user.ID)
	if err != nil {
		t.Fatalf("UserPushSubscriptions: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("devices = %d, want 2", len(devices))
	}
	if devices[0].Endpoint != "https://push.example/one" || devices[0].Auth != "auth-secret" {
		t.Errorf("device not kept as registered: %+v", devices[0])
	}

	// Registering the same endpoint again refreshes it rather than adding a row.
	again, err := st.RegisterPushSubscription(ctx, user.ID, pushSub("https://push.example/one"))
	if err != nil {
		t.Fatalf("re-register: %v", err)
	}
	if again.ID != first.ID {
		t.Errorf("re-register made id %d, want %d", again.ID, first.ID)
	}
	devices, _ = st.UserPushSubscriptions(ctx, user.ID)
	if len(devices) != 2 {
		t.Errorf("devices after re-register = %d, want 2", len(devices))
	}

	if err := st.DeletePushSubscription(ctx, user.ID, first.ID); err != nil {
		t.Fatalf("DeletePushSubscription: %v", err)
	}
	if _, err := st.PushSubscriptionByID(ctx, user.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted device = %v, want ErrNotFound", err)
	}
	if err := st.DeletePushSubscription(ctx, user.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete = %v, want ErrNotFound", err)
	}

	// Another account cannot delete this account's device.
	other := pushUser(t, st)
	devices, _ = st.UserPushSubscriptions(ctx, user.ID)
	if err := st.DeletePushSubscription(ctx, other.ID, devices[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("other account delete = %v, want ErrNotFound", err)
	}
}

func TestPushSubscriptionMovesBetweenAccounts(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	one := pushUser(t, st)
	two := pushUser(t, st)

	first, err := st.RegisterPushSubscription(ctx, one.ID, pushSub("https://push.example/shared"))
	if err != nil {
		t.Fatalf("register one: %v", err)
	}
	moved, err := st.RegisterPushSubscription(ctx, two.ID, pushSub("https://push.example/shared"))
	if err != nil {
		t.Fatalf("register two: %v", err)
	}
	if moved.ID != first.ID || moved.UserID != two.ID {
		t.Errorf("moved = %+v, want same row now owned by %d", moved, two.ID)
	}
	if list, _ := st.UserPushSubscriptions(ctx, one.ID); len(list) != 0 {
		t.Errorf("old account still has %d devices", len(list))
	}
	if list, _ := st.UserPushSubscriptions(ctx, two.ID); len(list) != 1 {
		t.Errorf("new account has %d devices, want 1", len(list))
	}
}

func TestPushSubscriptionCapIsPerAccount(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	user := pushUser(t, st)

	for i := 0; i < MaxPushSubscriptionsPerAccount; i++ {
		if _, err := st.RegisterPushSubscription(ctx, user.ID, pushSub(fmt.Sprintf("https://push.example/%d", i))); err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}
	if _, err := st.RegisterPushSubscription(ctx, user.ID, pushSub("https://push.example/over")); !errors.Is(err, ErrPushLimit) {
		t.Fatalf("over cap = %v, want ErrPushLimit", err)
	}
	// Re-registering an existing device at the cap still works.
	if _, err := st.RegisterPushSubscription(ctx, user.ID, pushSub("https://push.example/0")); err != nil {
		t.Fatalf("refresh at cap: %v", err)
	}
}

func TestPushSubscriptionFailureAndPrune(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	user := pushUser(t, st)

	sub, err := st.RegisterPushSubscription(ctx, user.ID, pushSub("https://push.example/seen"))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := st.RecordPushFailure(ctx, sub.ID, "push service answered 503"); err != nil {
		t.Fatalf("RecordPushFailure: %v", err)
	}
	got, _ := st.PushSubscriptionByID(ctx, user.ID, sub.ID)
	if got.LastError != "push service answered 503" || got.LastFailureAt == nil {
		t.Errorf("failure not recorded: %+v", got)
	}
	if err := st.RecordPushSuccess(ctx, sub.ID); err != nil {
		t.Fatalf("RecordPushSuccess: %v", err)
	}
	got, _ = st.PushSubscriptionByID(ctx, user.ID, sub.ID)
	if got.LastError != "" || got.LastFailureAt != nil || got.LastUsedAt == nil {
		t.Errorf("success did not clear failure: %+v", got)
	}

	// A stale device is pruned; a device seen recently stays.
	stale, err := st.RegisterPushSubscription(ctx, user.ID, pushSub("https://push.example/stale"))
	if err != nil {
		t.Fatalf("register stale: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		update push_subscriptions set created_at = now() - interval '400 days',
		       updated_at = now() - interval '400 days', last_used_at = null
		where id = $1`, stale.ID); err != nil {
		t.Fatalf("age stale: %v", err)
	}
	removed, err := st.PrunePushSubscriptions(ctx, time.Now().Add(-PushSubscriptionMaxAge))
	if err != nil {
		t.Fatalf("PrunePushSubscriptions: %v", err)
	}
	if removed != 1 {
		t.Errorf("pruned %d, want 1", removed)
	}
	if _, err := st.PushSubscriptionByID(ctx, user.ID, stale.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("stale device still there: %v", err)
	}
	if _, err := st.PushSubscriptionByID(ctx, user.ID, sub.ID); err != nil {
		t.Errorf("recent device was pruned: %v", err)
	}
}

func TestPushAlertChannelSavesAndPauses(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()
	user := pushUser(t, st)

	slug := fmt.Sprintf("zz-push-%d", time.Now().UnixNano())
	if _, err := st.CreateService(ctx, NewService{
		Name:                  slug,
		URL:                   "https://status.example.com",
		Profile:               "statuspage-v2",
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { _, _ = st.DeleteService(context.Background(), slug) })

	serviceID, _, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}

	on := true
	if err := st.SubscribeAlert(ctx, serviceID, &user.ID, AlertChange{
		Push: &on, PushToken: "token-" + slug, Targets: WholeVendor,
	}); err != nil {
		t.Fatalf("SubscribeAlert push: %v", err)
	}
	view, err := st.UserAlert(ctx, user.ID, serviceID)
	if err != nil {
		t.Fatalf("UserAlert: %v", err)
	}
	if !view.Push || view.PushPaused {
		t.Errorf("push view = %+v, want on and not paused", view)
	}

	if err := st.SetChannelPaused(ctx, user.ID, serviceID, ChannelPush, true); err != nil {
		t.Fatalf("SetChannelPaused: %v", err)
	}
	view, _ = st.UserAlert(ctx, user.ID, serviceID)
	if !view.PushPaused {
		t.Error("push channel did not pause")
	}

	// A guest can turn push on without an account, with a device attached to the
	// guest alert's push channel.
	guestSlug := fmt.Sprintf("zz-push-guest-%d", time.Now().UnixNano())
	if _, err := st.CreateService(ctx, NewService{
		Name:                  guestSlug,
		URL:                   "https://status.example.com",
		Profile:               "statuspage-v2",
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	}); err != nil {
		t.Fatalf("CreateService guest: %v", err)
	}
	t.Cleanup(func() { _, _ = st.DeleteService(context.Background(), guestSlug) })
	guestServiceID, _, err := st.PublicService(ctx, guestSlug)
	if err != nil {
		t.Fatalf("PublicService guest: %v", err)
	}
	guestResult, err := st.SubscribeAlertResult(ctx, guestServiceID, nil, AlertChange{
		Push: &on, PushToken: "token-" + guestSlug, Targets: WholeVendor,
		PushDevice: &PushSubscriptionInput{
			Endpoint: "https://push.example/guest",
			P256dh:   "BOr7exampleP256dhKey",
			Auth:     "auth-secret",
			Label:    "Guest browser",
		},
	})
	if err != nil {
		t.Fatalf("guest SubscribeAlert push: %v", err)
	}
	if guestResult.PushToken != "token-"+guestSlug {
		t.Errorf("guest push token = %q, want the channel token", guestResult.PushToken)
	}
	channel, err := st.PushChannelByToken(ctx, guestResult.PushToken)
	if err != nil {
		t.Fatalf("PushChannelByToken: %v", err)
	}
	if channel.UserID != nil || channel.ServiceID != guestServiceID {
		t.Errorf("guest channel = %+v, want no account and the service", channel)
	}
	devices, err := st.ChannelPushSubscriptions(ctx, channel.ChannelID)
	if err != nil || len(devices) != 1 {
		t.Fatalf("guest channel devices = %v, %v; want 1", devices, err)
	}
	if err := st.DeleteChannelPushSubscriptionByEndpoint(ctx, channel.ChannelID, "https://push.example/guest"); err != nil {
		t.Fatalf("delete guest device: %v", err)
	}
	if _, err := st.PushChannelByToken(ctx, guestResult.PushToken); !errors.Is(err, ErrNotFound) {
		t.Errorf("guest channel after last device removed = %v, want ErrNotFound", err)
	}

	// Turning it off keeps the alert row and stops the channel.
	off := false
	if err := st.SubscribeAlert(ctx, serviceID, &user.ID, AlertChange{
		Push: &off, PushToken: "token-" + slug, Targets: WholeVendor,
	}); err != nil {
		t.Fatalf("SubscribeAlert off: %v", err)
	}
	if _, err := st.UserAlert(ctx, user.ID, serviceID); !errors.Is(err, ErrNotFound) {
		t.Errorf("alert after turning push off = %v, want ErrNotFound (no live channels)", err)
	}
}
