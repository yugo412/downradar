// Package live carries polling results to the pages that are open. A page
// subscribes once over a WebSocket and is told about each vendor the poller or
// the monitor runner has just written, so the page re-reads it without the
// reader asking.
package live

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"downradar.info/backend/internal/store"
)

// subscriberBuffer is how many events one connection may fall behind before it
// is dropped. The poller writes about one event a second for the whole
// catalogue, so a socket that is 16 behind is not keeping up; the browser
// reconnects and reads the pages again, which is cheaper than queueing old
// states nobody will look at.
const subscriberBuffer = 16

// HeartbeatInterval is how often one socket hears from the server: a text
// heartbeat for the page, and a ping for the connection itself. A page that has
// heard nothing for a few of these treats the connection as gone.
const HeartbeatInterval = 25 * time.Second

// maxSubscribers caps the sockets one API process keeps. The site reaches this
// feed through the web server, which holds one upstream connection and fans it
// out to the browsers it serves, so this is a guard against a leak rather than
// a capacity target.
const maxSubscribers = 1024

// Event is what one socket receives. A vendor event carries the public list row
// so a page can replace its copy without asking for the catalogue again; a
// status change is marked separately because the incident lists are built from
// service details.
type Event struct {
	Type             string               `json:"type"`
	Slug             string               `json:"slug,omitempty"`
	StatusChanged    bool                 `json:"statusChanged,omitempty"`
	Vendor           *store.VendorSummary `json:"vendor,omitempty"`
	HeartbeatSeconds int                  `json:"heartbeatSeconds,omitempty"`
	Authenticated    bool                 `json:"authenticated,omitempty"`
	NotificationID   int64                `json:"notificationId,omitempty"`
	At               time.Time            `json:"at,omitempty"`
}

// Hub fans one polling result out to every socket, and one account's
// notification signal only to that account's sockets. Subscribers are held in
// maps under one mutex: publishing is a non-blocking send per socket, so one
// stalled browser never holds up a poll.
type Hub struct {
	mu      sync.Mutex
	subs    map[*Subscriber]struct{}
	private map[*Subscriber]int64
	log     *slog.Logger
}

func New(log *slog.Logger) *Hub {
	if log == nil {
		log = slog.Default()
	}
	return &Hub{
		subs:    make(map[*Subscriber]struct{}),
		private: make(map[*Subscriber]int64),
		log:     log,
	}
}

// Subscriber is one socket's view of the feed. Close it when the socket ends.
type Subscriber struct {
	hub    *Hub
	events chan []byte
	closed bool
}

// Events is the channel the socket handler reads. It is closed when the
// subscriber falls too far behind, which the handler answers by asking the
// browser to reconnect.
func (s *Subscriber) Events() <-chan []byte {
	return s.events
}

func (s *Subscriber) Close() {
	s.hub.remove(s)
}

func (h *Hub) remove(s *Subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	delete(h.subs, s)
	delete(h.private, s)
	close(s.events)
}

// Subscribe adds one socket. It returns nil when the process already carries
// the cap, and the handler refuses the connection so the page falls back to its
// refresh control.
func (h *Hub) Subscribe() *Subscriber {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.subs) >= maxSubscribers {
		return nil
	}
	s := &Subscriber{hub: h, events: make(chan []byte, subscriberBuffer)}
	h.subs[s] = struct{}{}
	return s
}

// Publish writes one public event to every public socket. A socket whose
// buffer is full is dropped rather than waited for: it reconnects and reads the
// pages again. Authenticated notification sockets are deliberately left out, so
// the public poll stream never crowds out a private signal.
func (h *Hub) Publish(ev Event) {
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		h.log.Error("failed to encode a live event", "type", ev.Type, "error", err)
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if _, private := h.private[s]; private {
			continue
		}
		h.deliverLocked(s, payload)
	}
}

// SubscribeUser adds one authenticated socket that also hears its account's
// notification signals. The id comes from the API's own session check, never
// from anything the browser sent over the socket.
func (h *Hub) SubscribeUser(userID int64) *Subscriber {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.subs) >= maxSubscribers {
		return nil
	}
	s := &Subscriber{hub: h, events: make(chan []byte, subscriberBuffer)}
	h.subs[s] = struct{}{}
	if userID > 0 {
		h.private[s] = userID
	}
	return s
}

// PublishNotification tells every open socket belonging to the given accounts
// that a notice was written. Only the notice id and type travel; the page reads
// its own feed over the authenticated API to get the content.
func (h *Hub) PublishNotification(notificationID int64, userIDs []int64) {
	if len(userIDs) == 0 {
		return
	}
	payload, err := json.Marshal(Event{
		Type:           "notification",
		NotificationID: notificationID,
		At:             time.Now().UTC(),
	})
	if err != nil {
		h.log.Error("failed to encode a notification event", "id", notificationID, "error", err)
		return
	}

	h.deliverToUsers(userIDs, payload)
}

// PublishSync tells the given accounts' open pages that their notification
// state changed somewhere else, so another tab or device reads its feed again.
func (h *Hub) PublishSync(userIDs []int64) {
	if len(userIDs) == 0 {
		return
	}
	payload, err := json.Marshal(Event{
		Type: "notifications",
		At:   time.Now().UTC(),
	})
	if err != nil {
		h.log.Error("failed to encode a notification sync event", "error", err)
		return
	}
	h.deliverToUsers(userIDs, payload)
}

func (h *Hub) deliverToUsers(userIDs []int64, payload []byte) {
	wanted := make(map[int64]struct{}, len(userIDs))
	for _, id := range userIDs {
		wanted[id] = struct{}{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	for s, userID := range h.private {
		if _, ok := wanted[userID]; !ok {
			continue
		}
		h.deliverLocked(s, payload)
	}
}

// deliverLocked sends one payload to a socket, dropping it when its buffer is
// full. The caller holds h.mu.
func (h *Hub) deliverLocked(s *Subscriber, payload []byte) {
	select {
	case s.events <- payload:
	default:
		s.closed = true
		delete(h.subs, s)
		delete(h.private, s)
		close(s.events)
	}
}
