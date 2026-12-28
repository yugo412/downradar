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
