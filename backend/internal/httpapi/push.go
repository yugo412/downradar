package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"downradar.info/backend/internal/store"
)

type pushSubscriptionRequest struct {
	Endpoint  string `json:"endpoint"`
	P256dh    string `json:"p256dh"`
	Auth      string `json:"auth"`
	Label     string `json:"label"`
	UserAgent string `json:"userAgent"`
}

type pushTestRequest struct {
	DeviceID int64 `json:"deviceId"`
}

func (h *handlers) listPushDevices(w http.ResponseWriter, r *http.Request) {
	user := h.user(r)
	devices, err := h.store.UserPushSubscriptions(r.Context(), user.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	views := make([]map[string]any, 0, len(devices))
	for _, device := range devices {
		views = append(views, map[string]any{
			"id":            device.ID,
			"label":         device.Label,
			"userAgent":     device.UserAgent,
			"createdAt":     device.CreatedAt,
			"updatedAt":     device.UpdatedAt,
			"lastUsedAt":    device.LastUsedAt,
			"lastFailureAt": device.LastFailureAt,
			"error":         device.LastError,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"devices":    views,
		"maxDevices": store.MaxPushSubscriptionsPerAccount,
		"enabled":    h.pushEnabled,
		"publicKey":  h.pushPublicKey,
	})
}

func (h *handlers) registerPushDevice(w http.ResponseWriter, r *http.Request) {
	if !h.pushEnabled {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Web push is not available right now",
		})
		return
	}

	var body pushSubscriptionRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}

	endpoint, p256dh, authKey, problem := parsePushSubscription(body)
	if problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}

	user := h.user(r)
	device, err := h.store.RegisterPushSubscription(r.Context(), user.ID, store.PushSubscriptionInput{
		Endpoint:  endpoint,
		P256dh:    p256dh,
		Auth:      authKey,
		Label:     strings.TrimSpace(body.Label),
		UserAgent: strings.TrimSpace(r.UserAgent()),
	})
	if errors.Is(err, store.ErrPushLimit) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "This account has reached its limit of push devices. Remove one from the alerts page first.",
		})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}

	h.log.Info("push device registered", "user", user.Email, "device", device.ID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"device": map[string]any{
			"id":            device.ID,
			"label":         device.Label,
			"userAgent":     device.UserAgent,
			"createdAt":     device.CreatedAt,
			"updatedAt":     device.UpdatedAt,
			"lastUsedAt":    device.LastUsedAt,
			"lastFailureAt": device.LastFailureAt,
			"error":         device.LastError,
		},
	})
}

func (h *handlers) deletePushDevice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Push device not found"})
		return
	}
	err = h.store.DeletePushSubscription(r.Context(), h.user(r).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Push device not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) deletePushDeviceByEndpoint(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}
	endpoint := strings.TrimSpace(body.Endpoint)
	if endpoint == "" || len(endpoint) > 2048 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "A push endpoint is required"})
		return
	}
	if err := h.store.DeletePushSubscriptionByEndpoint(r.Context(), h.user(r).ID, endpoint); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) testPush(w http.ResponseWriter, r *http.Request) {
	if !h.alertsEnabled || !h.pushEnabled || h.notifier == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Web push is not available right now",
		})
		return
	}

	var body pushTestRequest
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body)
	}

	svc, err := h.alertService(r, r.PathValue("slug"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Vendor not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}

	result, err := h.notifier.TestPush(r.Context(), h.user(r).ID, body.DeviceID, svc.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Push device not found"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":      false,
			"devices": result.Devices,
			"error":   result.Error,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      result.OK,
		"devices": result.Devices,
	})
}

func parsePushSubscription(body pushSubscriptionRequest) (string, string, string, string) {
	endpoint := strings.TrimSpace(body.Endpoint)
	p256dh := strings.TrimSpace(body.P256dh)
	authKey := strings.TrimSpace(body.Auth)

	if endpoint == "" || len(endpoint) > 2048 {
		return "", "", "", "a push endpoint is required"
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return "", "", "", "that does not look like a push endpoint"
	}
	if parsed.Scheme != "https" {
		// Only the local mock push endpoint used in development may be plain HTTP;
		// real push services (FCM, Mozilla, Apple) are always HTTPS.
		host := parsed.Hostname()
		if parsed.Scheme != "http" || (host != "localhost" && host != "127.0.0.1" && host != "::1") {
			return "", "", "", "that does not look like a push endpoint"
		}
	}
	if p256dh == "" || len(p256dh) > 256 || authKey == "" || len(authKey) > 256 {
		return "", "", "", "push subscription keys are required"
	}
	return endpoint, p256dh, authKey, ""
}

// guestPushChannel resolves the token of a guest alert's push channel. A token
// of an account channel is refused here because its devices belong to the
// signed-in device endpoints instead.
func (h *handlers) guestPushChannel(w http.ResponseWriter, r *http.Request) (store.GuestPushChannel, bool) {
	channel, err := h.store.PushChannelByToken(r.Context(), r.PathValue("token"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "This push link is not valid"})
		return store.GuestPushChannel{}, false
	}
	if err != nil {
		h.fail(w, r, err)
		return store.GuestPushChannel{}, false
	}
	if channel.UserID != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "sign in to manage this device",
		})
		return store.GuestPushChannel{}, false
	}
	return channel, true
}

func (h *handlers) listChannelPushDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	channel, ok := h.guestPushChannel(w, r)
	if !ok {
		return
	}
	devices, err := h.store.ChannelPushSubscriptions(r.Context(), channel.ChannelID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	views := make([]map[string]any, 0, len(devices))
	for _, device := range devices {
		views = append(views, map[string]any{
			"id":            device.ID,
			"label":         device.Label,
			"userAgent":     device.UserAgent,
			"createdAt":     device.CreatedAt,
			"lastUsedAt":    device.LastUsedAt,
			"lastFailureAt": device.LastFailureAt,
			"error":         device.LastError,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"devices":    views,
		"maxDevices": store.MaxPushSubscriptionsPerChannel,
		"enabled":    h.pushEnabled,
	})
}

func (h *handlers) registerChannelPushDevice(w http.ResponseWriter, r *http.Request) {
	if !h.pushEnabled {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Web push is not available right now"})
		return
	}
	channel, ok := h.guestPushChannel(w, r)
	if !ok {
		return
	}
	var body pushSubscriptionRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}
	endpoint, key, authKey, problem := parsePushSubscription(body)
	if problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}
	device, err := h.store.RegisterChannelPushSubscription(r.Context(), channel.ChannelID, store.PushSubscriptionInput{
		Endpoint:  endpoint,
		P256dh:    key,
		Auth:      authKey,
		Label:     strings.TrimSpace(body.Label),
		UserAgent: strings.TrimSpace(r.UserAgent()),
	})
	if errors.Is(err, store.ErrPushLimit) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "This alert has reached its limit of push devices.",
		})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"device": map[string]any{
			"id":         device.ID,
			"label":      device.Label,
			"userAgent":  device.UserAgent,
			"createdAt":  device.CreatedAt,
			"lastUsedAt": device.LastUsedAt,
		},
	})
}

func (h *handlers) deleteChannelPushDevice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	channel, ok := h.guestPushChannel(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Push device not found"})
		return
	}
	if err := h.store.DeleteChannelPushSubscription(r.Context(), channel.ChannelID, id); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) deleteChannelPushDeviceByEndpoint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	channel, ok := h.guestPushChannel(w, r)
	if !ok {
		return
	}
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}
	endpoint := strings.TrimSpace(body.Endpoint)
	if endpoint == "" || len(endpoint) > 2048 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "A push endpoint is required"})
		return
	}
	if err := h.store.DeleteChannelPushSubscriptionByEndpoint(r.Context(), channel.ChannelID, endpoint); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testChannelPush sends a made-up change to a guest alert's push devices, the
// same way the signed-in test endpoint tries an account's devices.
func (h *handlers) testChannelPush(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.alertsEnabled || !h.pushEnabled || h.notifier == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Web push is not available right now"})
		return
	}
	channel, ok := h.guestPushChannel(w, r)
	if !ok {
		return
	}
	result, err := h.notifier.TestChannelPush(r.Context(), channel.ChannelID, channel.ServiceID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":      false,
			"devices": result.Devices,
			"error":   result.Error,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": result.OK, "devices": result.Devices})
}
