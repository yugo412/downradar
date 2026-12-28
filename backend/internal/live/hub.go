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
	At               time.Time            `json:"at,omitempty"`
}

// Hub fans one polling result out to every socket. Subscribers are held in a
// map under one mutex: publishing is a non-blocking send per socket, so one
// stalled browser never holds up a poll.
type Hub struct {
	mu   sync.Mutex
	subs map[*Subscriber]struct{}
	log  *slog.Logger
}

func New(log *slog.Logger) *Hub {
	if log == nil {
		log = slog.Default()
	}
	return &Hub{subs: make(map[*Subscriber]struct{}), log: log}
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

// Publish writes one event to every socket. A socket whose buffer is full is
// dropped rather than waited for: it reconnects and reads the pages again.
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
		select {
		case s.events <- payload:
		default:
			s.closed = true
			delete(h.subs, s)
			close(s.events)
		}
	}
}
