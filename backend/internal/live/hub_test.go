package live

import (
	"encoding/json"
	"testing"
	"time"

	"downradar.info/backend/internal/store"
)

func take(t *testing.T, sub *Subscriber) Event {
	t.Helper()
	select {
	case payload, ok := <-sub.Events():
		if !ok {
			t.Fatal("the subscription was closed")
		}
		var ev Event
		if err := json.Unmarshal(payload, &ev); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		return ev
	case <-time.After(time.Second):
		t.Fatal("no event arrived")
	}
	return Event{}
}

func TestPublishReachesEverySubscriber(t *testing.T) {
	hub := New(nil)
	first := hub.Subscribe()
	second := hub.Subscribe()
	defer first.Close()
	defer second.Close()

	hub.Publish(Event{
		Type:          "vendor",
		Slug:          "github",
		StatusChanged: true,
		Vendor:        &store.VendorSummary{Slug: "github", Status: "degraded"},
	})

	for _, sub := range []*Subscriber{first, second} {
		ev := take(t, sub)
		if ev.Type != "vendor" || ev.Slug != "github" || !ev.StatusChanged {
			t.Fatalf("event = %+v, want a changed vendor event", ev)
		}
		if ev.Vendor == nil || ev.Vendor.Status != "degraded" {
			t.Fatalf("vendor = %+v, want the published row", ev.Vendor)
		}
		if ev.At.IsZero() {
			t.Error("event carries no timestamp")
		}
	}
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	hub := New(nil)
	sub := hub.Subscribe()
	defer sub.Close()

	for i := 0; i < subscriberBuffer+1; i++ {
		hub.Publish(Event{Type: "heartbeat"})
	}

	// Drain what fit in the buffer, then see the channel close.
	for i := 0; i < subscriberBuffer; i++ {
		if _, ok := <-sub.Events(); !ok {
			t.Fatalf("closed after %d events, want %d buffered", i, subscriberBuffer)
		}
	}
	if _, ok := <-sub.Events(); ok {
		t.Fatal("a socket that fell behind was kept")
	}
}

func TestSubscribeRefusesPastTheCap(t *testing.T) {
	hub := New(nil)
	subs := make([]*Subscriber, 0, maxSubscribers)
	for i := 0; i < maxSubscribers; i++ {
		sub := hub.Subscribe()
		if sub == nil {
			t.Fatalf("subscription %d was refused before the cap", i)
		}
		subs = append(subs, sub)
	}
	if extra := hub.Subscribe(); extra != nil {
		extra.Close()
		t.Fatal("subscription past the cap was accepted")
	}
	for _, sub := range subs {
		sub.Close()
	}
	reopened := hub.Subscribe()
	if reopened == nil {
		t.Fatal("the cap did not free after the sockets closed")
	}
	reopened.Close()
}

func TestCloseIsIdempotent(t *testing.T) {
	hub := New(nil)
	sub := hub.Subscribe()
	sub.Close()
	sub.Close()

	select {
	case _, ok := <-sub.Events():
		if ok {
			t.Fatal("a closed subscription delivered an event")
		}
	case <-time.After(time.Second):
		t.Fatal("a closed subscription left its channel open")
	}
}

func expectNoEvent(t *testing.T, sub *Subscriber) {
	t.Helper()
	select {
	case payload, ok := <-sub.Events():
		if ok {
			t.Fatalf("unexpected event: %s", payload)
		}
		t.Fatal("the subscription was closed unexpectedly")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestNotificationSignalsReachOnlyTheAccount(t *testing.T) {
	hub := New(nil)
	public := hub.Subscribe()
	alice := hub.SubscribeUser(11)
	bob := hub.SubscribeUser(22)
	public.Close()
	alice.Close()
	bob.Close()

	public = hub.Subscribe()
	alice = hub.SubscribeUser(11)
	bob = hub.SubscribeUser(22)
	defer public.Close()
	defer alice.Close()
	defer bob.Close()

	hub.PublishNotification(42, []int64{11})

	ev := take(t, alice)
	if ev.Type != "notification" || ev.NotificationID != 42 {
		t.Fatalf("alice event = %+v, want notification 42", ev)
	}
	expectNoEvent(t, bob)
	expectNoEvent(t, public)

	// A public poll event must never reach a private account socket, and another
	// account's sync hint must stay out of both.
	hub.Publish(Event{Type: "vendor", Slug: "github"})
	if got := take(t, public); got.Type != "vendor" || got.Slug != "github" {
		t.Fatalf("public event = %+v, want vendor github", got)
	}
	expectNoEvent(t, alice)
	expectNoEvent(t, bob)

	hub.PublishSync([]int64{11})
	if got := take(t, alice); got.Type != "notifications" {
		t.Fatalf("sync event = %+v, want notifications", got)
	}
	expectNoEvent(t, bob)
}

func TestTwoSocketsForOneAccountBothReceiveSignals(t *testing.T) {
	hub := New(nil)
	first := hub.SubscribeUser(7)
	second := hub.SubscribeUser(7)
	other := hub.SubscribeUser(8)
	defer first.Close()
	defer second.Close()
	defer other.Close()

	hub.PublishSync([]int64{7})
	if got := take(t, first); got.Type != "notifications" {
		t.Fatalf("first tab event = %+v", got)
	}
	if got := take(t, second); got.Type != "notifications" {
		t.Fatalf("second tab event = %+v", got)
	}
	expectNoEvent(t, other)
}
