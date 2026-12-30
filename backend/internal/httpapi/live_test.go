package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/live"
	"downradar.info/backend/internal/store"
)

// testRouterWithLive is the usual router with the live feed wired, so a test can
// hold a socket and publish to it.
func testRouterWithLive(t *testing.T, hub *live.Hub) (*store.Store, http.Handler) {
	t.Helper()

	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.Live = hub
	})
	return st, router
}

func liveURL(server *httptest.Server) string {
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/live"
}

// The page opens one socket and is told what the poller stored, without asking
// for the catalogue again.
func TestLiveFeedPushesAPolledVendor(t *testing.T) {
	hub := live.New(nil)
	st, router := testRouterWithLive(t, hub)
	slug := alertVendor(t, st)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	conn, _, err := websocket.DefaultDialer.Dial(liveURL(server), nil)
	if err != nil {
		t.Fatalf("dial live feed: %v", err)
	}
	defer conn.Close()

	var hello live.Event
	if err := conn.ReadJSON(&hello); err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if hello.Type != "hello" || hello.HeartbeatSeconds <= 0 {
		t.Fatalf("first event = %+v, want hello with a heartbeat interval", hello)
	}

	hub.Publish(live.Event{
		Type:          "vendor",
		Slug:          slug,
		StatusChanged: true,
		Vendor:        &store.VendorSummary{Slug: slug, Status: "degraded"},
	})

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read vendor event: %v", err)
	}
	var ev live.Event
	if err := json.Unmarshal(payload, &ev); err != nil {
		t.Fatalf("decode event: %v", err)
	}
	if ev.Type != "vendor" || ev.Slug != slug || !ev.StatusChanged {
		t.Fatalf("event = %+v, want a changed vendor", ev)
	}
	if ev.Vendor == nil || ev.Vendor.Status != "degraded" {
		t.Fatalf("vendor = %+v, want the published row", ev.Vendor)
	}
}

// A page on another site may not open the feed, even though the data is public.
func TestLiveFeedRefusesAForeignOrigin(t *testing.T) {
	hub := live.New(nil)
	_, router := testRouterWithLive(t, hub)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	header := http.Header{}
	header.Set("Origin", "https://not-the-site.example")
	conn, resp, err := websocket.DefaultDialer.Dial(liveURL(server), header)
	if err == nil {
		conn.Close()
		t.Fatal("a foreign origin opened the live feed")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin answer = %v, want 403", resp)
	}
}

// A browser on the site's own address is allowed, whether it reaches the API
// directly or through the web server's proxy.
func TestLiveFeedAcceptsTheSiteOrigin(t *testing.T) {
	hub := live.New(nil)
	_, router := testRouterWithLive(t, hub)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	header := http.Header{}
	header.Set("Origin", server.URL)
	conn, _, err := websocket.DefaultDialer.Dial(liveURL(server), header)
	if err != nil {
		t.Fatalf("same origin was refused: %v", err)
	}
	conn.Close()
}

// Without a hub the route is still there and says so, so a page that asks early
// falls back to its refresh control instead of retrying a 404 forever.
func TestLiveFeedWithoutAHub(t *testing.T) {
	_, router := testRouter(t)

	rec := call(t, router, http.MethodGet, "/api/v1/live", "", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("live feed without a hub = %d, want 503", rec.Code)
	}
}

// The notification stream is authenticated, carries only a notice id, and is
// scoped to the account whose session opened it.
func TestNotificationStreamDeliversOnlyToItsAccount(t *testing.T) {
	hub := live.New(nil)
	st, router := testRouterWithLive(t, hub)
	st.OnNotificationCreated(func(ev store.NotificationCreated) {
		hub.PublishNotification(ev.ID, ev.UserIDs)
	})

	alice := testUser(t, st, auth.RoleSubscriber)
	bob := testUser(t, st, auth.RoleSubscriber)
	aliceCookie := sessionFor(t, st, alice)
	bobCookie := sessionFor(t, st, bob)

	rec := call(t, router, http.MethodGet, "/api/v1/notifications/stream", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("stream without a session = %d, want 401", rec.Code)
	}

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	open := func(cookie string) (*http.Response, chan live.Event) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
			server.URL+"/api/v1/notifications/stream", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Cookie", cookie)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("open stream: %v", err)
		}
		if res.StatusCode != http.StatusOK {
			t.Fatalf("stream status = %d, want 200", res.StatusCode)
		}
		events := make(chan live.Event, 8)
		go func() {
			defer res.Body.Close()
			scanner := bufio.NewScanner(res.Body)
			for scanner.Scan() {
				line := scanner.Text()
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				var ev live.Event
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
					return
				}
				events <- ev
			}
		}()
		t.Cleanup(func() { _ = res.Body.Close() })
		return res, events
	}

	_, aliceEvents := open(aliceCookie)
	_, bobEvents := open(bobCookie)

	for name, events := range map[string]chan live.Event{"alice": aliceEvents, "bob": bobEvents} {
		select {
		case ev := <-events:
			if ev.Type != "hello" {
				t.Fatalf("%s first event = %+v, want hello", name, ev)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s did not receive hello", name)
		}
	}

	written, err := st.CreateNotification(t.Context(), store.NotificationInput{
		Audience:   store.AudienceSubscribers,
		Recipients: []int64{alice.ID},
		Title:      notificationTitle("zz-live-notice"),
		Body:       "Alice should hear about this immediately.",
	})
	if err != nil || written != 1 {
		t.Fatalf("CreateNotification = %d, %v", written, err)
	}

	select {
	case ev := <-aliceEvents:
		if ev.Type != "notification" || ev.NotificationID == 0 {
			t.Fatalf("alice event = %+v, want a notification signal", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("alice did not receive the notification signal")
	}
	select {
	case ev := <-bobEvents:
		t.Fatalf("bob received another account's signal: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}

	// A read mutation from Alice also notifies her other open tabs to sync.
	rec = call(t, router, http.MethodPost, "/api/v1/notifications/read", "", aliceCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("mark all = %d, want 200", rec.Code)
	}
	select {
	case ev := <-aliceEvents:
		if ev.Type != "notifications" {
			t.Fatalf("sync event = %+v, want notifications", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("alice did not receive the sync signal")
	}
}
