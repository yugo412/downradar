package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// MonitorComponentView is one active URL a monitor checks, as the dashboard
// editor sees it. SourceID is the component's public identifier, which the
// nested component routes take back.
type MonitorComponentView struct {
	SourceID     string     `json:"sourceId"`
	Name         string     `json:"name"`
	URL          string     `json:"url"`
	Kind         string     `json:"kind"`
	TimeoutMS    int        `json:"timeoutMs"`
	Method       string     `json:"method,omitempty"`
	Headers      []string   `json:"headers,omitempty"`
	AuthType     string     `json:"authType,omitempty"`
	AuthUsername string     `json:"authUsername,omitempty"`
	HasAuth      bool       `json:"hasAuth,omitempty"`
	Body         string     `json:"body,omitempty"`
	HasBody      bool       `json:"hasBody,omitempty"`
	BodyType     string     `json:"bodyType,omitempty"`
	Status       string     `json:"status,omitempty"`
	ChangedAt    *time.Time `json:"changedAt,omitempty"`
	// IntervalSeconds is the component's own cadence, or null when it follows
	// the monitor interval.
	IntervalSeconds *int       `json:"intervalSeconds,omitempty"`
	NextCheckAt     *time.Time `json:"nextCheckAt,omitempty"`
	LastCheckedAt   *time.Time `json:"lastCheckedAt,omitempty"`
}

// monitorComponentRow is one component as the query returns it, before the
// sealed headers and credential are opened into the view.
type monitorComponentRow struct {
	SourceID        string     `json:"sourceId"`
	Name            string     `json:"name"`
	URL             string     `json:"url"`
	Kind            string     `json:"kind"`
	TimeoutMS       int        `json:"timeoutMs"`
	Method          string     `json:"method"`
	RequestHeaders  *string    `json:"requestHeaders"`
	AuthType        string     `json:"authType"`
	AuthConfig      *string    `json:"authConfig"`
	Body            *string    `json:"body"`
	HasBody         bool       `json:"hasBody"`
	BodyType        string     `json:"bodyType"`
	Status          string     `json:"status"`
	ChangedAt       *time.Time `json:"changedAt"`
	IntervalSeconds *int       `json:"intervalSeconds"`
	NextCheckAt     *time.Time `json:"nextCheckAt"`
	LastCheckedAt   *time.Time `json:"lastCheckedAt"`
}

// AdminService is a vendor as the management screens see it: every column that
// can be edited, plus the state needed to decide what the row may do next.
// MonitorAlertSummary is the owner's alert state on a monitor, without the
// address it goes to. The list and management page use it to show whether the
// monitor has an active, paused or no alert.
type MonitorAlertSummary struct {
	State        string   `json:"state"`
	Channels     []string `json:"channels"`
	WholeService bool     `json:"wholeService"`
	ManagePath   string   `json:"managePath,omitempty"`
}

type AdminService struct {
	ID                    int64      `json:"id"`
	Slug                  string     `json:"slug"`
	Name                  string     `json:"name"`
	URL                   string     `json:"url"`
	Category              string     `json:"category,omitempty"`
	Region                string     `json:"region,omitempty"`
	LogoURL               string     `json:"logoUrl,omitempty"`
	Profile               string     `json:"profile"`
	Endpoint              string     `json:"endpoint,omitempty"`
	Aliases               []string   `json:"aliases"`
	GroupID               *int64     `json:"groupId,omitempty"`
	GroupSlug             string     `json:"groupSlug,omitempty"`
	GroupName             string     `json:"groupName,omitempty"`
	AllowSharedPage       bool       `json:"allowSharedPage"`
	PollIntervalSeconds   int        `json:"pollIntervalSeconds"`
	ActiveIntervalSeconds int        `json:"activeIntervalSeconds"`
	Status                string     `json:"status"`
	Kind                  string     `json:"kind"`
	State                 string     `json:"state"`
	Active                bool       `json:"active"`
	Paused                bool       `json:"paused"`
	Pinned                bool       `json:"pinned"`
	Visibility            string     `json:"visibility"`
	OwnerID               *int64     `json:"ownerId,omitempty"`
	OwnerName             string     `json:"ownerName,omitempty"`
	OwnerEmail            string     `json:"ownerEmail,omitempty"`
	LastPolledAt          *time.Time `json:"lastPolledAt,omitempty"`
	LastDetectedAt        *time.Time `json:"lastDetectedAt,omitempty"`
	NextPollAt            *time.Time `json:"nextPollAt,omitempty"`
	CreatedAt             time.Time  `json:"createdAt"`
	UpdatedAt             time.Time  `json:"updatedAt"`
	Components            int        `json:"components"`
	HasHistory            bool       `json:"hasHistory"`
	// MonitorComponents carries the active check URLs for a monitor; status-page
	// rows carry an empty list.
	MonitorComponents []MonitorComponentView `json:"monitorComponents"`
	// Alert is the owner's alert state on a monitor: active, paused or none,
	// with the channel kinds. Status-page rows carry nil.
	Alert *MonitorAlertSummary `json:"alert,omitempty"`
}

const adminServiceColumns = `
	s.id, s.slug, s.name, coalesce(s.url, ''), coalesce(s.category, ''), coalesce(s.region, ''),
	coalesce(s.logo_url, ''),
	coalesce(s.profile, ''), coalesce(s.endpoint, ''), s.aliases, s.allow_shared_page,
	s.poll_interval_seconds, s.active_interval_seconds, s.status, s.active, s.paused, s.visibility,
	s.pinned_at is not null,
	coalesce(st.status, 'unknown'),
	s.last_polled_at,
	s.last_detected_at,
	case when s.kind = 'monitor' and s.active and s.status = 'published' and not s.paused
	     then coalesce(s.next_poll_at, s.last_polled_at + s.poll_interval_seconds * interval '1 second')
	end,
	s.created_at, s.updated_at,
	s.owner_id, coalesce(u.name, ''), coalesce(u.email, ''),
	(select count(*) from components c where c.service_id = s.id),
	exists (select 1 from status_events e where e.service_id = s.id),
	s.kind,
	coalesce((
		select json_agg(json_build_object(
			'sourceId', c.source_id,
			'name', c.name,
			'url', cc.url,
			'kind', cc.kind,
			'timeoutMs', cc.timeout_ms,
			'method', cc.method,
			'authType', cc.auth_type,
			'hasBody', cc.body is not null and cc.body <> '',
			'body', cc.body,
			'bodyType', coalesce(cc.body_type, ''),
			'status', coalesce(cs.status, 'unknown'),
			'changedAt', cs.changed_at,
			'intervalSeconds', cc.interval_seconds,
			'nextCheckAt', cc.next_check_at,
			'lastCheckedAt', cc.last_checked_at,
			'requestHeaders', cc.request_headers,
			'authConfig', cc.auth_config
		) order by c.position, c.id)
		from components c
		join component_checks cc on cc.component_id = c.id
		left join component_state cs on cs.component_id = c.id
		where c.service_id = s.id and c.active
	), '[]'::json),
	s.group_id, coalesce(g.slug, ''), coalesce(g.name, ''),
	coalesce(case when s.kind = 'monitor' and s.owner_id is not null then (
		select json_build_object(
			'state', case
				when count(*) filter (where c.unsubscribed_at is null and c.paused_at is null) > 0 then 'active'
				when count(*) filter (where c.unsubscribed_at is null) > 0 then 'paused'
				else 'none' end,
			'channels', coalesce(json_agg(distinct c.kind) filter (where c.unsubscribed_at is null), '[]'::json),
			'wholeService', coalesce(bool_or(at.component_id is null), false)
		)
		from alert_subscriptions a
		left join alert_channels c on c.subscription_id = a.id
		left join alert_targets at on at.subscription_id = a.id
		where a.service_id = s.id and a.user_id = s.owner_id
	) end, 'null'::json)::text`

const adminServiceFrom = `
	from services s
	left join users u on u.id = s.owner_id
	left join service_state st on st.service_id = s.id
	left join service_groups g on g.id = s.group_id`

func (s *Store) scanAdminService(row rowScanner) (*AdminService, error) {
	var a AdminService
	var monitorComponents []byte
	var alertRaw string
	if err := row.Scan(
		&a.ID, &a.Slug, &a.Name, &a.URL, &a.Category, &a.Region, &a.LogoURL,
		&a.Profile, &a.Endpoint, &a.Aliases, &a.AllowSharedPage,
		&a.PollIntervalSeconds, &a.ActiveIntervalSeconds, &a.Status, &a.Active, &a.Paused, &a.Visibility,
		&a.Pinned, &a.State,
		&a.LastPolledAt, &a.LastDetectedAt, &a.NextPollAt, &a.CreatedAt, &a.UpdatedAt,
		&a.OwnerID, &a.OwnerName, &a.OwnerEmail,
		&a.Components, &a.HasHistory, &a.Kind, &monitorComponents,
		&a.GroupID, &a.GroupSlug, &a.GroupName, &alertRaw,
	); err != nil {
		return nil, err
	}
	if a.Aliases == nil {
		a.Aliases = []string{}
	}
	if alertRaw != "" && alertRaw != "null" {
		var alert MonitorAlertSummary
		if err := json.Unmarshal([]byte(alertRaw), &alert); err != nil {
			return nil, fmt.Errorf("decode monitor alert: %w", err)
		}
		if alert.Channels == nil {
			alert.Channels = []string{}
		}
		alert.Channels = orderChannelKinds(alert.Channels)
		alert.ManagePath = "/alerts/" + a.Slug
		a.Alert = &alert
	}
	a.MonitorComponents = []MonitorComponentView{}
	if len(monitorComponents) > 0 {
		var rows []monitorComponentRow
		if err := json.Unmarshal(monitorComponents, &rows); err != nil {
			return nil, fmt.Errorf("decode monitor components: %w", err)
		}
		for _, row := range rows {
			view := MonitorComponentView{
				SourceID:        row.SourceID,
				Name:            row.Name,
				URL:             row.URL,
				Kind:            row.Kind,
				TimeoutMS:       row.TimeoutMS,
				Method:          row.Method,
				AuthType:        row.AuthType,
				HasBody:         row.HasBody,
				BodyType:        row.BodyType,
				Status:          row.Status,
				ChangedAt:       row.ChangedAt,
				IntervalSeconds: row.IntervalSeconds,
				NextCheckAt:     row.NextCheckAt,
				LastCheckedAt:   row.LastCheckedAt,
			}
			if row.Body != nil {
				view.Body = *row.Body
			}
			if view.Method == "" {
				view.Method = CheckMethodGet
			}
			if view.Status == "" {
				view.Status = "unknown"
			}
			if view.AuthType == "" {
				view.AuthType = CheckAuthNone
			}
			headers, err := s.openHeaders(row.RequestHeaders)
			if err != nil {
				return nil, fmt.Errorf("decode monitor headers: %w", err)
			}
			view.Headers = headerNames(headers)
			auth, err := s.openAuth(row.AuthConfig)
			if err != nil {
				return nil, fmt.Errorf("decode monitor auth: %w", err)
			}
			view.AuthUsername = auth.Username
			view.HasAuth = row.AuthConfig != nil && *row.AuthConfig != ""
			a.MonitorComponents = append(a.MonitorComponents, view)
		}
	}
	return &a, nil
}

// AdminListServices returns rows for the management list. filter is all, proposed,
// published, rejected, no_match or removed (soft deleted, kept for history), and
// search matches name, slug and url. Staff see every row, others only their own.
func (s *Store) AdminListServices(ctx context.Context, filter, search string, viewer Viewer) ([]AdminService, error) {
	if filter == "" {
		filter = "all"
	}

	rows, err := s.pool.Query(ctx, `
		select `+adminServiceColumns+adminServiceFrom+`
		where ($1 = 'all'
		       or ($1 = 'removed' and not s.active)
		       or ($1 in ('proposed', 'no_match', 'published', 'rejected') and s.active and s.status = $1))
		  and ($2 = ''
		       or position(lower($2) in lower(s.name)) > 0
		       or position(lower($2) in lower(s.slug)) > 0
		       or position(lower($2) in lower(coalesce(s.region, ''))) > 0
		       or position(lower($2) in lower(coalesce(s.url, ''))) > 0
		       or exists (
		              select 1 from unnest(s.aliases) as a
		              where position(lower($2) in lower(a)) > 0))
		  and ($4::boolean or s.owner_id = $3::bigint)
		order by
			case
				when s.active and s.status = 'proposed' then 0
				when s.active and s.status = 'no_match' then 1
				when s.active and s.status = 'published' then 2
				when s.active then 3
				else 4
			end,
			s.name`, filter, search, viewer.UserID, viewer.IsStaff)
	if err != nil {
		return nil, fmt.Errorf("services: admin list: %w", err)
	}
	defer rows.Close()

	var out []AdminService
	for rows.Next() {
		a, err := s.scanAdminService(rows)
		if err != nil {
			return nil, fmt.Errorf("services: admin scan: %w", err)
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// DistinctCategories lists the categories already in use, so the form can offer
// them as suggestions rather than making every editor retype them.
func (s *Store) DistinctCategories(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		select distinct category from services
		where category is not null and category <> ''
		order by category`)
	if err != nil {
		return nil, fmt.Errorf("services: categories: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var category string
		if err := rows.Scan(&category); err != nil {
			return nil, fmt.Errorf("services: scan category: %w", err)
		}
		out = append(out, category)
	}
	return out, rows.Err()
}

func (s *Store) AdminGetService(ctx context.Context, slug string) (*AdminService, error) {
	a, err := s.scanAdminService(s.pool.QueryRow(ctx, `
		select `+adminServiceColumns+adminServiceFrom+`
		where s.slug = $1`, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("services: admin get %s: %w", slug, err)
	}
	return a, nil
}

type NewService struct {
	Name                  string
	URL                   string
	Profile               string
	Category              string
	Region                string
	LogoURL               string
	Endpoint              string
	Aliases               []string
	GroupID               *int64
	PollIntervalSeconds   int
	ActiveIntervalSeconds int
	// Status is empty for a vendor that is live. A vendor added without a
	// profile that nothing could read is stored as no_match instead.
	Status string
	// Visibility is who may see the row: the catalogue, or only its owner and
	// the staff. An empty value follows OwnerID, which is what every caller
	// before the column meant.
	Visibility string
	OwnerID    *int64
}

// CreateService adds a vendor that is live straight away, which is why the url
// and profile are validated by the caller: a published row without a profile is
// silently skipped by the poller.
func (s *Store) CreateService(ctx context.Context, in NewService) (string, error) {
	slug, err := s.uniqueSlug(ctx, Slugify(in.Name))
	if err != nil {
		return "", err
	}

	aliases := in.Aliases
	if aliases == nil {
		aliases = []string{}
	}

	status := in.Status
	if status == "" {
		status = string(StatusPublished)
	}

	visibility := in.Visibility
	if visibility == "" {
		visibility = VisibilityPublic
		if in.OwnerID != nil {
			visibility = VisibilityPrivate
		}
	}

	pollSeconds := in.PollIntervalSeconds
	if pollSeconds <= 0 {
		pollSeconds = s.defaultPollSeconds
	}
	activeSeconds := in.ActiveIntervalSeconds
	if activeSeconds <= 0 {
		activeSeconds = s.defaultActiveSeconds
	}

	if _, err := s.pool.Exec(ctx, `
		insert into services (slug, name, url, category, region, logo_url, profile, endpoint,
		                      aliases, include_components, allow_shared_page, active,
		                      poll_interval_seconds, active_interval_seconds, status,
		                      visibility, owner_id, group_id, updated_at)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9, '{}', false, true, $10, $11, $12, $13, $14, $15, now())`,
		slug, in.Name, nullify(in.URL), nullify(in.Category), nullify(in.Region), nullify(in.LogoURL),
		nullify(in.Profile), nullify(in.Endpoint), aliases,
		pollSeconds, activeSeconds, status, visibility, in.OwnerID, in.GroupID,
	); err != nil {
		return "", fmt.Errorf("services: create %s: %w", slug, err)
	}
	return slug, nil
}

// ServicePatch carries only the fields the caller wants to change. A nil field
// is left alone; an empty string clears a nullable column.
type ServicePatch struct {
	Name *string
	// Slug moves the row to another address. A slug that is already taken is
	// refused with ErrSlugTaken rather than numbered.
	Slug     *string
	URL      *string
	Profile  *string
	Category *string
	Region   *string
	LogoURL  *string
	Endpoint *string
	Aliases  *[]string
	Status   *string
	Active   *bool
	Paused   *bool
	// The intervals are declared by the profile, so they travel with it when the
	// profile changes. A nil field leaves the stored value alone.
	PollIntervalSeconds   *int
	ActiveIntervalSeconds *int
	// SetOwner has to be separate from OwnerID, because a nil OwnerID is a
	// meaningful value here: it is what moves a service back to the catalogue.
	SetOwner bool
	OwnerID  *int64
	// Visibility moves a row between the catalogue and one person's list
	// without touching whose it is.
	Visibility *string
	// SetGroup has to be separate from GroupID, because a nil GroupID is a
	// meaningful value here: it is what takes a service out of its group.
	SetGroup bool
	GroupID  *int64
}

func (p ServicePatch) Empty() bool {
	return p.Name == nil && p.Slug == nil && p.URL == nil && p.Profile == nil && p.Category == nil &&
		p.Region == nil && p.LogoURL == nil && p.Endpoint == nil && p.Aliases == nil && p.Status == nil &&
		p.Active == nil && p.Paused == nil && p.PollIntervalSeconds == nil && p.ActiveIntervalSeconds == nil &&
		!p.SetOwner && p.Visibility == nil && !p.SetGroup
}

func (s *Store) UpdateService(ctx context.Context, slug string, p ServicePatch) error {
	tag, err := s.pool.Exec(ctx, `
		update services set
			name       = coalesce($2::text, name),
			url        = case when $3::text is null then url else nullif($3::text, '') end,
			profile    = case when $4::text is null then profile else nullif($4::text, '') end,
			category   = case when $5::text is null then category else nullif($5::text, '') end,
			logo_url   = case when $6::text is null then logo_url else nullif($6::text, '') end,
			endpoint   = case when $7::text is null then endpoint else nullif($7::text, '') end,
			aliases    = coalesce($8::text[], aliases),
			status     = coalesce($9::text, status),
			active     = coalesce($10::boolean, active),
			owner_id   = case when $11::boolean then $12::bigint else owner_id end,
			poll_interval_seconds   = coalesce($13::int, poll_interval_seconds),
			active_interval_seconds = coalesce($14::int, active_interval_seconds),
			visibility = coalesce($15::text, visibility),
			slug       = coalesce($16::text, slug),
			paused     = coalesce($17::boolean, paused),
			-- A pause takes the row off the board too: a pinned service that is no
			-- longer polled would keep a highlight nobody is refreshing.
			pinned_at  = case when $17::boolean is true then null else pinned_at end,
			-- Resuming starts the failure count over: the person asked for another
			-- try, so the attempts before it no longer count against the limit.
			detection_attempts = case when $17::boolean is false then 0 else detection_attempts end,
			group_id   = case when $19::boolean then $20::bigint else group_id end,
			region     = case when $21::text is null then region else nullif($21::text, '') end,
			updated_at = now()
		where slug = $1 and kind = $18`,
		slug, p.Name, p.URL, p.Profile, p.Category, p.LogoURL, p.Endpoint,
		p.Aliases, p.Status, p.Active, p.SetOwner, p.OwnerID,
		p.PollIntervalSeconds, p.ActiveIntervalSeconds, p.Visibility, p.Slug, p.Paused,
		ServiceKindStatusPage, p.SetGroup, p.GroupID, p.Region)
	if err != nil {
		// The unique index on the address is the only one this statement can
		// trip, and a taken address is a person's answer to correct, not a fault.
		if isUniqueViolation(err) {
			return ErrSlugTaken
		}
		return fmt.Errorf("services: update %s: %w", slug, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetServicePinned puts a service above the rest of the board, or takes it back
// down. Only a live, published row can be pinned; unpinning is always allowed,
// so a row that changed stage while pinned can still be cleared.
func (s *Store) SetServicePinned(ctx context.Context, slug string, pinned bool) error {
	var id int64
	var err error
	if pinned {
		err = s.pool.QueryRow(ctx, `
			update services set pinned_at = now(), updated_at = now()
			where slug = $1 and active and status = 'published'
			returning id`, slug).Scan(&id)
	} else {
		err = s.pool.QueryRow(ctx, `
			update services set pinned_at = null, updated_at = now()
			where slug = $1 returning id`, slug).Scan(&id)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("services: set pinned %s: %w", slug, err)
	}
	return nil
}

const (
	DeletePermanently = "deleted"
	DeleteDeactivated = "deactivated"
)

// DeleteService decides what "delete" means for this row. A proposal has never
// been polled, so it is removed outright. A vendor that is live has history
// worth keeping, so it is only deactivated and can be restored later.
func (s *Store) DeleteService(ctx context.Context, slug string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("services: delete begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	err = tx.QueryRow(ctx, `select status from services where slug = $1 for update`, slug).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("services: delete lookup %s: %w", slug, err)
	}

	if status == string(StatusProposed) {
		if _, err := deleteServiceRows(ctx, tx, slug); err != nil {
			return "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", fmt.Errorf("services: delete commit %s: %w", slug, err)
		}
		return DeletePermanently, nil
	}

	if _, err := tx.Exec(ctx, `
		update services set active = false, pinned_at = null, updated_at = now() where slug = $1`, slug); err != nil {
		return "", fmt.Errorf("services: deactivate %s: %w", slug, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("services: deactivate commit %s: %w", slug, err)
	}
	return DeleteDeactivated, nil
}

// deleteServiceRows takes a service away for good, and everything only ever about
// it goes through the foreign keys: components, events, poll runs, raw payloads
// and alerts. It returns how many rows went, so a missing slug is distinguishable.
func deleteServiceRows(ctx context.Context, tx pgx.Tx, slug string) (int64, error) {
	tag, err := tx.Exec(ctx, `delete from services where slug = $1`, slug)
	if err != nil {
		return 0, fmt.Errorf("services: delete %s: %w", slug, err)
	}
	return tag.RowsAffected(), nil
}

// PurgeService takes a row away for good. Everything hanging off it goes through
// the foreign keys: components, status events, poll runs, raw payloads and targets.
// A subscription only watching this vendor goes too, even somebody else's.
func (s *Store) PurgeService(ctx context.Context, slug string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("services: purge begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	removed, err := deleteServiceRows(ctx, tx, slug)
	if err != nil {
		return err
	}
	if removed == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("services: purge commit %s: %w", slug, err)
	}
	return nil
}

// ProfileUsage counts the services that run on each profile. A profile nobody
// uses is absent rather than zero, so the caller fills in the zero.
func (s *Store) ProfileUsage(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `
		select profile, count(*)
		from services
		where profile <> ''
		group by profile`)
	if err != nil {
		return nil, fmt.Errorf("services: profile usage: %w", err)
	}
	defer rows.Close()

	out := make(map[string]int)
	for rows.Next() {
		var profile string
		var count int
		if err := rows.Scan(&profile, &count); err != nil {
			return nil, fmt.Errorf("services: scan profile usage: %w", err)
		}
		out[profile] = count
	}
	return out, rows.Err()
}
