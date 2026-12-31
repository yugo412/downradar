// Package notify sends what a status change earns: an email, a Telegram, Slack,
// Discord, Teams, Lark or ntfy message, or a webhook call, and mirrors a delivered
// alert into the account's feed. The change writes its deliveries in the same
// transaction that records it; this loop drains them and retries a failure.
package notify

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"downradar.info/backend/internal/mail"
	"downradar.info/backend/internal/store"
)

// Sender delivers one message. The SMTP mailer is the real one; tests pass a
// fake, so the loop can be exercised without a server.
type Sender interface {
	Send(ctx context.Context, to, subject, body string) error
}

const (
	batchSize   = 50
	maxAttempts = 3

	// webhookTimeout is how long one call may take before it counts as failed: a
	// receiver that has not answered by then is not going to, and the delivery is
	// better off recorded than stuck.
	webhookTimeout = 10 * time.Second
)

type Notifier struct {
	store     *store.Store
	sender    Sender
	client    *http.Client
	publicURL string
	interval  time.Duration
	log       *slog.Logger

	// telegramAPI is where the Bot API lives, which a self-hosted bot can move.
	// The bot itself belongs to the subscriber, so its token travels with each
	// channel rather than with the sender.
	telegramAPI string

	// VAPID keys identify the site to push services. They are configuration, not
	// per-process secrets: rotating them invalidates every browser subscription.
	// Empty keys mean Web Push is off and the channel is not offered.
	vapidPublicKey  string
	vapidPrivateKey string
	vapidSubject    string
	pruneTicker     time.Duration
}

func New(st *store.Store, sender Sender, publicURL string, interval time.Duration, log *slog.Logger) *Notifier {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &Notifier{
		store:     st,
		sender:    sender,
		client:    &http.Client{Timeout: webhookTimeout},
		publicURL: strings.TrimSuffix(publicURL, "/"),
		interval:  interval,
		log:       log,
	}
}

// WithTelegram tells the notifier where the Bot API lives. The bot tokens
// themselves travel with the channels, since each subscriber brings their own.
func (n *Notifier) WithTelegram(apiBase string) *Notifier {
	n.telegramAPI = strings.TrimSpace(apiBase)
	return n
}

// WithVAPID gives the notifier the site's Web Push keys and subject. Empty keys
// leave Web Push off; the keys are never generated here.
func (n *Notifier) WithVAPID(publicKey, privateKey, subject string) *Notifier {
	n.vapidPublicKey = strings.TrimSpace(publicKey)
	n.vapidPrivateKey = strings.TrimSpace(privateKey)
	// webpush-go adds the mailto: scheme itself unless the subject is an https
	// URL, so keeping the prefix here would produce mailto:mailto:...
	subject = strings.TrimSpace(subject)
	if len(subject) >= len("mailto:") && strings.EqualFold(subject[:len("mailto:")], "mailto:") {
		subject = subject[len("mailto:"):]
	}
	n.vapidSubject = subject
	return n
}

// PushEnabled reports whether the notifier has both VAPID keys and can send
// Web Push notifications.
func (n *Notifier) PushEnabled() bool {
	return n.vapidPublicKey != "" && n.vapidPrivateKey != ""
}

// pageURL is where a message sends the reader: a public service has its public
// page at /slug, while a private one lives in the signed-in dashboard at
// /services/slug so its recipient can open it.
func (n *Notifier) pageURL(slug, visibility string) string {
	if visibility == store.VisibilityPrivate {
		return fmt.Sprintf("%s/services/%s", n.publicURL, slug)
	}
	return fmt.Sprintf("%s/%s", n.publicURL, slug)
}

// vendorLabel is how a message names a service: its name, with the region in
// parentheses when it has one. The site draws the region on its own; a plain
// sentence cannot.
func vendorLabel(name, region string) string {
	if region != "" {
		return fmt.Sprintf("%s (%s)", name, region)
	}
	return name
}

// pageLinkLabel keeps a monitor message from calling itself a status page.
func pageLinkLabel(kind string) string {
	if kind == store.ServiceKindMonitor {
		return "Open monitor"
	}
	return "Open status page"
}

// emailActionLabel is the button wording in an alert email.
func emailActionLabel(kind string) string {
	if kind == store.ServiceKindMonitor {
		return "View the monitor"
	}
	return "View the live status"
}

// userAgent names this sender on an outbound call, so a receiver sees the site
// rather than the Go client's default. A webhook that sets its own User-Agent
// keeps it.
func (n *Notifier) userAgent() string {
	if n.publicURL == "" {
		return "DownRadar"
	}
	return "DownRadar (+" + n.publicURL + ")"
}

func (n *Notifier) Run(ctx context.Context) {
	n.log.Info("alert sender started", "interval", n.interval, "public_url", n.publicURL)

	lastPrune := time.Time{}
	for {
		if err := n.drain(ctx); err != nil && ctx.Err() == nil {
			n.log.Error("alert delivery pass failed", "error", err)
		}
		if time.Since(lastPrune) >= 24*time.Hour {
			lastPrune = time.Now()
			if removed, err := n.store.PrunePushSubscriptions(ctx, time.Now().Add(-store.PushSubscriptionMaxAge)); err != nil {
				if ctx.Err() == nil {
					n.log.Warn("failed to prune stale push devices", "error", err)
				}
			} else if removed > 0 {
				n.log.Info("pruned stale push devices", "count", removed)
			}
		}

		select {
		case <-ctx.Done():
			n.log.Info("alert sender stopped")
			return
		case <-time.After(n.interval):
		}
	}
}

func (n *Notifier) drain(ctx context.Context) error {
	pending, err := n.store.PendingAlerts(ctx, maxAttempts, batchSize)
	if err != nil {
		return err
	}

	for _, alert := range pending {
		var err error
		switch alert.Kind {
		case store.ChannelWebhook:
			err = n.sendWebhook(ctx, alert)
		case store.ChannelTelegram:
			err = n.sendTelegram(ctx, alert)
		case store.ChannelSlack:
			err = n.sendSlack(ctx, alert)
		case store.ChannelDiscord:
			err = n.sendDiscord(ctx, alert)
		case store.ChannelLark:
			err = n.sendLark(ctx, alert)
		case store.ChannelNtfy:
			err = n.sendNtfy(ctx, alert)
		case store.ChannelTeams:
			err = n.sendTeams(ctx, alert)
		case store.ChannelPush:
			err = n.sendPush(ctx, alert)
		default:
			err = n.sendEmail(ctx, alert)
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			n.log.Warn("alert delivery failed", "kind", alert.Kind, "vendor", alert.VendorSlug,
				"attempt", alert.Attempts+1, "error", err)
			n.recordChannelAttempt(ctx, alert.ChannelID, err)
			if recErr := n.store.FailedAlert(ctx, alert.ID, alert.ToStatus, alert.ChangedAt, err.Error()); recErr != nil {
				n.log.Error("failed to record the alert failure", "id", alert.ID, "error", recErr)
			}
			if alert.Attempts == 0 {
				n.notifyAlertFailure(ctx, alert, err)
			}
			continue
		}

		n.recordChannelAttempt(ctx, alert.ChannelID, nil)
		n.notifySubscriber(ctx, alert)
		if err := n.store.SentAlert(ctx, alert.ID, alert.ToStatus, alert.ChangedAt); err != nil {
			n.log.Error("failed to mark the alert sent", "id", alert.ID, "error", err)
			continue
		}
		if alert.Attempts > 0 {
			n.notifyAlertRecovery(ctx, alert)
		}
		n.log.Info("alert sent", "kind", alert.Kind, "vendor", alert.VendorSlug, "status", alert.ToStatus)
	}

	return nil
}

// recordChannelAttempt keeps the last real delivery result beside the channel,
// so its page can say whether the last message arrived without keeping a log.
func (n *Notifier) recordChannelAttempt(ctx context.Context, channelID int64, deliveryErr error) {
	message := ""
	if deliveryErr != nil {
		message = deliveryErr.Error()
	}
	if err := n.store.RecordChannelAttempt(ctx, channelID, message); err != nil {
		n.log.Error("failed to record the channel attempt", "channel", channelID, "error", err)
	}
}

// notifyAlertFailure writes the first failed attempt to the staff feed. A retry
// that fails again is the same event, so only the first one is announced.
func (n *Notifier) notifyAlertFailure(ctx context.Context, alert store.PendingAlert, deliveryErr error) {
	n.notifyStaffDelivery(ctx, alert,
		fmt.Sprintf("Alert delivery failed for %s", vendorLabel(alert.VendorName, alert.VendorRegion)),
		fmt.Sprintf("An alert delivered by %s failed: %s.", alert.Kind, deliveryErr))
}

// notifyAlertRecovery closes the loop when a retry goes through after a failed
// attempt. An alert that worked first time is not an event.
func (n *Notifier) notifyAlertRecovery(ctx context.Context, alert store.PendingAlert) {
	n.notifyStaffDelivery(ctx, alert,
		fmt.Sprintf("Alert delivery recovered for %s", vendorLabel(alert.VendorName, alert.VendorRegion)),
		fmt.Sprintf("An alert delivered by %s went through again.", alert.Kind))
}

func (n *Notifier) notifyStaffDelivery(ctx context.Context, alert store.PendingAlert, title, body string) {
	serviceID := alert.ServiceID
	alertID := alert.SubscriptionID
	if _, err := n.store.CreateNotification(ctx, store.NotificationInput{
		Audience:  store.AudienceStaff,
		Title:     title,
		Body:      body,
		ServiceID: &serviceID,
		AlertID:   &alertID,
	}); err != nil {
		n.log.Error("failed to record the alert delivery notice",
			"vendor", alert.VendorSlug, "title", title, "error", err)
	}
}

// notifySubscriber mirrors a delivered alert into the account's own feed. It is
// written after a channel went through, so a paused or failed channel does not
// leave a notice behind. The key covers the subscription, the component and the
// change, so several live channels still write one notice.
func (n *Notifier) notifySubscriber(ctx context.Context, alert store.PendingAlert) {
	if alert.UserID == nil {
		return
	}

	title, body := incidentNotificationCopy(alert)
	eventKind := alert.EventKind
	if eventKind == "" {
		eventKind = store.EventStatus
	}
	var incidentTitle, incidentStatus, incidentImpact, incidentURL string
	if alert.Incident != nil {
		incidentTitle = alert.Incident.Title
		incidentStatus = alert.Incident.Status
		incidentImpact = alert.Incident.Impact
		incidentURL = alert.Incident.URL
	}

	serviceID := alert.ServiceID
	alertID := alert.SubscriptionID
	key := fmt.Sprintf("alert:%d:%d:%d:%s:%s", alert.SubscriptionID, alert.ServiceID,
		alert.ComponentID, alert.ChangedAt.UTC().Format(time.RFC3339Nano), alert.ToStatus)
	if store.IsIncidentEvent(eventKind) {
		incidentKey := ""
		incidentID := int64(0)
		if alert.Incident != nil {
			incidentKey = alert.Incident.SourceID
			incidentID = alert.Incident.ID
		}
		key = fmt.Sprintf("alert:%d:%d:%s:%d:%s:%s", alert.SubscriptionID, alert.ServiceID,
			eventKind, incidentID, incidentKey, alert.ChangedAt.UTC().Format(time.RFC3339Nano))
	}

	if _, err := n.store.CreateNotification(ctx, store.NotificationInput{
		Audience:       store.AudienceSubscribers,
		Recipients:     []int64{*alert.UserID},
		Title:          title,
		Body:           body,
		ServiceID:      &serviceID,
		AlertID:        &alertID,
		DedupeKey:      key,
		EventKind:      eventKind,
		IncidentTitle:  incidentTitle,
		IncidentStatus: incidentStatus,
		IncidentImpact: incidentImpact,
		IncidentURL:    incidentURL,
	}); err != nil {
		n.log.Error("failed to record the subscriber notification",
			"vendor", alert.VendorSlug, "title", title, "error", err)
	}
}

// sendEmail writes the message and hands it to the mailer. A message that cannot
// be written at all is a mistake in the code, since the templates are embedded,
// and the delivery is left with the error rather than sent as an empty email.
func (n *Notifier) sendEmail(ctx context.Context, alert store.PendingAlert) error {
	subject, body, err := n.message(alert)
	if err != nil {
		return fmt.Errorf("write the message: %w", err)
	}
	return n.sender.Send(ctx, alert.Email, subject, body)
}

// message is what the subscriber reads: what changed, when, where to look, and
// the way out. A subscriber who picked components is told which one moved, not
// just the vendor, and the wording itself lives in the email template.
func (n *Notifier) message(alert store.PendingAlert) (string, string, error) {
	if store.IsIncidentEvent(alert.EventKind) {
		return n.incidentMessage(alert)
	}

	label := vendorLabel(alert.VendorName, alert.VendorRegion)
	what := label
	if alert.ComponentName != "" {
		what = fmt.Sprintf("%s on %s", alert.ComponentName, label)
	}

	subject := fmt.Sprintf("%s is now %s", what, badgeFor(alert.ToStatus).Label)
	firstCheck := alert.FromStatus == store.FromFirstCheck
	if firstCheck {
		subject = fmt.Sprintf("First check: %s is %s", what, badgeFor(alert.ToStatus).Label)
	}

	// The summary is reused as the opening line only when it was written after
	// this change. An older sentence describes a state the reader has left.
	summary := ""
	if alert.GeneratedSummary != "" && alert.SummaryGeneratedAt != nil &&
		!alert.SummaryGeneratedAt.Before(alert.ChangedAt) {
		summary = alert.GeneratedSummary
	}

	var incidentTitle, incidentStatus, incidentImpact, incidentURL string
	if alert.Incident != nil && alert.Incident.Title != "" {
		incidentTitle = alert.Incident.Title
		incidentStatus = incidentStatusLabel(alert.Incident.Status)
		incidentImpact = incidentImpactLabel(alert.Incident.Impact)
		incidentURL = n.incidentURL(alert)
	}

	body, err := mail.Render("alert", alertData{
		VendorName:     vendorLabel(alert.VendorName, alert.VendorRegion),
		ComponentName:  alert.ComponentName,
		Summary:        summary,
		What:           what,
		From:           badgeFor(alert.FromStatus),
		To:             badgeFor(alert.ToStatus),
		ChangedAt:      alert.ChangedAt.UTC().Format("2006-01-02 15:04 MST"),
		URL:            n.pageURL(alert.VendorSlug, alert.VendorVisibility),
		ActionLabel:    emailActionLabel(alert.VendorKind),
		Unsubscribe:    fmt.Sprintf("%s/alerts/unsubscribe?token=%s", n.publicURL, alert.Token),
		IncidentTitle:  incidentTitle,
		IncidentStatus: incidentStatus,
		IncidentImpact: incidentImpact,
		IncidentURL:    incidentURL,
		FirstCheck:     firstCheck,
	})
	if err != nil {
		return "", "", err
	}
	return subject, body, nil
}

// incidentMessage is the email for an incident opened, resolved or updated
// event. Its wording lives in the incident template.
func (n *Notifier) incidentMessage(alert store.PendingAlert) (string, string, error) {
	inc := alert.Incident
	if inc == nil {
		inc = &store.AlertIncident{}
	}
	subject := incidentEmailSubject(alert)
	body, err := mail.Render("incident", incidentData{
		VendorName:  vendorLabel(alert.VendorName, alert.VendorRegion),
		EventKind:   alert.EventKind,
		Title:       displayIncidentTitle(inc.Title),
		Status:      incidentStatusLabel(inc.Status),
		Impact:      incidentImpactLabel(inc.Impact),
		ChangedAt:   alert.ChangedAt.UTC().Format("2006-01-02 15:04 MST"),
		URL:         n.pageURL(alert.VendorSlug, alert.VendorVisibility),
		IncidentURL: n.incidentURL(alert),
		ActionLabel: emailActionLabel(alert.VendorKind),
		Unsubscribe: fmt.Sprintf("%s/alerts/unsubscribe?token=%s", n.publicURL, alert.Token),
	})
	if err != nil {
		return "", "", err
	}
	return subject, body, nil
}

// alertData is what the alert template is written with. What and the two names
// overlap on purpose: the heading is the vendor and the component under it, while
// the closing line names the thing the subscriber asked about.
type alertData struct {
	VendorName     string
	ComponentName  string
	Summary        string
	What           string
	From           badge
	To             badge
	ChangedAt      string
	URL            string
	ActionLabel    string
	Unsubscribe    string
	IncidentTitle  string
	IncidentStatus string
	IncidentImpact string
	IncidentURL    string
	// FirstCheck marks the mail about a monitor's first completed check, which
	// found it not ok.
	FirstCheck bool
}

// incidentData is what an incident email template is written with.
type incidentData struct {
	VendorName  string
	EventKind   string
	Title       string
	Status      string
	Impact      string
	ChangedAt   string
	URL         string
	IncidentURL string
	ActionLabel string
	Unsubscribe string
}

// badge is a status as the email draws it: the word the site uses for it and the
// soft badge it fills. The key names the state in the template, so the shell's
// dark block can swap in the same badge in the other theme; Color is the state's
// own colour, used for the text and the dot, and Tint is that colour mixed into
// the card the way the site mixes a badge. They are the theme's state colours, so
// an email and the page it links to agree about what "Degraded" looks like.
type badge struct {
	Key   string
	Label string
	Color string
	Tint  string
}

var badges = map[string]badge{
	"ok":          {Key: "ok", Label: "Operational", Color: "#009252", Tint: "#eaf4ed"},
	"maintenance": {Key: "info", Label: "Maintenance", Color: "#008cc2", Tint: "#eaf4f9"},
	"degraded":    {Key: "warning", Label: "Degraded", Color: "#d6810c", Tint: "#fcf3ea"},
	"partial":     {Key: "warning", Label: "Partial outage", Color: "#d6810c", Tint: "#fcf3ea"},
	"major":       {Key: "error", Label: "Major outage", Color: "#e63238", Tint: "#ffedeb"},
	"unknown":     {Key: "unknown", Label: "Unknown", Color: "#18202b", Tint: "#bec1c5"},
}

// badgeFor is the wording the site uses for a status, so an email and the page a
// subscriber opens next agree with each other. A status this build does not know
// is shown as it came rather than as nothing.
func badgeFor(status string) badge {
	if status == store.FromFirstCheck {
		return badge{Key: "unknown", Label: "First check", Color: "#18202b", Tint: "#bec1c5"}
	}
	if b, ok := badges[status]; ok {
		return b
	}
	return badge{Key: "unknown", Label: status, Color: "#18202b", Tint: "#bec1c5"}
}
