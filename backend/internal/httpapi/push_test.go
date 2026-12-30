package httpapi

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	webpush "github.com/SherClockHolmes/webpush-go"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

func pushKeys(t *testing.T) (string, string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatalf("auth: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		base64.RawURLEncoding.EncodeToString(auth)
}

func pushBody(endpoint string, t *testing.T) string {
	t.Helper()
	p256dh, authKey := pushKeys(t)
	return fmt.Sprintf(`{"endpoint":%q,"p256dh":%q,"auth":%q,"label":"Chrome on Linux","userAgent":"Test UA"}`,
		endpoint, p256dh, authKey)
}

func TestPushDevicesNeedASession(t *testing.T) {
	_, router := testRouter(t)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/push/devices", ""},
		{http.MethodPost, "/api/v1/push/devices", `{}`},
		{http.MethodDelete, "/api/v1/push/devices/1", ""},
	} {
		rec := call(t, router, tc.method, tc.path, tc.body, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestPushDevicesRegisterListAndRemove(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.PushEnabled = true
		opts.PushPublicKey = "test-public-key"
	})
	user := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, user)

	rec := call(t, router, http.MethodPost, "/api/v1/push/devices",
		pushBody("https://push.example/one", t), cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Device map[string]any `json:"device"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, secret := range []string{"endpoint", "p256dh", "auth"} {
		if _, ok := created.Device[secret]; ok {
			t.Errorf("register answer exposed %s: %v", secret, created.Device)
		}
	}

	rec = call(t, router, http.MethodPost, "/api/v1/push/devices",
		pushBody("https://push.example/two", t), cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second register = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	rec = call(t, router, http.MethodGet, "/api/v1/push/devices", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Devices    []map[string]any `json:"devices"`
		MaxDevices int              `json:"maxDevices"`
		Enabled    bool             `json:"enabled"`
		PublicKey  string           `json:"publicKey"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Devices) != 2 || !listed.Enabled || listed.PublicKey != "test-public-key" {
		t.Errorf("listed = %+v", listed)
	}
	for _, device := range listed.Devices {
		for _, secret := range []string{"endpoint", "p256dh", "auth"} {
			if _, ok := device[secret]; ok {
				t.Errorf("list exposed %s", secret)
			}
		}
	}

	id := int64(listed.Devices[0]["id"].(float64))
	rec = call(t, router, http.MethodDelete, fmt.Sprintf("/api/v1/push/devices/%d", id), "", cookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204: %s", rec.Code, rec.Body.String())
	}

	// Another account cannot remove this one's device.
	other := testUser(t, st, auth.RoleSubscriber)
	otherCookie := sessionFor(t, st, other)
	remaining := int64(listed.Devices[1]["id"].(float64))
	rec = call(t, router, http.MethodDelete, fmt.Sprintf("/api/v1/push/devices/%d", remaining), "", otherCookie)
	if rec.Code != http.StatusNotFound {
		t.Errorf("other account delete = %d, want 404", rec.Code)
	}

	// The browser's own unsubscribe removes by endpoint.
	endpoint := "https://push.example/two"
	rec = call(t, router, http.MethodDelete, "/api/v1/push/devices",
		fmt.Sprintf(`{"endpoint":%q}`, endpoint), cookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete by endpoint = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if devices, _ := st.UserPushSubscriptions(context.Background(), user.ID); len(devices) != 0 {
		t.Errorf("devices left = %d, want 0", len(devices))
	}
}

func TestPushRegistrationValidation(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.PushEnabled = true
	})
	user := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, user)

	for _, body := range []string{
		`{}`,
		pushBody("http://push.example/plain", t),
		`{"endpoint":"https://push.example/x","p256dh":"","auth":"abc"}`,
		`not json`,
	} {
		rec := call(t, router, http.MethodPost, "/api/v1/push/devices", body, cookie)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", body, rec.Code)
		}
	}

	off, offRouter, _ := testRouterWithOptions(t, nil)
	offUser := testUser(t, off, auth.RoleSubscriber)
	offCookie := sessionFor(t, off, offUser)
	rec := call(t, offRouter, http.MethodPost, "/api/v1/push/devices",
		pushBody("https://push.example/off", t), offCookie)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("registration while off = %d, want 503", rec.Code)
	}
}

func TestPushAlertWaySavesPausesAndRefusesGuests(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.PushEnabled = true
		opts.PushPublicKey = "test-public-key"
	})
	slug := alertVendor(t, st)
	user := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, user)

	rec := call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts",
		`{"push":true,"wholeService":true}`, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("subscribe push = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	rec = call(t, router, http.MethodGet, "/api/v1/vendors/"+slug+"/alerts", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("read bell = %d: %s", rec.Code, rec.Body.String())
	}
	var bell map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &bell); err != nil {
		t.Fatalf("decode bell: %v", err)
	}
	if bell["push"] != true || bell["pushPaused"] != false || bell["pushEnabled"] != true ||
		bell["pushPublicKey"] != "test-public-key" {
		t.Errorf("bell push fields = %v", bell)
	}

	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts/pause",
		`{"kind":"push","paused":true}`, cookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("pause push = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodGet, "/api/v1/vendors/"+slug+"/alerts", "", cookie)
	_ = json.Unmarshal(rec.Body.Bytes(), &bell)
	if bell["pushPaused"] != true {
		t.Errorf("pushPaused = %v, want true", bell["pushPaused"])
	}

	// A guest can enable push on the whole vendor with a browser subscription
	// and gets the channel token back; components are still subscriber-only.
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts",
		`{"push":true,"wholeService":true}`, "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("guest push without a device = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	guestBody := fmt.Sprintf(`{"push":true,"wholeService":true,"pushSubscription":%s}`,
		pushBody("https://push.example/guest-one", t))
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts", guestBody, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("guest push with a device = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var guestAnswer struct {
		PushToken string `json:"pushToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &guestAnswer); err != nil || guestAnswer.PushToken == "" {
		t.Fatalf("guest push token = %q, err %v", guestAnswer.PushToken, err)
	}
	// A guest cannot pick components for push.
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts",
		`{"push":true,"wholeService":false,"components":["c1"]}`, "")
	if rec.Code != http.StatusConflict && rec.Code != http.StatusBadRequest {
		t.Errorf("guest push with components = %d, want 409/400: %s", rec.Code, rec.Body.String())
	}
	// The guest token lists and tests the guest channel's devices without a session.
	rec = call(t, router, http.MethodGet, "/api/v1/push/guest/"+guestAnswer.PushToken+"/devices", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Chrome on Linux") {
		t.Errorf("guest device list = %d: %s", rec.Code, rec.Body.String())
	}
	rec = call(t, router, http.MethodGet, "/api/v1/vendors/"+slug+"/alert?token="+guestAnswer.PushToken, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"push":true`) {
		t.Errorf("guest alert read = %d: %s", rec.Code, rec.Body.String())
	}

	// Push reports on what is picked, like the other account channels.
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts",
		`{"push":true,"wholeService":false,"components":[]}`, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("push with no target = %d, want 400", rec.Code)
	}

	// Without VAPID configuration the channel is refused with 503.
	off, offRouter, _ := testRouterWithOptions(t, nil)
	offSlug := alertVendor(t, off)
	offUser := testUser(t, off, auth.RoleSubscriber)
	offCookie := sessionFor(t, off, offUser)
	rec = call(t, offRouter, http.MethodPost, "/api/v1/vendors/"+offSlug+"/alerts",
		`{"push":true,"wholeService":true}`, offCookie)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("push while VAPID off = %d, want 503", rec.Code)
	}
}

func TestPushTestEndpointUsesSavedDevices(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		calls++
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("GenerateVAPIDKeys: %v", err)
	}

	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.PushEnabled = true
		opts.PushPublicKey = pub
		opts.Notifier = opts.Notifier.WithVAPID(pub, priv, "mailto:alerts@downradar.test")
	})
	slug := alertVendor(t, st)
	user := testUser(t, st, auth.RoleSubscriber)
	cookie := sessionFor(t, st, user)

	p256dh, authKey := pushKeys(t)
	if _, err := st.RegisterPushSubscription(context.Background(), user.ID, store.PushSubscriptionInput{
		Endpoint: server.URL + "/ok",
		P256dh:   p256dh,
		Auth:     authKey,
		Label:    "Test device",
	}); err != nil {
		t.Fatalf("RegisterPushSubscription: %v", err)
	}

	rec := call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts/push/test", `{}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("push test = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var answer struct {
		OK      bool `json:"ok"`
		Devices int  `json:"devices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !answer.OK || answer.Devices != 1 || calls != 1 {
		t.Errorf("answer = %+v, calls = %d", answer, calls)
	}

	// A second account cannot test this account's device id.
	other := testUser(t, st, auth.RoleSubscriber)
	otherCookie := sessionFor(t, st, other)
	devices, _ := st.UserPushSubscriptions(context.Background(), user.ID)
	rec = call(t, router, http.MethodPost, "/api/v1/vendors/"+slug+"/alerts/push/test",
		fmt.Sprintf(`{"deviceId":%d}`, devices[0].ID), otherCookie)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusBadGateway {
		t.Errorf("other account test = %d, want 404 or 502: %s", rec.Code, rec.Body.String())
	}
}
