package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/outbound"
)

// Kind says how a service's state is produced. A status_page is read from the
// vendor's own page by an adapter; a monitor is checked by the site itself for
// the account that owns it. The two share the services table and the read side,
// but have separate runners.
const (
	ServiceKindStatusPage = "status_page"
	ServiceKindMonitor    = "monitor"

	// CheckKindHTTP asks a URL for itself and reads only the answer.
	CheckKindHTTP = "http"

	DefaultMonitorCheckTimeoutMS  = 10000
	MaxMonitorCheckTimeoutMS      = 30000
	DefaultMonitorIntervalSeconds = 300

	// LimitMonitor and LimitMonitorComponent are user_limits kinds: how many
	// active monitors one account may have, and how many active components one
	// monitor may hold.
	LimitMonitor          = "monitor"
	LimitMonitorComponent = "monitor_component"

	// DefaultMonitorLimit and DefaultMonitorComponentLimit are the fallbacks for
	// accounts that have no user_limits row for those kinds yet.
	DefaultMonitorLimit          = 5
	DefaultMonitorComponentLimit = 10

	// DefaultAlertLimit is the fallback when an account has no alert limit row.
	DefaultAlertLimit = 10

	// Alert reason words reported when a monitor's default alert was not written.
	MonitorAlertDisabled  = "disabled"
	MonitorAlertLimit     = "alert_limit"
	MonitorAlertNoAddress = "no_email"
)

var monitorIntervals = map[int]bool{
	60: true, 300: true, 600: true, 900: true, 1800: true, 3600: true, 7200: true,
}

// ValidMonitorInterval reports whether seconds is a cadence a monitor may run at.
func ValidMonitorInterval(seconds int) bool {
	return monitorIntervals[seconds]
}

// MonitorIntervals lists the offered cadences in seconds, oldest first, for the
// callers that build the picker.
func MonitorIntervals() []int {
	return []int{60, 300, 600, 900, 1800, 3600, 7200}
}

var (
	ErrNotMonitor            = errors.New("store: not a monitor")
	ErrMonitorOwner          = errors.New("store: a monitor needs a signed in owner")
	ErrMonitorName           = errors.New("store: a monitor needs a name")
	ErrMonitorVisibility     = errors.New("store: visibility must be public or private")
	ErrMonitorInterval       = errors.New("store: that check interval is not offered")
	ErrMonitorComponent      = errors.New("store: a component needs a name and an http address")
	ErrMonitorURL            = errors.New("store: that component address is not valid")
	ErrMonitorCheckTimeout   = errors.New("store: the check timeout is out of range")
	ErrMonitorTargetTaken    = errors.New("store: that address is already checked by this monitor")
	ErrMonitorNeedsComponent = errors.New("store: a monitor needs at least one component")
	ErrMonitorLimit          = errors.New("store: the monitor limit for this account is reached")
	ErrMonitorComponentLimit = errors.New("store: the component limit for this monitor is reached")
)

// MonitorComponentInput is one URL a monitor checks. An empty Kind takes http
// and a zero TimeoutMS takes the default.
type MonitorComponentInput struct {
	Name      string
	URL       string
	Kind      string
	TimeoutMS int
	// Method, Headers, auth and body describe the request. Empty values take
	// GET, no headers, no auth and no body. On an update, an empty AuthType
	// keeps the stored credential rather than clearing it; set AuthType to
	// none to clear it.
	Method          string
	Headers         map[string]string
	AuthType        string
	AuthUsername    string
	AuthPassword    string
	AuthToken       string
	Body            string
	BodyType        string
	IntervalSeconds *int
}

// NewMonitor is what a signed-in user provides to start monitoring a site.
type NewMonitor struct {
	Name                string
	Visibility          string
	PollIntervalSeconds int
	Components          []MonitorComponentInput
	// CreateAlert asks for the default active owner alert. Nil means yes, so
	// older callers and the creation form get the default unless they opt out.
	CreateAlert *bool
	// AlertLimit is the fallback limit used when the account has no
	// user_limits row for alerts.
	AlertLimit int
}

// MonitorAlertResult says what happened to the automatic alert a new monitor
// gets. Created true carries the email channel; otherwise Reason names why it
// was skipped, and Limit carries the account cap for alert_limit.
type MonitorAlertResult struct {
	Created    bool   `json:"created"`
	Reason     string `json:"reason"`
	Channel    string `json:"channel,omitempty"`
	Email      string `json:"email,omitempty"`
	Paused     bool   `json:"paused"`
	ManagePath string `json:"managePath,omitempty"`
	Limit      *int   `json:"limit,omitempty"`
}

// MonitorCreateResult is the new monitor's slug and the default alert outcome.
type MonitorCreateResult struct {
	Slug  string
	Alert MonitorAlertResult
}

// MonitorPatch carries the fields UpdateMonitor may change. A nil field is left
// alone.
type MonitorPatch struct {
	Name                *string
	Visibility          *string
	PollIntervalSeconds *int
	Paused              *bool
	// Active is staff moderation: restoring a removed monitor or taking it off
	// the site. The owner-facing handler leaves it alone.
	Active *bool
}

// MonitorCheck is one active component of a due monitor, with the check the
// runner has to perform.
type MonitorCheck struct {
	ComponentID     int64
	SourceID        string
	Name            string
	Kind            string
	URL             string
	TimeoutMS       int
	Method          string
	Headers         map[string]string
	Auth            MonitorAuth
	Body            string
	BodyType        string
	IntervalSeconds int
}

// DueMonitor is a monitor whose interval has come round, with its active checks.
type DueMonitor struct {
	ID                  int64
	Slug                string
	Name                string
	PollIntervalSeconds int
	LastPolledAt        *time.Time
	NextPollAt          *time.Time
	Components          []MonitorCheck
}

// MonitorCheckResult is what one component check returned.
type MonitorCheckResult struct {
	ComponentID int64
	Status      adapters.Health
	// OK says the check ran to an answer; HTTPStatus and Error carry what came
	// back so the fetch log can show it.
	OK         bool
	HTTPStatus int
	DurationMS int
	Error      string
}

func normalizeMonitorComponent(in MonitorComponentInput) (MonitorComponentInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	out.URL = strings.TrimSpace(in.URL)
	out.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	out.TimeoutMS = in.TimeoutMS
	if out.Kind == "" {
		out.Kind = CheckKindHTTP
	}
	if out.Name == "" || out.URL == "" || out.Kind != CheckKindHTTP {
		return MonitorComponentInput{}, ErrMonitorComponent
	}
	if err := outbound.ValidateURL(out.URL); err != nil {
		return MonitorComponentInput{}, fmt.Errorf("%w: %v", ErrMonitorURL, err)
	}
	if out.TimeoutMS == 0 {
		out.TimeoutMS = DefaultMonitorCheckTimeoutMS
	}
	if out.TimeoutMS < 1 || out.TimeoutMS > MaxMonitorCheckTimeoutMS {
		return MonitorComponentInput{}, ErrMonitorCheckTimeout
	}
	withRequest, err := normalizeMonitorRequest(out)
	if err != nil {
		return MonitorComponentInput{}, err
	}
	return withRequest, nil
}

func limitInTx(ctx context.Context, tx pgx.Tx, userID int64, kind string, fallback int) (int, error) {
	var value int
	err := tx.QueryRow(ctx, `
		select max_value from user_limits where user_id = $1 and kind = $2`,
		userID, kind).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return fallback, nil
	}
	if err != nil {
		return 0, fmt.Errorf("limits: read %s for user %d: %w", kind, userID, err)
	}
	return value, nil
}

// nextMonitorSourceID picks the next cN identifier for a monitor component.
// Removed components keep their row and their identifier, so a later component
// never takes over an old one's history.
func nextMonitorSourceID(ctx context.Context, tx pgx.Tx, serviceID int64) (string, error) {
	var next int
	err := tx.QueryRow(ctx, `
		select coalesce(max(case when source_id ~ '^c[0-9]+$'
		                         then substring(source_id from 2)::int end), 0) + 1
		from components
		where service_id = $1`, serviceID).Scan(&next)
	if err != nil {
		return "", fmt.Errorf("monitors: next component id: %w", err)
	}
	return fmt.Sprintf("c%d", next), nil
}

// monitorForEdit locks the service row and checks that it is a monitor the
// actor may change. A status page is refused as ErrNotMonitor; a monitor owned
// by somebody else is hidden as ErrNotFound, like every other owner-scoped read.
func monitorForEdit(ctx context.Context, tx pgx.Tx, slug string, actor Viewer) (int64, *int64, error) {
	var serviceID int64
	var kind string
	var ownerID *int64
	err := tx.QueryRow(ctx, `
		select id, kind, owner_id from services where slug = $1 for update`, slug,
	).Scan(&serviceID, &kind, &ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, ErrNotFound
	}
	if err != nil {
		return 0, nil, fmt.Errorf("monitors: lookup %s: %w", slug, err)
	}
	if kind != ServiceKindMonitor {
		return 0, nil, ErrNotMonitor
	}
	if !actor.IsStaff && !actor.Owns(ownerID) {
		return 0, nil, ErrNotFound
	}
	return serviceID, ownerID, nil
}

// syncMonitorInterval makes the monitor's own interval the shortest effective
// interval among its active components. A component with no interval of its own
// follows the monitor, so it counts at the monitor's current interval.
func syncMonitorInterval(ctx context.Context, tx pgx.Tx, serviceID int64) error {
	if _, err := tx.Exec(ctx, `
		update services s
		set poll_interval_seconds = coalesce((
				select min(coalesce(cc.interval_seconds, s.poll_interval_seconds))
				from components c
				join component_checks cc on cc.component_id = c.id
				where c.service_id = s.id and c.active
			), s.poll_interval_seconds),
			active_interval_seconds = coalesce((
				select min(coalesce(cc.interval_seconds, s.poll_interval_seconds))
				from components c
				join component_checks cc on cc.component_id = c.id
				where c.service_id = s.id and c.active
			), s.active_interval_seconds)
		where s.id = $1 and s.kind = $2`, serviceID, ServiceKindMonitor); err != nil {
		return fmt.Errorf("monitors: sync interval %d: %w", serviceID, err)
	}
	return nil
}

// CreateMonitor adds a user-created monitor, its components and the default
// alert in one transaction, returning only the slug. CreateMonitorWithResult is
// the same creation returning the alert outcome the API reports.
func (s *Store) CreateMonitor(ctx context.Context, actor Viewer, in NewMonitor) (string, error) {
	created, err := s.CreateMonitorWithResult(ctx, actor, in)
	if err != nil {
		return "", err
	}
	return created.Slug, nil
}

// CreateMonitorWithResult adds a user-created monitor and its components in one
// transaction. The monitor is live immediately under a private slug, or public
// if asked, and is due for a first check on the next runner pass. Unless the
// caller opted out, the creator gets an active email alert on the whole monitor
// in the same transaction; reaching the account's alert limit skips only the
// alert, while any unexpected alert write fails the whole creation.
func (s *Store) CreateMonitorWithResult(ctx context.Context, actor Viewer, in NewMonitor) (MonitorCreateResult, error) {
	if actor.UserID == 0 {
		return MonitorCreateResult{}, ErrMonitorOwner
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return MonitorCreateResult{}, ErrMonitorName
	}
	visibility := strings.ToLower(strings.TrimSpace(in.Visibility))
	if visibility == "" {
		visibility = VisibilityPrivate
	}
	if visibility != VisibilityPublic && visibility != VisibilityPrivate {
		return MonitorCreateResult{}, ErrMonitorVisibility
	}
	interval := in.PollIntervalSeconds
	if interval == 0 {
		interval = DefaultMonitorIntervalSeconds
	}
	if !ValidMonitorInterval(interval) {
		return MonitorCreateResult{}, ErrMonitorInterval
	}
	if len(in.Components) == 0 {
		return MonitorCreateResult{}, ErrMonitorNeedsComponent
	}

	components := make([]MonitorComponentInput, 0, len(in.Components))
	targets := make(map[string]bool, len(in.Components))
	for _, raw := range in.Components {
		component, err := normalizeMonitorComponent(raw)
		if err != nil {
			return MonitorCreateResult{}, err
		}
		if targets[component.URL] {
			return MonitorCreateResult{}, ErrMonitorTargetTaken
		}
		targets[component.URL] = true
		components = append(components, component)
	}

	slug, err := s.uniqueSlug(ctx, Slugify(name))
	if err != nil {
		return MonitorCreateResult{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MonitorCreateResult{}, fmt.Errorf("monitors: create begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if !actor.IsStaff {
		limit, err := limitInTx(ctx, tx, actor.UserID, LimitMonitor, DefaultMonitorLimit)
		if err != nil {
			return MonitorCreateResult{}, err
		}
		var used int
		if err := tx.QueryRow(ctx, `
			select count(*) from services
			where owner_id = $1 and kind = $2 and active`,
			actor.UserID, ServiceKindMonitor).Scan(&used); err != nil {
			return MonitorCreateResult{}, fmt.Errorf("monitors: count for owner: %w", err)
		}
		if used >= limit {
			return MonitorCreateResult{}, ErrMonitorLimit
		}

		componentLimit, err := limitInTx(ctx, tx, actor.UserID, LimitMonitorComponent, DefaultMonitorComponentLimit)
		if err != nil {
			return MonitorCreateResult{}, err
		}
		if len(components) > componentLimit {
			return MonitorCreateResult{}, ErrMonitorComponentLimit
		}
	}

	var serviceID int64
	err = tx.QueryRow(ctx, `
		insert into services (slug, name, url, kind, status, active, paused, visibility, owner_id,
		                      poll_interval_seconds, active_interval_seconds, next_poll_at, updated_at)
		values ($1, $2, $3, $4, $5, true, false, $6, $7, $8, $8, now(), now())
		returning id`,
		slug, name, components[0].URL, ServiceKindMonitor, string(StatusPublished),
		visibility, actor.UserID, interval,
	).Scan(&serviceID)
	if isUniqueViolation(err) {
		return MonitorCreateResult{}, ErrSlugTaken
	}
	if err != nil {
		return MonitorCreateResult{}, fmt.Errorf("monitors: create %s: %w", slug, err)
	}

	for i, component := range components {
		sourceID, err := nextMonitorSourceID(ctx, tx, serviceID)
		if err != nil {
			return MonitorCreateResult{}, err
		}
		var componentID int64
		err = tx.QueryRow(ctx, `
			insert into components (service_id, source_id, name, position, active)
			values ($1, $2, $3, $4, true)
			returning id`,
			serviceID, sourceID, component.Name, i+1,
		).Scan(&componentID)
		if err != nil {
			return MonitorCreateResult{}, fmt.Errorf("monitors: create component %s: %w", component.Name, err)
		}
		if err := s.insertMonitorCheck(ctx, tx, componentID, component); err != nil {
			return MonitorCreateResult{}, err
		}
	}

	alert, err := s.createMonitorAlert(ctx, tx, actor, serviceID, slug, in)
	if err != nil {
		return MonitorCreateResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return MonitorCreateResult{}, fmt.Errorf("monitors: create commit: %w", err)
	}
	return MonitorCreateResult{Slug: slug, Alert: alert}, nil
}

// watchedServiceCountTx counts watched vendors inside a transaction using the
// same definition as WatchedServiceCount: active published services with a
// channel that can still deliver.
func watchedServiceCountTx(ctx context.Context, tx pgx.Tx, userID int64) (int, error) {
	var count int
	err := tx.QueryRow(ctx, `
		select count(*)
		from alert_subscriptions a
		join services v on v.id = a.service_id
		where a.user_id = $1
		  and v.active and v.status = 'published'
		  and exists (
			select 1 from alert_channels c
			where c.subscription_id = a.id and c.unsubscribed_at is null
		  )`, userID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("monitors: watched services for user %d: %w", userID, err)
	}
	return count, nil
}

// createMonitorAlert writes the default whole-monitor email alert for the
// creator in the monitor creation transaction. Reaching the alert quota is a
// deliberate skip, not an error; any write failure is returned so the caller
// rolls the monitor back with it.
func (s *Store) createMonitorAlert(
	ctx context.Context, tx pgx.Tx, actor Viewer, serviceID int64, slug string, in NewMonitor,
) (MonitorAlertResult, error) {
	result := MonitorAlertResult{ManagePath: "/alerts/" + slug}
	if in.CreateAlert != nil && !*in.CreateAlert {
		result.Reason = MonitorAlertDisabled
		return result, nil
	}

	var email string
	err := tx.QueryRow(ctx, `select coalesce(email, '') from users where id = $1`, actor.UserID).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrMonitorOwner
	}
	if err != nil {
		return result, fmt.Errorf("monitors: read owner email: %w", err)
	}
	email = strings.TrimSpace(email)
	if email == "" {
		result.Reason = MonitorAlertNoAddress
		return result, nil
	}

	if !actor.IsStaff {
		fallback := in.AlertLimit
		if fallback <= 0 {
			fallback = DefaultAlertLimit
		}
		limit, err := limitInTx(ctx, tx, actor.UserID, LimitAlert, fallback)
		if err != nil {
			return result, err
		}
		watched, err := watchedServiceCountTx(ctx, tx, actor.UserID)
		if err != nil {
			return result, err
		}
		if watched >= limit {
			result.Reason = MonitorAlertLimit
			result.Limit = &limit
			return result, nil
		}
	}

	token, err := auth.NewToken()
	if err != nil {
		return result, fmt.Errorf("monitors: alert token: %w", err)
	}

	var subscriptionID int64
	err = tx.QueryRow(ctx, `
		insert into alert_subscriptions (user_id, service_id, event_kinds)
		values ($1, $2, $3)
		on conflict (service_id, user_id) where user_id is not null do update set
			updated_at = now()
		returning id`,
		actor.UserID, serviceID, []string{EventStatus},
	).Scan(&subscriptionID)
	if err != nil {
		return result, fmt.Errorf("monitors: create alert subscription: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		insert into alert_channels (subscription_id, kind, address, token)
		values ($1, $2, $3, $4)
		on conflict (subscription_id, kind, address) do update set updated_at = now()`,
		subscriptionID, ChannelEmail, email, token,
	); err != nil {
		return result, fmt.Errorf("monitors: create alert email channel: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		insert into alert_targets (subscription_id, service_id)
		values ($1, $2)
		on conflict (subscription_id, service_id) where component_id is null do nothing`,
		subscriptionID, serviceID,
	); err != nil {
		return result, fmt.Errorf("monitors: create alert target: %w", err)
	}

	result.Created = true
	result.Channel = ChannelEmail
	result.Email = email
	result.Paused = false
	return result, nil
}

// UpdateMonitor changes the fields an owner controls on a monitor. Status-page
// rows are refused; a monitor owned by somebody else is not found.
func (s *Store) UpdateMonitor(ctx context.Context, actor Viewer, slug string, patch MonitorPatch) error {
	var name *string
	if patch.Name != nil {
		trimmed := strings.TrimSpace(*patch.Name)
		if trimmed == "" {
			return ErrMonitorName
		}
		name = &trimmed
	}
	var visibility *string
	if patch.Visibility != nil {
		value := strings.ToLower(strings.TrimSpace(*patch.Visibility))
		if value != VisibilityPublic && value != VisibilityPrivate {
			return ErrMonitorVisibility
		}
		visibility = &value
	}
	if patch.PollIntervalSeconds != nil && !ValidMonitorInterval(*patch.PollIntervalSeconds) {
		return ErrMonitorInterval
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("monitors: update begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	serviceID, ownerID, err := monitorForEdit(ctx, tx, slug, actor)
	if err != nil {
		return err
	}

	// Making a public monitor private takes it away from everyone who could see
	// it. Their subscriptions would outlive the access they were made under, so
	// they are removed here; the owner keeps their own.
	var previousVisibility string
	if err := tx.QueryRow(ctx,
		`select visibility from services where id = $1`, serviceID,
	).Scan(&previousVisibility); err != nil {
		return fmt.Errorf("monitors: read visibility of %s: %w", slug, err)
	}
	if visibility != nil && *visibility == VisibilityPrivate && previousVisibility != VisibilityPrivate {
		if _, err := tx.Exec(ctx, `
			delete from alert_subscriptions
			where service_id = $1
			  and (user_id is null or user_id <> $2)`, serviceID, ownerID,
		); err != nil {
			return fmt.Errorf("monitors: unsubscribe others from %s: %w", slug, err)
		}
	}

	if _, err := tx.Exec(ctx, `
		update services set
			name                    = coalesce($2::text, name),
			visibility              = coalesce($3::text, visibility),
			poll_interval_seconds   = coalesce($4::int, poll_interval_seconds),
			active_interval_seconds = case when $4::int is null then active_interval_seconds else $4::int end,
			active                  = coalesce($7::boolean, active),
			paused                  = coalesce($6::boolean, paused),
			-- Resuming, or restoring a removed row, puts the monitor due at once
			-- instead of waiting out an interval that passed while it was off.
			next_poll_at            = case when ($7::boolean is true and not active)
			                                    or ($6::boolean = false and paused)
			                               then now() else next_poll_at end,
			-- A paused or removed service is off the board, like a pinned service
			-- that stops being polled.
			pinned_at               = case when $6::boolean is true or $7::boolean is false
			                               then null else pinned_at end,
			updated_at              = now()
		where id = $1 and kind = $5`,
		serviceID, name, visibility, patch.PollIntervalSeconds, ServiceKindMonitor, patch.Paused,
		patch.Active,
	); err != nil {
		return fmt.Errorf("monitors: update %s: %w", slug, err)
	}
	if (patch.Paused != nil && !*patch.Paused) || (patch.Active != nil && *patch.Active) {
		if _, err := tx.Exec(ctx, `
			update component_checks cc
			set next_check_at = now()
			from components c
			where c.id = cc.component_id and c.service_id = $1 and c.active`, serviceID); err != nil {
			return fmt.Errorf("monitors: resume checks %s: %w", slug, err)
		}
	}
	// Taking a monitor off the site drops its alerts in the same transaction,
	// matching DeleteMonitor. Restoring it does not bring them back.
	if patch.Active != nil && !*patch.Active {
		if _, err := tx.Exec(ctx, `
			delete from alert_subscriptions where service_id = $1`, serviceID); err != nil {
			return fmt.Errorf("monitors: remove alerts for %s: %w", slug, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("monitors: update commit: %w", err)
	}
	return nil
}

// insertMonitorCheck writes the request configuration of one component. The
// secrets are sealed here so the caller never has to remember which columns
// are plain and which are sealed.
func (s *Store) insertMonitorCheck(ctx context.Context, tx pgx.Tx, componentID int64, component MonitorComponentInput) error {
	headers, err := s.sealHeaders(component.Headers)
	if err != nil {
		return err
	}
	authType := component.AuthType
	if authType == "" {
		authType = CheckAuthNone
	}
	auth := MonitorAuth{
		Type:     authType,
		Username: component.AuthUsername,
		Password: component.AuthPassword,
		Token:    component.AuthToken,
	}
	if err := validAuthCredentials(auth); err != nil {
		return err
	}
	sealedAuth, err := s.sealAuth(auth)
	if err != nil {
		return err
	}
	method := component.Method
	if method == "" {
		method = CheckMethodGet
	}
	if _, err := tx.Exec(ctx, `
		insert into component_checks (
			component_id, kind, url, timeout_ms, method, request_headers, auth_type,
			auth_config, body, body_type, interval_seconds, next_check_at
		)
		values ($1, $2, $3, $4, $5, $6, $7, $8, nullif($9, ''), nullif($10, ''), $11, now())`,
		componentID, component.Kind, component.URL, component.TimeoutMS, method,
		headers, authType, sealedAuth, component.Body, component.BodyType,
		component.IntervalSeconds,
	); err != nil {
		return fmt.Errorf("monitors: insert check %s: %w", component.Name, err)
	}
	return nil
}

// updateMonitorCheck rewrites the request configuration of one component. An
// empty AuthType keeps the stored credential; a non-empty one replaces it, and
// none clears it.
func (s *Store) updateMonitorCheck(ctx context.Context, tx pgx.Tx, componentID int64, component MonitorComponentInput) error {
	var existingHeaders, existingAuth *string
	var existingAuthType, existingMethod string
	if err := tx.QueryRow(ctx, `
		select method, request_headers, auth_type, auth_config
		from component_checks where component_id = $1`, componentID,
	).Scan(&existingMethod, &existingHeaders, &existingAuthType, &existingAuth); err != nil {
		return fmt.Errorf("monitors: read check config: %w", err)
	}
	method := component.Method
	if method == "" {
		method = existingMethod
		if method == "" {
			method = CheckMethodGet
		}
	}

	headersRaw := existingHeaders
	if component.Headers != nil {
		var err error
		headersRaw, err = s.sealHeaders(component.Headers)
		if err != nil {
			return err
		}
	}

	authType := component.AuthType
	var sealedAuth *string
	if authType == "" {
		authType = existingAuthType
		if authType == "" {
			authType = CheckAuthNone
		}
		sealedAuth = existingAuth
	} else if authType == existingAuthType {
		// The form never receives the stored secret, so a blank field means
		// "keep the saved one" rather than an empty credential.
		existing, err := s.openAuth(existingAuth)
		if err != nil {
			return err
		}
		auth := MonitorAuth{Type: authType}
		switch authType {
		case CheckAuthBasic:
			auth.Username = component.AuthUsername
			if auth.Username == "" {
				auth.Username = existing.Username
			}
			auth.Password = component.AuthPassword
			if auth.Password == "" {
				auth.Password = existing.Password
			}
		case CheckAuthBearer:
			auth.Token = component.AuthToken
			if auth.Token == "" {
				auth.Token = existing.Token
			}
		}
		if err := validAuthCredentials(auth); err != nil {
			return err
		}
		sealed, err := s.sealAuth(auth)
		if err != nil {
			return err
		}
		sealedAuth = sealed
	} else {
		auth := MonitorAuth{
			Type:     authType,
			Username: component.AuthUsername,
			Password: component.AuthPassword,
			Token:    component.AuthToken,
		}
		if err := validAuthCredentials(auth); err != nil {
			return err
		}
		sealed, err := s.sealAuth(auth)
		if err != nil {
			return err
		}
		sealedAuth = sealed
	}

	if _, err := tx.Exec(ctx, `
		insert into component_checks (
			component_id, kind, url, timeout_ms, method, request_headers, auth_type,
			auth_config, body, body_type, interval_seconds, updated_at
		)
		values ($1, $2, $3, $4, $5, $6, $7, $8, nullif($9, ''), nullif($10, ''), $11, now())
		on conflict (component_id) do update set
			kind            = excluded.kind,
			url             = excluded.url,
			timeout_ms      = excluded.timeout_ms,
			method          = excluded.method,
			request_headers = excluded.request_headers,
			auth_type       = excluded.auth_type,
			auth_config     = excluded.auth_config,
			body            = excluded.body,
			body_type       = excluded.body_type,
			interval_seconds = excluded.interval_seconds,
			updated_at      = now()`,
		componentID, component.Kind, component.URL, component.TimeoutMS, method,
		headersRaw, authType, sealedAuth, component.Body, component.BodyType,
		component.IntervalSeconds,
	); err != nil {
		return fmt.Errorf("monitors: update check: %w", err)
	}
	return nil
}

// AddMonitorComponent adds one checked URL to a monitor and returns its source id.
func (s *Store) AddMonitorComponent(ctx context.Context, actor Viewer, slug string, in MonitorComponentInput) (string, error) {
	component, err := normalizeMonitorComponent(in)
	if err != nil {
		return "", err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("monitors: add component begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	serviceID, _, err := monitorForEdit(ctx, tx, slug, actor)
	if err != nil {
		return "", err
	}

	var taken bool
	if err := tx.QueryRow(ctx, `
		select exists (
			select 1
			from components c
			join component_checks cc on cc.component_id = c.id
			where c.service_id = $1 and c.active and cc.url = $2)`,
		serviceID, component.URL).Scan(&taken); err != nil {
		return "", fmt.Errorf("monitors: check target: %w", err)
	}
	if taken {
		return "", ErrMonitorTargetTaken
	}

	if !actor.IsStaff {
		limit, err := limitInTx(ctx, tx, actor.UserID, LimitMonitorComponent, DefaultMonitorComponentLimit)
		if err != nil {
			return "", err
		}
		var used int
		if err := tx.QueryRow(ctx, `
			select count(*) from components where service_id = $1 and active`, serviceID).Scan(&used); err != nil {
			return "", fmt.Errorf("monitors: count components: %w", err)
		}
		if used >= limit {
			return "", ErrMonitorComponentLimit
		}
	}

	var position int
	if err := tx.QueryRow(ctx, `
		select coalesce(max(position), 0) + 1 from components where service_id = $1`, serviceID,
	).Scan(&position); err != nil {
		return "", fmt.Errorf("monitors: next position: %w", err)
	}
	sourceID, err := nextMonitorSourceID(ctx, tx, serviceID)
	if err != nil {
		return "", err
	}

	var componentID int64
	err = tx.QueryRow(ctx, `
		insert into components (service_id, source_id, name, position, active)
		values ($1, $2, $3, $4, true)
		returning id`,
		serviceID, sourceID, component.Name, position,
	).Scan(&componentID)
	if err != nil {
		return "", fmt.Errorf("monitors: add component %s: %w", component.Name, err)
	}
	if err := s.insertMonitorCheck(ctx, tx, componentID, component); err != nil {
		return "", err
	}
	if err := syncMonitorInterval(ctx, tx, serviceID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `update services set updated_at = now() where id = $1`, serviceID); err != nil {
		return "", fmt.Errorf("monitors: touch %s: %w", slug, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("monitors: add component commit: %w", err)
	}
	return sourceID, nil
}

// UpdateMonitorComponent changes the name and check of one active component.
func (s *Store) UpdateMonitorComponent(ctx context.Context, actor Viewer, slug, sourceID string, in MonitorComponentInput) error {
	component, err := normalizeMonitorComponent(in)
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("monitors: update component begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	serviceID, _, err := monitorForEdit(ctx, tx, slug, actor)
	if err != nil {
		return err
	}

	var componentID int64
	err = tx.QueryRow(ctx, `
		select id from components
		where service_id = $1 and source_id = $2 and active`,
		serviceID, sourceID).Scan(&componentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("monitors: lookup component %s: %w", sourceID, err)
	}

	var taken bool
	if err := tx.QueryRow(ctx, `
		select exists (
			select 1
			from components c
			join component_checks cc on cc.component_id = c.id
			where c.service_id = $1 and c.active and c.id <> $2 and cc.url = $3)`,
		serviceID, componentID, component.URL).Scan(&taken); err != nil {
		return fmt.Errorf("monitors: check target: %w", err)
	}
	if taken {
		return ErrMonitorTargetTaken
	}

	if _, err := tx.Exec(ctx, `
		update components set name = $2, updated_at = now() where id = $1`,
		componentID, component.Name); err != nil {
		return fmt.Errorf("monitors: update component %s: %w", sourceID, err)
	}
	if err := s.updateMonitorCheck(ctx, tx, componentID, component); err != nil {
		return err
	}
	if err := syncMonitorInterval(ctx, tx, serviceID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update services set updated_at = now() where id = $1`, serviceID); err != nil {
		return fmt.Errorf("monitors: touch %s: %w", slug, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("monitors: update component commit: %w", err)
	}
	return nil
}

// RemoveMonitorComponent takes one component off the monitor. The row, its
// state and its history stay, so a component removed by mistake can still be
// read; the monitor must keep at least one active component.
func (s *Store) RemoveMonitorComponent(ctx context.Context, actor Viewer, slug, sourceID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("monitors: remove component begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	serviceID, _, err := monitorForEdit(ctx, tx, slug, actor)
	if err != nil {
		return err
	}

	var componentID int64
	err = tx.QueryRow(ctx, `
		select id from components
		where service_id = $1 and source_id = $2 and active`,
		serviceID, sourceID).Scan(&componentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("monitors: lookup component %s: %w", sourceID, err)
	}

	var active int
	if err := tx.QueryRow(ctx, `
		select count(*) from components where service_id = $1 and active`, serviceID).Scan(&active); err != nil {
		return fmt.Errorf("monitors: count components: %w", err)
	}
	if active <= 1 {
		return ErrMonitorNeedsComponent
	}

	if _, err := tx.Exec(ctx, `
		update components set active = false, updated_at = now() where id = $1`, componentID,
	); err != nil {
		return fmt.Errorf("monitors: remove component %s: %w", sourceID, err)
	}
	if err := syncMonitorInterval(ctx, tx, serviceID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `update services set updated_at = now() where id = $1`, serviceID); err != nil {
		return fmt.Errorf("monitors: touch %s: %w", slug, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("monitors: remove component commit: %w", err)
	}
	return nil
}

// DeleteMonitor takes a monitor off the site the way a published service is
// removed: deactivated and kept for its history. Components, state and events
// stay, and the runner stops selecting it because the service is inactive. Its
// alert subscriptions are removed in the same transaction.
func (s *Store) DeleteMonitor(ctx context.Context, actor Viewer, slug string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("monitors: delete begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	serviceID, _, err := monitorForEdit(ctx, tx, slug, actor)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		update services set active = false, pinned_at = null, updated_at = now()
		where id = $1 and kind = $2`, serviceID, ServiceKindMonitor); err != nil {
		return fmt.Errorf("monitors: delete %s: %w", slug, err)
	}
	// Removing a monitor removes the alerts on it in the same transaction, so
	// /alerts keeps no rows that can never fire. Restoring the row later does
	// not bring those alerts back.
	if _, err := tx.Exec(ctx, `
		delete from alert_subscriptions where service_id = $1`, serviceID); err != nil {
		return fmt.Errorf("monitors: remove alerts for %s: %w", slug, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("monitors: delete commit: %w", err)
	}
	return nil
}

// DueMonitors returns the active, published monitors with at least one
// component whose own interval has come round. Each component carries its
// effective cadence: its own override, or the monitor interval when it has
// none. It is the runner's input; status-page rows are never part of it.
func (s *Store) DueMonitors(ctx context.Context, now time.Time) ([]DueMonitor, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rows, err := s.pool.Query(ctx, `
		select s.id, s.slug, s.name, s.poll_interval_seconds, s.last_polled_at, s.next_poll_at,
		       c.id, c.source_id, c.name, cc.kind, cc.url, cc.timeout_ms,
		       cc.method, cc.request_headers, cc.auth_type, cc.auth_config, cc.body,
		       coalesce(cc.body_type, ''), coalesce(cc.interval_seconds, s.poll_interval_seconds)
		from services s
		join components c on c.service_id = s.id and c.active
		join component_checks cc on cc.component_id = c.id
		where s.kind = $2 and s.active and s.status = $3 and not s.paused
		  and (
			(cc.next_check_at is not null and cc.next_check_at <= $1)
			or (cc.next_check_at is null
			    and (s.last_polled_at is null
			         or s.last_polled_at + coalesce(cc.interval_seconds, s.poll_interval_seconds) * interval '1 second' <= $1))
		  )
		order by s.slug, c.position, c.id`,
		now.UTC(), ServiceKindMonitor, string(StatusPublished))
	if err != nil {
		return nil, fmt.Errorf("monitors: due query: %w", err)
	}
	defer rows.Close()

	out, err := s.scanDueRows(rows)
	if err != nil {
		return nil, err
	}
	return out, rows.Err()
}

// scanDueRows turns the joined monitor and component rows into DueMonitor
// values, opening the sealed request settings on the way.
func (s *Store) scanDueRows(rows pgx.Rows) ([]DueMonitor, error) {
	var out []DueMonitor
	for rows.Next() {
		var m DueMonitor
		var check MonitorCheck
		var authType string
		var headersRaw, authRaw, bodyRaw *string
		var bodyType string
		if err := rows.Scan(
			&m.ID, &m.Slug, &m.Name, &m.PollIntervalSeconds, &m.LastPolledAt, &m.NextPollAt,
			&check.ComponentID, &check.SourceID, &check.Name, &check.Kind, &check.URL, &check.TimeoutMS,
			&check.Method, &headersRaw, &authType, &authRaw, &bodyRaw, &bodyType, &check.IntervalSeconds,
		); err != nil {
			return nil, fmt.Errorf("monitors: due scan: %w", err)
		}
		headers, err := s.openHeaders(headersRaw)
		if err != nil {
			return nil, fmt.Errorf("monitors: due headers: %w", err)
		}
		auth, err := s.openAuth(authRaw)
		if err != nil {
			return nil, fmt.Errorf("monitors: due auth: %w", err)
		}
		if authType == "" {
			authType = CheckAuthNone
		}
		auth.Type = authType
		check.Headers = headers
		check.Auth = auth
		if bodyRaw != nil {
			check.Body = *bodyRaw
		}
		check.BodyType = bodyType
		if len(out) == 0 || out[len(out)-1].ID != m.ID {
			m.Components = []MonitorCheck{}
			out = append(out, m)
		}
		last := &out[len(out)-1]
		last.Components = append(last.Components, check)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ClaimDueMonitors selects the components due at now and pushes each one's
// next_check_at one effective interval ahead in the same transaction, so a
// second runner cannot claim the same check before the first has written its
// result. The claim expires on its own: a runner that dies leaves the check due
// again after the interval.
func (s *Store) ClaimDueMonitors(ctx context.Context, now time.Time) ([]DueMonitor, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("monitors: claim begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		with due as (
			select cc.component_id,
			       coalesce(cc.interval_seconds, s.poll_interval_seconds) as effective_interval
			from component_checks cc
			join components c on c.id = cc.component_id and c.active
			join services s on s.id = c.service_id
			where s.kind = $2 and s.active and s.status = $3 and not s.paused
			  and (
				(cc.next_check_at is not null and cc.next_check_at <= $1)
				or (cc.next_check_at is null
				    and (s.last_polled_at is null
				         or s.last_polled_at + coalesce(cc.interval_seconds, s.poll_interval_seconds) * interval '1 second' <= $1))
			  )
			order by s.slug, c.position, c.id
			for update of cc skip locked
		),
		claimed as (
			update component_checks cc
			set next_check_at = $1::timestamptz + (due.effective_interval * interval '1 second')
			from due
			where cc.component_id = due.component_id
			returning cc.component_id
		)
		select s.id, s.slug, s.name, s.poll_interval_seconds, s.last_polled_at, s.next_poll_at,
		       c.id, c.source_id, c.name, cc.kind, cc.url, cc.timeout_ms,
		       cc.method, cc.request_headers, cc.auth_type, cc.auth_config, cc.body,
		       coalesce(cc.body_type, ''), coalesce(cc.interval_seconds, s.poll_interval_seconds)
		from claimed
		join components c on c.id = claimed.component_id
		join component_checks cc on cc.component_id = c.id
		join services s on s.id = c.service_id
		order by s.slug, c.position, c.id`,
		now.UTC(), ServiceKindMonitor, string(StatusPublished))
	if err != nil {
		return nil, fmt.Errorf("monitors: claim query: %w", err)
	}
	out, err := s.scanDueRows(rows)
	rows.Close()
	if err != nil {
		return nil, err
	}

	if len(out) > 0 {
		ids := make([]int64, 0, len(out))
		for _, monitor := range out {
			ids = append(ids, monitor.ID)
		}
		if _, err := tx.Exec(ctx, `
			update services s
			set next_poll_at = (
				select min(cc.next_check_at)
				from component_checks cc
				join components c on c.id = cc.component_id
				where c.service_id = s.id and c.active
			),
			updated_at = now()
			where s.id = any($1)`, ids); err != nil {
			return nil, fmt.Errorf("monitors: claim next poll: %w", err)
		}
		for i := range out {
			var next *time.Time
			if err := tx.QueryRow(ctx, `
				select min(cc.next_check_at)
				from component_checks cc
				join components c on c.id = cc.component_id
				where c.service_id = $1 and c.active`, out[i].ID).Scan(&next); err != nil {
				return nil, fmt.Errorf("monitors: claim next check %s: %w", out[i].Slug, err)
			}
			out[i].NextPollAt = next
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("monitors: claim commit: %w", err)
	}
	return out, nil
}

// ApplyMonitorResults records one round of checks for a monitor in one
// transaction: a per-component poll run per result, component state and events
// through the same helpers as status pages, the service state as the worst
// active component, and the alert deliveries that state change wakes.
func (s *Store) ApplyMonitorResults(
	ctx context.Context, serviceID int64, checkedAt time.Time, results []MonitorCheckResult,
) (bool, error) {
	if checkedAt.IsZero() {
		checkedAt = time.Now().UTC()
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("apply monitor: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var kind string
	err = tx.QueryRow(ctx, `select kind from services where id = $1 for update`, serviceID).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("apply monitor: read service: %w", err)
	}
	if kind != ServiceKindMonitor {
		return false, ErrNotMonitor
	}

	// A monitor's first completed check is a baseline for later transitions, but
	// if it is not ok the owner (and anyone else watching) is told once after the
	// normal settle window. A first check that is ok sends nothing.
	var hadState bool
	if err := tx.QueryRow(ctx, `
		select exists (select 1 from service_state where service_id = $1)`, serviceID,
	).Scan(&hadState); err != nil {
		return false, fmt.Errorf("apply monitor: read prior state: %w", err)
	}
	firstCheck := !hadState
	var firstNonOK []MonitorCheckResult

	changed := false
	for _, result := range results {
		var active bool
		err := tx.QueryRow(ctx, `
			select active from components where id = $1 and service_id = $2`,
			result.ComponentID, serviceID).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("apply monitor: read component %d: %w", result.ComponentID, err)
		}
		if !active {
			continue
		}

		if _, err := tx.Exec(ctx, `
			insert into poll_runs (service_id, component_id, ok, http_status, error, duration_ms, created_at)
			values ($1, $2, $3, $4, $5, $6, $7)`,
			serviceID, result.ComponentID, result.OK, nullInt(result.HTTPStatus),
			nullify(result.Error), result.DurationMS, checkedAt,
		); err != nil {
			return false, fmt.Errorf("apply monitor: insert poll run: %w", err)
		}

		if _, err := tx.Exec(ctx, `
			update component_checks cc
			set last_checked_at = $2::timestamptz,
			    next_check_at = $2::timestamptz + (coalesce(cc.interval_seconds, s.poll_interval_seconds) * interval '1 second')
			from components c, services s
			where cc.component_id = $1 and c.id = cc.component_id and s.id = c.service_id`,
			result.ComponentID, checkedAt); err != nil {
			return false, fmt.Errorf("apply monitor: update schedule: %w", err)
		}

		didChange, err := s.applyComponentState(
			ctx, tx, serviceID, result.ComponentID, result.Status, checkedAt, time.Time{})
		if err != nil {
			return false, err
		}
		if firstCheck && result.Status != adapters.HealthOK {
			firstNonOK = append(firstNonOK, result)
		}
		changed = changed || didChange
	}

	stateRows, err := tx.Query(ctx, `
		select coalesce(cs.status, 'unknown')
		from components c
		left join component_state cs on cs.component_id = c.id
		where c.service_id = $1 and c.active`, serviceID)
	if err != nil {
		return false, fmt.Errorf("apply monitor: read component states: %w", err)
	}
	var states []adapters.Health
	for stateRows.Next() {
		var state string
		if err := stateRows.Scan(&state); err != nil {
			stateRows.Close()
			return false, fmt.Errorf("apply monitor: scan component state: %w", err)
		}
		states = append(states, adapters.Health(state))
	}
	stateRows.Close()
	if err := stateRows.Err(); err != nil {
		return false, err
	}

	worst := adapters.Worst(states...)
	didChange, err := s.applyServiceState(ctx, tx, serviceID, serviceStateUpdate{
		status:  worst,
		source:  adapters.StatusSourceDerived,
		derived: worst,
	}, checkedAt, time.Time{})
	if err != nil {
		return false, err
	}
	changed = changed || didChange

	if firstCheck && len(results) > 0 && worst != adapters.HealthOK {
		if err := s.enqueueAlerts(ctx, tx, serviceID, FromFirstCheck, string(worst), checkedAt); err != nil {
			return false, err
		}
		for _, result := range firstNonOK {
			if err := s.enqueueComponentAlerts(
				ctx, tx, serviceID, result.ComponentID, FromFirstCheck, string(result.Status), checkedAt,
			); err != nil {
				return false, err
			}
		}
	}

	if _, err := tx.Exec(ctx, `
		update services s
		set last_polled_at = $2,
		    next_poll_at = (
			select min(cc.next_check_at)
			from component_checks cc
			join components c on c.id = cc.component_id
			where c.service_id = s.id and c.active
		    ),
		    poll_refusals = 0
		where s.id = $1 and s.kind = $3`, serviceID, checkedAt, ServiceKindMonitor); err != nil {
		return false, fmt.Errorf("apply monitor: update schedule: %w", err)
	}
	if err := s.rollupAfterPoll(ctx, tx, serviceID, checkedAt); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("apply monitor: commit: %w", err)
	}
	return changed, nil
}
