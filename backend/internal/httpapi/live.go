package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"downradar.info/backend/internal/live"
)

const (
	// liveWriteTimeout bounds how long one event may take to reach a socket
	// before the socket is treated as dead. A browser that cannot take a few KiB
	// in this long is gone or paused, and the page reconnects when it comes back.
	liveWriteTimeout = 10 * time.Second
	// livePongTimeout is how long a socket may go without answering a ping. The
	// gorilla server sends a ping every HeartbeatInterval and sets a read
	// deadline that is refreshed on each pong.
	livePongTimeout = 70 * time.Second
	// liveReadLimit keeps a page from sending a large message. The feed is one
	// way and the client has nothing to say, so a tiny cap is all it needs.
	liveReadLimit = 1024
)

// liveEndpoint is the public status feed. The page opens one socket and gets a
// vendor event whenever the poller or the monitor runner writes a row, plus a
// heartbeat so a quiet feed can be told from a dead connection.
func (h *handlers) liveEndpoint(w http.ResponseWriter, r *http.Request) {
	if h.live == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Live updates are not available"})
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 4096,
		// Nothing on this feed is authenticated and nothing private is sent, so
		// the default same-origin check is the right amount of care. The page
		// connects to its own origin, and the web server holds the upstream
		// socket without a browser origin.
		CheckOrigin: h.checkLiveOrigin,
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade has already written the refusal to the client.
		h.log.Debug("live socket refused", "error", err)
		return
	}

	sub := h.live.Subscribe()
	if sub == nil {
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "too many live connections"),
			time.Now().Add(liveWriteTimeout))
		_ = conn.Close()
		return
	}
	defer sub.Close()
	defer conn.Close()

	conn.SetReadLimit(liveReadLimit)
	// The client never sends anything the server reads, but a reader has to run
	// for pongs to be processed and for the browser leaving to be noticed.
	_ = conn.SetReadDeadline(time.Now().Add(livePongTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(livePongTimeout))
	})
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	hello, err := json.Marshal(live.Event{
		Type:             "hello",
		HeartbeatSeconds: int(live.HeartbeatInterval / time.Second),
		At:               time.Now().UTC(),
	})
	if err != nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(liveWriteTimeout))
	if err := conn.WriteMessage(websocket.TextMessage, hello); err != nil {
		return
	}

	heartbeat := time.NewTicker(live.HeartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-closed:
			return
		case payload, ok := <-sub.Events():
			if !ok {
				// The socket fell behind the feed. Closing with a policy code
				// makes the browser reconnect and read the pages again.
				_ = conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "fell behind the feed"),
					time.Now().Add(liveWriteTimeout))
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(liveWriteTimeout))
			if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				return
			}
		case <-heartbeat.C:
			// A text heartbeat the page reads, and a control ping the browser
			// answers on its own. The ping is what refreshes the read deadline.
			if err := conn.WriteControl(websocket.PingMessage, nil,
				time.Now().Add(liveWriteTimeout)); err != nil {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(liveWriteTimeout))
			if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"heartbeat"}`)); err != nil {
				return
			}
		}
	}
}

// checkLiveOrigin accepts the site's own pages and refuses a socket opened by a
// page from somewhere else. The API is reached through the web server, so the
// browser's Origin names the public site while the request arrives from the web
// container; the host the visitor used travels in X-Forwarded-Host for that
// reason. With no Origin at all the caller is not a browser page, which is the
// upstream connection the web server itself opens.
func (h *handlers) checkLiveOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	if strings.EqualFold(parsed.Host, r.Host) {
		return true
	}
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwarded != "" &&
		strings.EqualFold(parsed.Host, forwarded) {
		return true
	}
	if h.publicURL != "" {
		if allowed, err := url.Parse(h.publicURL); err == nil &&
			strings.EqualFold(parsed.Host, allowed.Host) {
			return true
		}
	}
	return false
}
