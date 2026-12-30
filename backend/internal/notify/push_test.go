package notify

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/hkdf"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/store"
	webpush "github.com/SherClockHolmes/webpush-go"
)

type pushCall struct {
	path    string
	headers http.Header
	body    []byte
}

type pushReceiver struct {
	mu    sync.Mutex
	calls []pushCall
	reply func(path string) int
}

func newPushReceiver(t *testing.T) (*httptest.Server, *pushReceiver) {
	t.Helper()
	got := &pushReceiver{reply: func(string) int { return http.StatusCreated }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got.mu.Lock()
		got.calls = append(got.calls, pushCall{path: r.URL.Path, headers: r.Header.Clone(), body: body})
		reply := got.reply(r.URL.Path)
		got.mu.Unlock()
		w.WriteHeader(reply)
	}))
	t.Cleanup(server.Close)
	return server, got
}

func (p *pushReceiver) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *pushReceiver) last(t *testing.T) pushCall {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) == 0 {
		t.Fatal("push endpoint was never called")
	}
	return p.calls[len(p.calls)-1]
}

type receiverKeys struct {
	private    *ecdh.PrivateKey
	p256dh     string
	authSecret []byte
	auth       string
}

func newReceiverKeys(t *testing.T) receiverKeys {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate receiver key: %v", err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatalf("auth secret: %v", err)
	}
	return receiverKeys{
		private:    priv,
		p256dh:     base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		authSecret: auth,
		auth:       base64.RawURLEncoding.EncodeToString(auth),
	}
}

// decryptPushBody unwraps one RFC 8291 aes128gcm message with the receiver's
// private key, proving the payload was really encrypted for that subscription.
func decryptPushBody(t *testing.T, body []byte, keys receiverKeys) []byte {
	t.Helper()

	if len(body) < 21+65 {
		t.Fatalf("push body too short: %d bytes", len(body))
	}
	salt := body[:16]
	keyLen := int(body[20])
	if keyLen != 65 {
		t.Fatalf("sender key length = %d, want 65", keyLen)
	}
	senderBytes := body[21 : 21+keyLen]
	ciphertext := body[21+keyLen:]

	sender, err := ecdh.P256().NewPublicKey(senderBytes)
	if err != nil {
		t.Fatalf("sender key: %v", err)
	}
	shared, err := keys.private.ECDH(sender)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}

	info := append([]byte("WebPush: info\x00"), keys.private.PublicKey().Bytes()...)
	info = append(info, senderBytes...)
	ikm := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, shared, keys.authSecret, info), ikm); err != nil {
		t.Fatalf("ikm: %v", err)
	}

	cek := make([]byte, 16)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: aes128gcm\x00")), cek); err != nil {
		t.Fatalf("cek: %v", err)
	}
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, []byte("Content-Encoding: nonce\x00")), nonce); err != nil {
		t.Fatalf("nonce: %v", err)
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatalf("aes: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	end := bytes.LastIndexByte(plain, 0x02)
	if end < 0 {
		t.Fatalf("plaintext has no padding delimiter: %q", plain)
	}
	return plain[:end]
}

func pushVendor(t *testing.T, st *store.Store, userID int64, device store.PushSubscriptionInput) string {
	t.Helper()
	ctx := context.Background()

	slug, err := st.CreateService(ctx, store.NewService{
		Name:                  fmt.Sprintf("Zz Push Vendor %d", time.Now().UnixNano()),
		URL:                   "https://status.example.com",
		Profile:               "statuspage-v2",
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() {
		_ = st.UnsubscribeAlert(context.Background(), "token-"+slug)
		if _, err := st.DeleteService(context.Background(), slug); err != nil {
			t.Errorf("DeleteService: %v", err)
		}
	})

	id, name, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	if _, err := st.RegisterPushSubscription(ctx, userID, device); err != nil {
		t.Fatalf("RegisterPushSubscription: %v", err)
	}

	on := true
	change := store.AlertChange{
		Push:      &on,
		PushToken: "token-" + slug,
		Targets:   store.WholeVendor,
	}
	if err := st.SubscribeAlert(ctx, id, &userID, change); err != nil {
		t.Fatalf("SubscribeAlert: %v", err)
	}

	report := func(status adapters.Health) adapters.Report {
		return adapters.Report{
			Global:    status,
			FetchedAt: time.Now().UTC().Add(-time.Hour),
			Components: []adapters.ComponentStatus{
				{SourceID: "c1", Name: name, Position: 1, Status: status},
			},
		}
	}
	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthOK)); err != nil {
		t.Fatalf("first poll: %v", err)
	}
	if _, err := st.ApplyReport(ctx, id, report(adapters.HealthMajor)); err != nil {
		t.Fatalf("second poll: %v", err)
	}
	return slug
}

func pushNotifier(t *testing.T, st *store.Store) (*Notifier, string, string) {
	t.Helper()
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("GenerateVAPIDKeys: %v", err)
	}
	n := New(st, &fakeSender{}, "https://downradar.info", time.Second, quietLogger()).
		WithVAPID(pub, priv, "mailto:alerts@downradar.info")
	return n, pub, priv
}

func TestDrainSendsEncryptedWebPush(t *testing.T) {
	st := testStore(t)
	user := noticeSubscriber(t, st)
	server, got := newPushReceiver(t)
	keys := newReceiverKeys(t)

	slug := pushVendor(t, st, user.ID, store.PushSubscriptionInput{
		Endpoint: server.URL + "/ok",
		P256dh:   keys.p256dh,
		Auth:     keys.auth,
		Label:    "Test browser",
	})

	n, _, _ := pushNotifier(t, st)
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if got.count() != 1 {
		t.Fatalf("push calls = %d, want 1", got.count())
	}

	call := got.last(t)
	if call.path != "/ok" {
		t.Errorf("path = %q, want /ok", call.path)
	}
	if call.headers.Get("Content-Encoding") != "aes128gcm" {
		t.Errorf("content-encoding = %q", call.headers.Get("Content-Encoding"))
	}
	if call.headers.Get("TTL") == "" || call.headers.Get("Topic") == "" {
		t.Errorf("missing push headers: %v", call.headers)
	}
	authz := call.headers.Get("Authorization")
	if !strings.HasPrefix(authz, "vapid t=") || !strings.Contains(authz, ", k=") {
		t.Errorf("authorization header = %q, want a VAPID token and key", authz)
	}
	if !strings.Contains(authz, ", k="+base64.RawURLEncoding.EncodeToString(mustVAPIDPublic(t, n))) {
		t.Errorf("VAPID public key not in header: %q", authz)
	}

	plain := decryptPushBody(t, call.body, keys)
	var payload pushPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		t.Fatalf("decode decrypted payload: %v (%s)", err, plain)
	}
	if !strings.Contains(payload.Title, "Major outage") {
		t.Errorf("title = %q, want the state", payload.Title)
	}
	if !strings.Contains(payload.Body, "Operational") || !strings.Contains(payload.Body, "Major outage") {
		t.Errorf("body = %q, want the move", payload.Body)
	}
	if payload.URL != "https://downradar.info/"+slug {
		t.Errorf("url = %q, want the vendor page", payload.URL)
	}
	if payload.Test {
		t.Error("a delivery was marked as a test")
	}

	devices, err := st.UserPushSubscriptions(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UserPushSubscriptions: %v", err)
	}
	if len(devices) != 1 || devices[0].LastUsedAt == nil {
		t.Errorf("device was not marked used: %+v", devices)
	}

	pending, err := st.PendingAlerts(context.Background(), maxAttempts, 10)
	if err != nil {
		t.Fatalf("PendingAlerts: %v", err)
	}
	for _, alert := range pending {
		if alert.Kind == store.ChannelPush && alert.VendorSlug == slug {
			t.Error("delivered push alert is still pending")
		}
	}
}

func mustVAPIDPublic(t *testing.T, n *Notifier) []byte {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(n.vapidPublicKey)
	if err != nil {
		t.Fatalf("decode VAPID public key: %v", err)
	}
	return raw
}

func TestWebPushGoneDeviceIsRemovedAndOthersStillGetIt(t *testing.T) {
	st := testStore(t)
	user := noticeSubscriber(t, st)
	server, got := newPushReceiver(t)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone" {
			w.WriteHeader(http.StatusGone)
			return
		}
		body, _ := io.ReadAll(r.Body)
		got.mu.Lock()
		got.calls = append(got.calls, pushCall{path: r.URL.Path, headers: r.Header.Clone(), body: body})
		got.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	})
	keys := newReceiverKeys(t)
	pushVendor(t, st, user.ID, store.PushSubscriptionInput{
		Endpoint: server.URL + "/gone", P256dh: keys.p256dh, Auth: keys.auth,
	})
	if _, err := st.RegisterPushSubscription(context.Background(), user.ID, store.PushSubscriptionInput{
		Endpoint: server.URL + "/ok", P256dh: keys.p256dh, Auth: keys.auth,
	}); err != nil {
		t.Fatalf("second device: %v", err)
	}

	n, _, _ := pushNotifier(t, st)
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if got.count() != 1 || got.last(t).path != "/ok" {
		t.Fatalf("calls = %+v, want only /ok", got.calls)
	}
	devices, _ := st.UserPushSubscriptions(context.Background(), user.ID)
	if len(devices) != 1 || !strings.HasSuffix(devices[0].Endpoint, "/ok") {
		t.Errorf("devices after 410 = %+v, want only the live one", devices)
	}
}

func TestWebPushRefusalRetriesAndRecordsError(t *testing.T) {
	st := testStore(t)
	user := noticeSubscriber(t, st)
	server, got := newPushReceiver(t)
	got.reply = func(string) int { return http.StatusTooManyRequests }
	keys := newReceiverKeys(t)
	slug := pushVendor(t, st, user.ID, store.PushSubscriptionInput{
		Endpoint: server.URL + "/retry", P256dh: keys.p256dh, Auth: keys.auth,
	})

	n, _, _ := pushNotifier(t, st)
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("second drain: %v", err)
	}
	if got.count() != 2 {
		t.Errorf("calls = %d, want the refused push retried", got.count())
	}

	pending, _ := st.PendingAlerts(context.Background(), maxAttempts, 10)
	found := false
	for _, alert := range pending {
		if alert.Kind == store.ChannelPush && alert.VendorSlug == slug {
			found = true
			if alert.Attempts != 2 {
				t.Errorf("attempts = %d, want 2", alert.Attempts)
			}
		}
	}
	if !found {
		t.Error("a refused push is not queued any more")
	}
	devices, _ := st.UserPushSubscriptions(context.Background(), user.ID)
	if len(devices) != 1 || devices[0].LastFailureAt == nil || !strings.Contains(devices[0].LastError, "429") {
		t.Errorf("device failure not recorded: %+v", devices)
	}
}

func TestTestPushSendsATestPayload(t *testing.T) {
	st := testStore(t)
	user := noticeSubscriber(t, st)
	server, got := newPushReceiver(t)
	keys := newReceiverKeys(t)
	slug := pushVendor(t, st, user.ID, store.PushSubscriptionInput{
		Endpoint: server.URL + "/test", P256dh: keys.p256dh, Auth: keys.auth,
	})
	id, _, err := st.PublicService(context.Background(), slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}

	n, _, _ := pushNotifier(t, st)
	result, err := n.TestPush(context.Background(), user.ID, 0, id)
	if err != nil {
		t.Fatalf("TestPush: %v", err)
	}
	if !result.OK || result.Devices != 1 {
		t.Fatalf("result = %+v", result)
	}
	var payload pushPayload
	if err := json.Unmarshal(decryptPushBody(t, got.last(t).body, keys), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !payload.Test || !strings.HasPrefix(payload.Title, "Test:") {
		t.Errorf("payload = %+v, want a marked test", payload)
	}
	if !strings.Contains(payload.Body, "test notification") {
		t.Errorf("body = %q, want test wording", payload.Body)
	}
}

func mustServiceID(t *testing.T, st *store.Store, slug string) int64 {
	t.Helper()
	id, _, err := st.PublicService(context.Background(), slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	return id
}

func TestGuestPushAlertDeliversToChannelDevices(t *testing.T) {
	st := testStore(t)
	server, got := newPushReceiver(t)
	keys := newReceiverKeys(t)
	ctx := context.Background()

	slug, err := st.CreateService(ctx, store.NewService{
		Name:                  fmt.Sprintf("Zz Push Guest %d", time.Now().UnixNano()),
		URL:                   "https://status.example.com",
		Profile:               "statuspage-v2",
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { _, _ = st.DeleteService(context.Background(), slug) })
	serviceID, name, err := st.PublicService(ctx, slug)
	if err != nil {
		t.Fatalf("PublicService: %v", err)
	}
	on := true
	result, err := st.SubscribeAlertResult(ctx, serviceID, nil, store.AlertChange{
		Push:      &on,
		PushToken: "token-" + slug,
		Targets:   store.WholeVendor,
		PushDevice: &store.PushSubscriptionInput{
			Endpoint: server.URL + "/guest",
			P256dh:   keys.p256dh,
			Auth:     keys.auth,
			Label:    "Guest browser",
		},
	})
	if err != nil {
		t.Fatalf("SubscribeAlertResult: %v", err)
	}
	if result.PushToken == "" {
		t.Fatal("guest push token is empty")
	}

	report := func(status adapters.Health) adapters.Report {
		return adapters.Report{
			Global:    status,
			FetchedAt: time.Now().UTC().Add(-time.Hour),
			Components: []adapters.ComponentStatus{
				{SourceID: "c1", Name: name, Position: 1, Status: status},
			},
		}
	}
	if _, err := st.ApplyReport(ctx, serviceID, report(adapters.HealthOK)); err != nil {
		t.Fatalf("first poll: %v", err)
	}
	if _, err := st.ApplyReport(ctx, serviceID, report(adapters.HealthMajor)); err != nil {
		t.Fatalf("second poll: %v", err)
	}

	n, _, _ := pushNotifier(t, st)
	if err := n.drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if got.count() != 1 {
		t.Fatalf("guest push calls = %d, want 1", got.count())
	}
	var payload pushPayload
	if err := json.Unmarshal(decryptPushBody(t, got.last(t).body, keys), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(payload.Title, "Major outage") || payload.URL != "https://downradar.info/"+slug {
		t.Errorf("guest payload = %+v", payload)
	}

	// The guest channel's test endpoint sends the marked test to its device.
	channel, err := st.PushChannelByToken(ctx, result.PushToken)
	if err != nil {
		t.Fatalf("PushChannelByToken: %v", err)
	}
	testResult, err := n.TestChannelPush(ctx, channel.ChannelID, serviceID)
	if err != nil || !testResult.OK || testResult.Devices != 1 {
		t.Fatalf("TestChannelPush = %+v, %v", testResult, err)
	}
}

func TestWebPushIsOffWithoutVAPIDKeys(t *testing.T) {
	st := testStore(t)
	user := noticeSubscriber(t, st)
	server, got := newPushReceiver(t)
	keys := newReceiverKeys(t)
	slug := pushVendor(t, st, user.ID, store.PushSubscriptionInput{
		Endpoint: server.URL + "/ok", P256dh: keys.p256dh, Auth: keys.auth,
	})
	_ = slug

	n := New(st, &fakeSender{}, "https://downradar.info", time.Second, quietLogger())
	if err := n.drain(context.Background()); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if got.count() != 0 {
		t.Error("a push was sent without VAPID keys")
	}
	devices, _ := st.UserPushSubscriptions(context.Background(), user.ID)
	if len(devices) == 0 || devices[0].LastFailureAt != nil {
		t.Errorf("device should stay registered and untouched while push is off: %+v", devices)
	}
	statuses, _ := st.ChannelDeliveryStatuses(context.Background(), user.ID, mustServiceID(t, st, slug))
	if len(statuses) == 0 || statuses[0].Error == "" {
		t.Errorf("channel failure not recorded: %+v", statuses)
	}
}
