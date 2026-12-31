package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"downradar.info/backend/internal/store"
)

// pushTTL is how long a push service may hold a notification for a device that
// is offline. A status change is worth a day; an old one after that is noise.
const pushTTL = 24 * 60 * 60

// pushPayload is what the service worker receives. It carries enough to draw a
// notification and open the right page without another request, and never
// carries a private token or another account's data.
type pushPayload struct {
	Title    string        `json:"title"`
	Body     string        `json:"body"`
	Tag      string        `json:"tag,omitempty"`
	URL      string        `json:"url"`
	Status   string        `json:"status,omitempty"`
	Service  string        `json:"service,omitempty"`
	Event    string        `json:"event,omitempty"`
	Incident *pushIncident `json:"incident,omitempty"`
	Test     bool          `json:"test,omitempty"`
}

// pushIncident is the incident snapshot a push notification carries: the
// incident itself for an incident event, or the open incident shown beneath a
// status notification.
type pushIncident struct {
	ID     int64  `json:"id,omitempty"`
	Title  string `json:"title"`
	Status string `json:"status,omitempty"`
	Impact string `json:"impact,omitempty"`
	URL    string `json:"url,omitempty"`
}

// PushResult is what one test push came back with, for the alert page.
type PushResult struct {
	OK      bool   `json:"ok"`
	Devices int    `json:"devices"`
	Error   string `json:"error"`
}

// pushStatusError is a push service refusal that should be handled differently
// from a transient failure: 404 and 410 mean the subscription is gone for good.
type pushStatusError struct {
	Status int
	Body   string
}

func (e pushStatusError) Error() string {
	body := strings.TrimSpace(e.Body)
	if body == "" {
		return fmt.Sprintf("push service answered %d", e.Status)
	}
	return fmt.Sprintf("push service answered %d: %s", e.Status, body)
}

func pushGone(err error) bool {
	var status pushStatusError
	if errors.As(err, &status) {
		return status.Status == http.StatusNotFound || status.Status == http.StatusGone
	}
	return false
}

// pushMessage is the wording of one notification. It follows the other channels:
// the title names what changed and to which state, the body names the move and
// the time, and the tag collapses repeated updates for the same thing.
func (n *Notifier) pushMessage(alert store.PendingAlert, test bool) pushPayload {
	label := vendorLabel(alert.VendorName, alert.VendorRegion)
	what := label
	if alert.ComponentName != "" {
		what = fmt.Sprintf("%s on %s", alert.ComponentName, label)
	}

	eventKind := alert.EventKind
	if eventKind == "" {
		eventKind = store.EventStatus
	}
	incidentEvent := store.IsIncidentEvent(eventKind)

	title := fmt.Sprintf("%s is now %s", what, badgeFor(alert.ToStatus).Label)
	body := fmt.Sprintf("From %s to %s at %s.",
		badgeFor(alert.FromStatus).Label, badgeFor(alert.ToStatus).Label,
		alert.ChangedAt.UTC().Format("2006-01-02 15:04 MST"))
	url := n.pageURL(alert.VendorSlug, alert.VendorVisibility)
	tag := alert.VendorSlug
	if alert.ComponentName != "" {
		tag = alert.VendorSlug + ":" + alert.ComponentName
	}
	if incidentEvent {
		title, body = incidentNotificationCopy(alert)
		url = n.incidentURL(alert)
		if alert.Incident != nil && alert.Incident.SourceID != "" {
			tag = alert.VendorSlug + ":incident:" + alert.Incident.SourceID
		} else {
			tag = alert.VendorSlug + ":incident"
		}
	}
	if test {
		title = "Test: " + title
		body = "This is a test notification from DownRadar. " + body
	}

	var incident *pushIncident
	if alert.Incident != nil && alert.Incident.Title != "" {
		incident = &pushIncident{
			ID:     alert.Incident.ID,
			Title:  alert.Incident.Title,
			Status: alert.Incident.Status,
			Impact: alert.Incident.Impact,
		}
		if incidentEvent {
			incident.URL = n.incidentURL(alert)
		}
	}

	return pushPayload{
		Title:    title,
		Body:     body,
		Tag:      tag,
		URL:      url,
		Status:   alert.ToStatus,
		Service:  alert.VendorSlug,
		Event:    eventKind,
		Incident: incident,
		Test:     test,
	}
}

// sendPush delivers one alert to every device registered on the account. A
// device the push service reports as gone (404/410) is removed; any other
// failure leaves the delivery queued for the existing retry loop.
func (n *Notifier) sendPush(ctx context.Context, alert store.PendingAlert) error {
	if !n.PushEnabled() {
		return errors.New("web push is not configured")
	}
	devices, err := n.pushDevices(ctx, alert.UserID, alert.ChannelID)
	if err != nil {
		return fmt.Errorf("read push devices: %w", err)
	}
	if len(devices) == 0 {
		return errors.New("the alert has no push devices")
	}

	message, err := json.Marshal(n.pushMessage(alert, false))
	if err != nil {
		return fmt.Errorf("write the push message: %w", err)
	}

	var delivered int
	var firstErr error
	for _, device := range devices {
		if err := n.pushOne(ctx, device, message, alert.VendorSlug); err != nil {
			if pushGone(err) {
				if delErr := n.store.DeletePushSubscriptionByID(ctx, device.ID); delErr != nil {
					n.log.Warn("failed to remove gone push device", "device", device.ID, "error", delErr)
				}
				firstErr = err
				continue
			}
			_ = n.store.RecordPushFailure(ctx, device.ID, err.Error())
			firstErr = err
			continue
		}
		_ = n.store.RecordPushSuccess(ctx, device.ID)
		delivered++
	}
	if delivered == 0 && firstErr != nil {
		return firstErr
	}
	return nil
}

// pushDevices reads the devices a push channel delivers to: the account's
// devices when the alert belongs to a signed-in subscriber, or the guest
// channel's own devices when it does not.
func (n *Notifier) pushDevices(ctx context.Context, userID *int64, channelID int64) ([]store.PushSubscription, error) {
	if userID != nil {
		return n.store.UserPushSubscriptions(ctx, *userID)
	}
	if channelID == 0 {
		return nil, errors.New("the push way has no channel")
	}
	return n.store.ChannelPushSubscriptions(ctx, channelID)
}

// TestPush sends a made-up change to one device (or every device) registered on
// an account, so the alert page can verify a device before relying on it.
func (n *Notifier) TestPush(ctx context.Context, userID, deviceID, serviceID int64) (PushResult, error) {
	devices, err := n.store.UserPushSubscriptions(ctx, userID)
	if err != nil {
		return PushResult{Error: err.Error()}, err
	}
	if deviceID != 0 {
		one, err := n.store.PushSubscriptionByID(ctx, userID, deviceID)
		if err != nil {
			return PushResult{Error: "push device not found"}, err
		}
		devices = []store.PushSubscription{one}
	}
	return n.testPush(ctx, serviceID, devices)
}

// TestChannelPush sends the same test notification to a guest alert's push
// devices, addressed by its channel id.
func (n *Notifier) TestChannelPush(ctx context.Context, channelID, serviceID int64) (PushResult, error) {
	devices, err := n.store.ChannelPushSubscriptions(ctx, channelID)
	if err != nil {
		return PushResult{Error: err.Error()}, err
	}
	return n.testPush(ctx, serviceID, devices)
}

func (n *Notifier) testPush(ctx context.Context, serviceID int64, devices []store.PushSubscription) (PushResult, error) {
	if !n.PushEnabled() {
		return PushResult{Error: "web push is not configured"}, errors.New("web push is not configured")
	}

	snapshot, err := n.store.ServiceSnapshot(ctx, serviceID)
	if err != nil {
		return PushResult{Error: err.Error()}, err
	}
	alert := store.PendingAlert{
		Kind:             store.ChannelPush,
		ServiceID:        serviceID,
		VendorName:       snapshot.Name,
		VendorSlug:       snapshot.Slug,
		VendorRegion:     snapshot.Region,
		VendorVisibility: snapshot.Visibility,
		VendorKind:       snapshot.Kind,
		FromStatus:       "ok",
		ToStatus:         "major",
		ChangedAt:        time.Now(),
	}
	if len(snapshot.Components) > 0 {
		alert.ComponentName = snapshot.Components[0].Name
	}
	if len(devices) == 0 {
		return PushResult{Error: "no push devices are registered"}, errors.New("no push devices are registered")
	}

	message, err := json.Marshal(n.pushMessage(alert, true))
	if err != nil {
		return PushResult{Error: err.Error()}, err
	}

	var delivered int
	var firstErr error
	for _, device := range devices {
		if err := n.pushOne(ctx, device, message, alert.VendorSlug); err != nil {
			if pushGone(err) {
				_ = n.store.DeletePushSubscriptionByID(ctx, device.ID)
			} else {
				_ = n.store.RecordPushFailure(ctx, device.ID, err.Error())
			}
			firstErr = err
			continue
		}
		_ = n.store.RecordPushSuccess(ctx, device.ID)
		delivered++
	}
	if delivered == 0 && firstErr != nil {
		return PushResult{Devices: len(devices), Error: firstErr.Error()}, firstErr
	}
	return PushResult{OK: true, Devices: delivered}, nil
}

// pushOne encrypts and sends one payload to one device. webpush-go returns a
// response even for non-2xx answers, so the status is read before closing.
func (n *Notifier) pushOne(ctx context.Context, device store.PushSubscription, message []byte, slug string) error {
	sub := &webpush.Subscription{
		Endpoint: device.Endpoint,
		Keys: webpush.Keys{
			P256dh: device.P256dh,
			Auth:   device.Auth,
		},
	}
	options := &webpush.Options{
		Subscriber:      n.vapidSubject,
		VAPIDPublicKey:  n.vapidPublicKey,
		VAPIDPrivateKey: n.vapidPrivateKey,
		TTL:             pushTTL,
		Topic:           pushTopic(slug),
		Urgency:         webpush.UrgencyHigh,
		HTTPClient:      n.client,
	}

	resp, err := webpush.SendNotificationWithContext(ctx, message, sub, options)
	if err != nil {
		return fmt.Errorf("call the push service: %w", err)
	}
	if resp == nil {
		return errors.New("the push service gave no answer")
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body := ""
		if resp.Body != nil {
			buf := make([]byte, 512)
			count, _ := resp.Body.Read(buf)
			body = string(buf[:count])
		}
		return pushStatusError{Status: resp.StatusCode, Body: body}
	}
	return nil
}

// pushTopic is the RFC 8030 Topic header value, capped to 32 characters. It
// lets a push service replace an undelivered message for the same service
// instead of queueing a pile of stale statuses.
func pushTopic(slug string) string {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, slug)
	if len(clean) > 32 {
		clean = clean[:32]
	}
	return clean
}
