package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// MaxPushSubscriptionsPerAccount is the explicit cap on devices one signed-in
// account may register. It is separate from the vendor alert limit in
// user_limits, which keeps counting watched services rather than channels or
// devices. A guest's alert channel has its own smaller cap because it has no
// account row to hold a limit.
const (
	MaxPushSubscriptionsPerAccount = 10
	MaxPushSubscriptionsPerChannel = 5
)

// PushSubscriptionMaxAge is how long a device may stay registered without being
// seen in a successful delivery or a fresh registration. The notifier prunes
// older rows so an abandoned browser does not keep receiving alerts forever.
const PushSubscriptionMaxAge = 180 * 24 * time.Hour

// ErrPushLimit is what a registration over the device cap returns.
var ErrPushLimit = errors.New("push: device limit reached")

// PushSubscription is one browser/device registered to receive Web Push. An
// account device has UserID set; a guest alert's device has ChannelID set and
// UserID zero. Endpoint, P256dh and Auth stay in the server; the API only
// exposes the non-secret identity fields.
type PushSubscription struct {
	ID            int64      `json:"id"`
	UserID        int64      `json:"-"`
	ChannelID     int64      `json:"-"`
	Endpoint      string     `json:"-"`
	P256dh        string     `json:"-"`
	Auth          string     `json:"-"`
	Label         string     `json:"label"`
	UserAgent     string     `json:"userAgent"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	LastUsedAt    *time.Time `json:"lastUsedAt,omitempty"`
	LastFailureAt *time.Time `json:"lastFailureAt,omitempty"`
	LastError     string     `json:"error,omitempty"`
}

// PushSubscriptionInput is what a browser hands the API when it subscribes.
type PushSubscriptionInput struct {
	Endpoint  string
	P256dh    string
	Auth      string
	Label     string
	UserAgent string
}

const pushSubscriptionColumns = `id, coalesce(user_id, 0), coalesce(channel_id, 0), endpoint, p256dh, auth,
	label, user_agent, created_at, updated_at, last_used_at, last_failure_at, coalesce(last_error, '')`

func scanPushSubscription(row interface{ Scan(...any) error }) (PushSubscription, error) {
	var out PushSubscription
	err := row.Scan(&out.ID, &out.UserID, &out.ChannelID, &out.Endpoint, &out.P256dh, &out.Auth,
		&out.Label, &out.UserAgent, &out.CreatedAt, &out.UpdatedAt,
		&out.LastUsedAt, &out.LastFailureAt, &out.LastError)
	return out, err
}

// RegisterPushSubscription stores or refreshes one browser endpoint for an
// account. The same endpoint may be registered again on page load; when another
// account registers it, ownership moves to that account so an old owner's alerts
// do not arrive on a browser that now belongs to somebody else. A guest channel
// using the same endpoint stays separate.
func (s *Store) RegisterPushSubscription(ctx context.Context, userID int64, in PushSubscriptionInput) (PushSubscription, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PushSubscription{}, fmt.Errorf("push: begin register: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id, owner int64
	var oldLabel string
	err = tx.QueryRow(ctx, `
		select id, user_id, label from push_subscriptions
		where endpoint = $1 and user_id is not null for update`,
		in.Endpoint).Scan(&id, &owner, &oldLabel)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var count int
		if err := tx.QueryRow(ctx, `
			select count(*) from push_subscriptions where user_id = $1`, userID).Scan(&count); err != nil {
			return PushSubscription{}, fmt.Errorf("push: count devices: %w", err)
		}
		if count >= MaxPushSubscriptionsPerAccount {
			return PushSubscription{}, ErrPushLimit
		}
		if err := tx.QueryRow(ctx, `
			insert into push_subscriptions (user_id, endpoint, p256dh, auth, label, user_agent)
			values ($1, $2, $3, $4, $5, $6)
			returning id`, userID, in.Endpoint, in.P256dh, in.Auth, in.Label, in.UserAgent).Scan(&id); err != nil {
			return PushSubscription{}, fmt.Errorf("push: add device: %w", err)
		}
	case err != nil:
		return PushSubscription{}, fmt.Errorf("push: read device: %w", err)
	default:
		if owner != userID {
			var count int
			if err := tx.QueryRow(ctx, `
				select count(*) from push_subscriptions where user_id = $1`, userID).Scan(&count); err != nil {
				return PushSubscription{}, fmt.Errorf("push: count devices: %w", err)
			}
			if count >= MaxPushSubscriptionsPerAccount {
				return PushSubscription{}, ErrPushLimit
			}
		}
		label := in.Label
		if label == "" {
			label = oldLabel
		}
		if _, err := tx.Exec(ctx, `
			update push_subscriptions
			set user_id = $2, p256dh = $3, auth = $4, label = $5, user_agent = $6,
			    updated_at = now(), last_failure_at = null, last_error = null
			where id = $1`,
			id, userID, in.P256dh, in.Auth, label, in.UserAgent); err != nil {
			return PushSubscription{}, fmt.Errorf("push: update device: %w", err)
		}
	}

	out, err := scanPushSubscription(tx.QueryRow(ctx, `
		select `+pushSubscriptionColumns+` from push_subscriptions where id = $1`, id))
	if err != nil {
		return PushSubscription{}, fmt.Errorf("push: read registered device: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PushSubscription{}, fmt.Errorf("push: register commit: %w", err)
	}
	return out, nil
}

// RegisterChannelPushSubscription stores or refreshes one device for a guest
// alert's push channel. The caller has already checked the channel token.
func (s *Store) RegisterChannelPushSubscription(ctx context.Context, channelID int64, in PushSubscriptionInput) (PushSubscription, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PushSubscription{}, fmt.Errorf("push: begin channel register: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	out, err := registerChannelPushSubscriptionTx(ctx, tx, channelID, in)
	if err != nil {
		return PushSubscription{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PushSubscription{}, fmt.Errorf("push: channel register commit: %w", err)
	}
	return out, nil
}

func registerChannelPushSubscriptionTx(ctx context.Context, tx pgx.Tx, channelID int64, in PushSubscriptionInput) (PushSubscription, error) {
	var id int64
	var oldLabel string
	err := tx.QueryRow(ctx, `
		select id, label from push_subscriptions
		where channel_id = $1 and endpoint = $2 for update`,
		channelID, in.Endpoint).Scan(&id, &oldLabel)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var count int
		if err := tx.QueryRow(ctx, `
			select count(*) from push_subscriptions where channel_id = $1`, channelID).Scan(&count); err != nil {
			return PushSubscription{}, fmt.Errorf("push: count channel devices: %w", err)
		}
		if count >= MaxPushSubscriptionsPerChannel {
			return PushSubscription{}, ErrPushLimit
		}
		if err := tx.QueryRow(ctx, `
			insert into push_subscriptions (channel_id, endpoint, p256dh, auth, label, user_agent)
			values ($1, $2, $3, $4, $5, $6)
			returning id`, channelID, in.Endpoint, in.P256dh, in.Auth, in.Label, in.UserAgent).Scan(&id); err != nil {
			return PushSubscription{}, fmt.Errorf("push: add channel device: %w", err)
		}
	case err != nil:
		return PushSubscription{}, fmt.Errorf("push: read channel device: %w", err)
	default:
		label := in.Label
		if label == "" {
			label = oldLabel
		}
		if _, err := tx.Exec(ctx, `
			update push_subscriptions
			set p256dh = $2, auth = $3, label = $4, user_agent = $5,
			    updated_at = now(), last_failure_at = null, last_error = null
			where id = $1`, id, in.P256dh, in.Auth, label, in.UserAgent); err != nil {
			return PushSubscription{}, fmt.Errorf("push: update channel device: %w", err)
		}
	}
	out, err := scanPushSubscription(tx.QueryRow(ctx, `
		select `+pushSubscriptionColumns+` from push_subscriptions where id = $1`, id))
	if err != nil {
		return PushSubscription{}, fmt.Errorf("push: read channel device: %w", err)
	}
	return out, nil
}

// UserPushSubscriptions lists every device registered for one account. The
// notifier uses it to deliver one outbox row to all of the account's devices.
func (s *Store) UserPushSubscriptions(ctx context.Context, userID int64) ([]PushSubscription, error) {
	rows, err := s.pool.Query(ctx, `
		select `+pushSubscriptionColumns+`
		from push_subscriptions
		where user_id = $1
		order by id`, userID)
	if err != nil {
		return nil, fmt.Errorf("push: list devices for user %d: %w", userID, err)
	}
	defer rows.Close()
	return collectPushSubscriptions(rows)
}

// ChannelPushSubscriptions lists every device registered on a guest alert's
// push channel.
func (s *Store) ChannelPushSubscriptions(ctx context.Context, channelID int64) ([]PushSubscription, error) {
	rows, err := s.pool.Query(ctx, `
		select `+pushSubscriptionColumns+`
		from push_subscriptions
		where channel_id = $1
		order by id`, channelID)
	if err != nil {
		return nil, fmt.Errorf("push: list devices for channel %d: %w", channelID, err)
	}
	defer rows.Close()
	return collectPushSubscriptions(rows)
}

func collectPushSubscriptions(rows pgx.Rows) ([]PushSubscription, error) {
	var out []PushSubscription
	for rows.Next() {
		sub, err := scanPushSubscription(rows)
		if err != nil {
			return nil, fmt.Errorf("push: scan device: %w", err)
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// PushSubscriptionByID reads one account device by its row id.
func (s *Store) PushSubscriptionByID(ctx context.Context, userID, id int64) (PushSubscription, error) {
	sub, err := scanPushSubscription(s.pool.QueryRow(ctx, `
		select `+pushSubscriptionColumns+`
		from push_subscriptions where id = $1 and user_id = $2`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushSubscription{}, ErrNotFound
	}
	if err != nil {
		return PushSubscription{}, fmt.Errorf("push: read device %d: %w", id, err)
	}
	return sub, nil
}

// ChannelPushSubscriptionByID reads one device on a guest alert channel.
func (s *Store) ChannelPushSubscriptionByID(ctx context.Context, channelID, id int64) (PushSubscription, error) {
	sub, err := scanPushSubscription(s.pool.QueryRow(ctx, `
		select `+pushSubscriptionColumns+`
		from push_subscriptions where id = $1 and channel_id = $2`, id, channelID))
	if errors.Is(err, pgx.ErrNoRows) {
		return PushSubscription{}, ErrNotFound
	}
	if err != nil {
		return PushSubscription{}, fmt.Errorf("push: read channel device %d: %w", id, err)
	}
	return sub, nil
}

// DeletePushSubscription removes one of the account's devices.
func (s *Store) DeletePushSubscription(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `
		delete from push_subscriptions where id = $1 and user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("push: delete device %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePushSubscriptionByEndpoint removes the browser's current subscription
// after PushManager.unsubscribe, scoped to the signed-in account.
func (s *Store) DeletePushSubscriptionByEndpoint(ctx context.Context, userID int64, endpoint string) error {
	if _, err := s.pool.Exec(ctx, `
		delete from push_subscriptions where user_id = $1 and endpoint = $2`, userID, endpoint); err != nil {
		return fmt.Errorf("push: delete device endpoint: %w", err)
	}
	return nil
}

// DeleteChannelPushSubscription removes one device from a guest push channel.
// When it was the last device, the channel is stopped too: there is nobody left
// to deliver to without an account to sign back in with.
func (s *Store) DeleteChannelPushSubscription(ctx context.Context, channelID, id int64) error {
	return s.deleteChannelPushDevice(ctx, channelID, "id = $2", id)
}

// DeleteChannelPushSubscriptionByEndpoint is the same cleanup by the browser's
// endpoint, used after PushManager.unsubscribe on a guest device.
func (s *Store) DeleteChannelPushSubscriptionByEndpoint(ctx context.Context, channelID int64, endpoint string) error {
	return s.deleteChannelPushDevice(ctx, channelID, "endpoint = $2", endpoint)
}

func (s *Store) deleteChannelPushDevice(ctx context.Context, channelID int64, where string, value any) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("push: begin delete channel device: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		delete from push_subscriptions where channel_id = $1 and `+where, channelID, value); err != nil {
		return fmt.Errorf("push: delete channel device: %w", err)
	}
	var left int
	if err := tx.QueryRow(ctx, `
		select count(*) from push_subscriptions where channel_id = $1`, channelID).Scan(&left); err != nil {
		return fmt.Errorf("push: count channel devices: %w", err)
	}
	if left == 0 {
		if _, err := tx.Exec(ctx, `
			update alert_channels
			set unsubscribed_at = now(), paused_at = null, updated_at = now()
			where id = $1 and unsubscribed_at is null`, channelID); err != nil {
			return fmt.Errorf("push: stop empty channel: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			delete from alert_deliveries where channel_id = $1 and sent_at is null`, channelID); err != nil {
			return fmt.Errorf("push: drop pending channel alerts: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("push: delete channel device commit: %w", err)
	}
	return nil
}

// DeletePushSubscriptionByID removes a device the push service reported as gone
// (404 or 410). It is not tied to an owner because the notifier is acting on the
// subscription it just tried.
func (s *Store) DeletePushSubscriptionByID(ctx context.Context, id int64) error {
	if _, err := s.pool.Exec(ctx, `delete from push_subscriptions where id = $1`, id); err != nil {
		return fmt.Errorf("push: delete gone device %d: %w", id, err)
	}
	return nil
}

// RecordPushSuccess marks a device as seen after a delivered notification.
func (s *Store) RecordPushSuccess(ctx context.Context, id int64) error {
	if _, err := s.pool.Exec(ctx, `
		update push_subscriptions
		set last_used_at = now(), last_failure_at = null, last_error = null
		where id = $1`, id); err != nil {
		return fmt.Errorf("push: record success for device %d: %w", id, err)
	}
	return nil
}

// RecordPushFailure keeps the last failed delivery on the device, with the
// message capped the same way channel settings cap it.
func (s *Store) RecordPushFailure(ctx context.Context, id int64, message string) error {
	const limit = 1000
	if len(message) > limit {
		message = message[:limit]
	}
	if _, err := s.pool.Exec(ctx, `
		update push_subscriptions
		set last_failure_at = now(), last_error = $2
		where id = $1`, id, message); err != nil {
		return fmt.Errorf("push: record failure for device %d: %w", id, err)
	}
	return nil
}

// PrunePushSubscriptions removes devices that have not been registered, used or
// updated since before the cutoff. The notifier runs this on its own schedule.
func (s *Store) PrunePushSubscriptions(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		delete from push_subscriptions
		where greatest(updated_at, coalesce(last_used_at, updated_at)) < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("push: prune stale devices: %w", err)
	}
	return tag.RowsAffected(), nil
}

// GuestPushChannel is the guest alert channel a token resolves to, used by the
// public device endpoints that let a signed-out visitor manage its devices.
type GuestPushChannel struct {
	ChannelID    int64
	Subscription int64
	ServiceID    int64
	UserID       *int64
}

// PushChannelByToken resolves a push channel token. A channel that belongs to an
// account is refused for the guest path because those devices are managed
// through the signed-in endpoints instead.
func (s *Store) PushChannelByToken(ctx context.Context, token string) (GuestPushChannel, error) {
	var out GuestPushChannel
	err := s.pool.QueryRow(ctx, `
		select c.id, a.id, a.service_id, a.user_id
		from alert_channels c
		join alert_subscriptions a on a.id = c.subscription_id
		where c.token = $1 and c.kind = 'push' and c.unsubscribed_at is null`, token).Scan(
		&out.ChannelID, &out.Subscription, &out.ServiceID, &out.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return GuestPushChannel{}, ErrNotFound
	}
	if err != nil {
		return GuestPushChannel{}, fmt.Errorf("push: channel by token: %w", err)
	}
	return out, nil
}

// PushChannelTokenForSubscription returns the live push channel's token on one
// alert subscription, or an empty string when there is no live push channel.
func (s *Store) PushChannelTokenForSubscription(ctx context.Context, subscriptionID int64) (string, error) {
	var token string
	err := s.pool.QueryRow(ctx, `
		select token from alert_channels
		where subscription_id = $1 and kind = 'push' and unsubscribed_at is null
		order by id desc limit 1`, subscriptionID).Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("push: token for subscription %d: %w", subscriptionID, err)
	}
	return token, nil
}

// GuestPushWatchesService says whether a browser endpoint already has a guest
// push alert on this vendor that can still arrive.
func (s *Store) GuestPushWatchesService(ctx context.Context, endpoint string, serviceID int64) (bool, error) {
	var watching bool
	err := s.pool.QueryRow(ctx, `
		select exists (
			select 1
			from push_subscriptions ps
			join alert_channels c on c.id = ps.channel_id
			join alert_subscriptions a on a.id = c.subscription_id
			where ps.endpoint = $1 and c.kind = 'push' and c.unsubscribed_at is null
			  and a.user_id is null and a.service_id = $2)`, endpoint, serviceID).Scan(&watching)
	if err != nil {
		return false, fmt.Errorf("push: guest endpoint on service %d: %w", serviceID, err)
	}
	return watching, nil
}

// GuestPushElsewhere returns the other vendor a guest browser endpoint is
// already watching, which is what holds a signed-out visitor to one alert.
func (s *Store) GuestPushElsewhere(ctx context.Context, endpoint string, serviceID int64) (*VendorRef, error) {
	var ref VendorRef
	err := s.pool.QueryRow(ctx, `
		select v.name, v.slug, coalesce(v.region, '')
		from push_subscriptions ps
		join alert_channels c on c.id = ps.channel_id
		join alert_subscriptions a on a.id = c.subscription_id
		join services v on v.id = a.service_id
		where ps.endpoint = $1 and c.kind = 'push' and c.unsubscribed_at is null
		  and a.user_id is null and a.service_id <> $2
		  and v.active and v.status = 'published' and v.visibility = 'public'
		order by c.id
		limit 1`, endpoint, serviceID).Scan(&ref.Name, &ref.Slug, &ref.Region)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("push: guest elsewhere for endpoint: %w", err)
	}
	return &ref, nil
}
