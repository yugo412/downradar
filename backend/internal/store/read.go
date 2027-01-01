package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"downradar.info/backend/internal/adapters"
)

var ErrNotFound = errors.New("store: not found")

// ErrSlugTaken is a service asked to answer to an address that another row
// already has. A slug someone typed is refused rather than numbered: they meant
// that address, not the next free one.
var ErrSlugTaken = errors.New("store: slug taken")

// ErrNoBotToken is a chat that has no bot to speak to it. A way that could never
// be sent to is refused rather than saved and left looking set up.
var ErrNoBotToken = errors.New("store: no bot for the chat")

type StatusScope struct {
	Affected int      `json:"affected"`
	Total    int      `json:"total"`
	Groups   []string `json:"groups"`
}

type VendorSummary struct {
	Slug     string   `json:"slug"`
	Name     string   `json:"name"`
	URL      string   `json:"url"`
	Aliases  []string `json:"aliases,omitempty"`
	Category string   `json:"category,omitempty"`
	// Region is display and search metadata: a code, city, country or continent
	// kept apart from the name and from the adapter endpoint.
	Region  string `json:"region,omitempty"`
	LogoURL string `json:"logoUrl,omitempty"`
	Status  string `json:"status"`
	Kind    string `json:"kind,omitempty"`
	// StatusSource says whether Status came from the vendor overall state or
	// from the proportional component calculation. Scope and the derived status
	// stay alongside it so a status is never shown without its evidence.
	StatusSource          string      `json:"statusSource,omitempty"`
	ReportedStatus        string      `json:"reportedStatus,omitempty"`
	DerivedStatus         string      `json:"derivedStatus,omitempty"`
	StatusInconsistent    bool        `json:"statusInconsistent,omitempty"`
	StatusStale           bool        `json:"statusStale,omitempty"`
	StatusSourceUpdatedAt *time.Time  `json:"statusSourceUpdatedAt,omitempty"`
	Scope                 StatusScope `json:"scope"`
	// OwnerName is the display name of a user monitor's owner; status pages do
	// not expose an owner. PollIntervalSeconds is the monitor cadence.
	OwnerName           string     `json:"ownerName,omitempty"`
	PollIntervalSeconds int        `json:"pollIntervalSeconds,omitempty"`
	ChangedAt           *time.Time `json:"changedAt,omitempty"`
	Components          int        `json:"components"`
	Degraded            int        `json:"degradedComponents"`
	LastPolledAt        *time.Time `json:"lastPolledAt,omitempty"`
	// Pinned says staff put this row above the rest of the board while it is
	// drawing attention. It clears itself when the service is operational.
	Pinned bool `json:"pinned,omitempty"`
	// GroupSlug and GroupName are the group the service belongs to, when staff
	// have put it in one. The list carries them so an index card can name the
	// provider without asking for every service's detail.
	GroupSlug string `json:"groupSlug,omitempty"`
	GroupName string `json:"groupName,omitempty"`
}

type ComponentView struct {
	SourceID string `json:"sourceId"`
	Name     string `json:"name"`
	Group    string `json:"group,omitempty"`
	// URL is the check target of a user monitor component; status-page
	// components do not have one.
	URL       string     `json:"url,omitempty"`
	Position  int        `json:"position"`
	Status    string     `json:"status"`
	ChangedAt *time.Time `json:"changedAt,omitempty"`
	// Hidden is staff-only: the public list never contains a hidden component.
	Hidden bool `json:"hidden,omitempty"`
}

type EventView struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	Previous  string    `json:"previousStatus,omitempty"`
	Component string    `json:"component,omitempty"`
	ChangedAt time.Time `json:"changedAt"`
}

type IncidentView struct {
	SourceID   string     `json:"sourceId"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Impact     string     `json:"impact,omitempty"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
	URL        string     `json:"url,omitempty"`
}

// GeneratedSummary is the short, machine-written description kept beside the
// official state. InputHash is how the writer knows the state it summarised is
// still the state on the page; neither it nor the model is part of the public
// answer.
type GeneratedSummary struct {
	Text        string    `json:"text"`
	GeneratedAt time.Time `json:"generatedAt"`
	Model       string    `json:"-"`
	InputHash   string    `json:"-"`
}

type VendorDetail struct {
	VendorSummary
	// Paused says staff stopped polling this row. The rest of the answer is the
	// last known state, not a fresh reading.
	Paused           bool              `json:"paused"`
	Group            *GroupLink        `json:"group,omitempty"`
	ComponentsList   []ComponentView   `json:"componentsList"`
	RecentEvents     []EventView       `json:"recentEvents"`
	Incidents        []IncidentView    `json:"incidents"`
	GeneratedSummary *GeneratedSummary `json:"generatedSummary,omitempty"`
	// SupportsIncidents says the adapter behind this service can emit
	// incidents, so alert settings can offer incident events only where they
	// can actually happen. It is set by the API from profile metadata.
	SupportsIncidents bool `json:"supportsIncidents"`
	// Profile is the adapter profile row, kept out of the public answer because
	// it is staff metadata used to resolve the capability above.
	Profile string `json:"-"`
}

func (s *Store) ListVendors(ctx context.Context) ([]VendorSummary, error) {
	rows, err := s.pool.Query(ctx, `
		select s.slug,
		       s.name,
		       coalesce(s.url, ''),
		       coalesce(s.category, ''),
		       coalesce(s.region, ''),
		       coalesce(s.logo_url, ''),
		       coalesce(ss.status, 'unknown'),
		       ss.changed_at,
		       s.last_polled_at,
		       coalesce(agg.total, 0),
		       coalesce(agg.degraded, 0),
		       s.pinned_at is not null,
		       s.kind,
		       case when s.kind = $1 then coalesce(u.name, '') else '' end,
		       case when s.kind = $1 then s.poll_interval_seconds else 0 end,
		       s.aliases,
		       coalesce(g.slug, ''),
		       coalesce(g.name, ''),
		       coalesce(ss.status_source, 'vendor'),
		       coalesce(ss.reported_status, ''),
		       coalesce(ss.derived_status, ''),
		       ss.source_updated_at,
		       coalesce(agg.affected, 0),
		       coalesce(agg.groups, '{}'),
		       agg.latest_change
		from services s
		left join users u on u.id = s.owner_id
		left join service_groups g on g.id = s.group_id
		left join service_state ss on ss.service_id = s.id
		left join lateral (
			select count(*) as total,
			       count(*) filter (where cs.status <> 'ok') as degraded,
			       count(*) filter (where cs.status in ('degraded', 'partial', 'major')) as affected,
			       coalesce(array_remove(array_agg(distinct c.group_name) filter (
			           where cs.status in ('degraded', 'partial', 'major')
			             and coalesce(c.group_name, '') <> ''), null), '{}') as groups,
			       max(cs.changed_at) as latest_change
			from components c
			join component_state cs on cs.component_id = c.id
			where c.service_id = s.id and c.active and not c.hidden
		) agg on true
		where s.active and s.status = 'published' and s.visibility = 'public'
		order by s.pinned_at is not null desc, s.name`, ServiceKindMonitor)
	if err != nil {
		return nil, fmt.Errorf("read: list vendors: %w", err)
	}
	defer rows.Close()

	return scanVendorSummaries(rows)
}

func scanVendorSummaries(rows pgx.Rows) ([]VendorSummary, error) {
	var out []VendorSummary
	for rows.Next() {
		var v VendorSummary
		var source, reported, derived string
		var sourceUpdatedAt, latestChange *time.Time
		var groups []string
		if err := rows.Scan(&v.Slug, &v.Name, &v.URL, &v.Category, &v.Region, &v.LogoURL, &v.Status,
			&v.ChangedAt, &v.LastPolledAt, &v.Components, &v.Degraded, &v.Pinned, &v.Kind,
			&v.OwnerName, &v.PollIntervalSeconds, &v.Aliases, &v.GroupSlug, &v.GroupName,
			&source, &reported, &derived, &sourceUpdatedAt, &v.Scope.Affected, &groups, &latestChange); err != nil {
			return nil, fmt.Errorf("read: scan vendor: %w", err)
		}
		if groups == nil {
			groups = []string{}
		}
		v.Scope.Groups = groups
		v.Scope.Total = v.Components
		applyStatusMetadata(&v, source, reported, derived, sourceUpdatedAt, latestChange)
		out = append(out, v)
	}
	return out, rows.Err()
}

const staleVendorStatusAge = 24 * time.Hour

// applyStatusMetadata fills the derived/source fields shared by list, detail
// and group rows. Legacy rows without a recorded source keep the existing
// status as vendor-reported until their next poll.
func applyStatusMetadata(v *VendorSummary, source, reported, derived string, sourceUpdatedAt, latestChange *time.Time) {
	if source == "" {
		source = string(adapters.StatusSourceVendor)
	}
	if source == string(adapters.StatusSourceDerived) {
		reported = ""
		sourceUpdatedAt = nil
	}
	if reported == "" && source == string(adapters.StatusSourceVendor) {
		reported = v.Status
	}
	if derived == "" {
		derived = v.Status
	}
	v.StatusSource = source
	v.ReportedStatus = reported
	v.DerivedStatus = derived
	v.StatusSourceUpdatedAt = sourceUpdatedAt
	v.StatusInconsistent = source == string(adapters.StatusSourceVendor) &&
		derived != "" && v.Status != derived
	v.StatusStale = source == string(adapters.StatusSourceVendor) &&
		sourceUpdatedAt != nil && latestChange != nil &&
		latestChange.Sub(*sourceUpdatedAt) > staleVendorStatusAge
}

// VendorSummaryByID is the public list row of one service. The live feed sends
// it with each poll so an open page can replace its copy of that row without
// asking for the whole catalogue, and the poller reads exactly one row per poll
// rather than listing the site.
func (s *Store) VendorSummaryByID(ctx context.Context, serviceID int64) (*VendorSummary, error) {
	rows, err := s.pool.Query(ctx, `
		select s.slug,
		       s.name,
		       coalesce(s.url, ''),
		       coalesce(s.category, ''),
		       coalesce(s.region, ''),
		       coalesce(s.logo_url, ''),
		       coalesce(ss.status, 'unknown'),
		       ss.changed_at,
		       s.last_polled_at,
		       coalesce(agg.total, 0),
		       coalesce(agg.degraded, 0),
		       s.pinned_at is not null,
		       s.kind,
		       case when s.kind = $2 then coalesce(u.name, '') else '' end,
		       case when s.kind = $2 then s.poll_interval_seconds else 0 end,
		       s.aliases,
		       coalesce(g.slug, ''),
		       coalesce(g.name, ''),
		       coalesce(ss.status_source, 'vendor'),
		       coalesce(ss.reported_status, ''),
		       coalesce(ss.derived_status, ''),
		       ss.source_updated_at,
		       coalesce(agg.affected, 0),
		       coalesce(agg.groups, '{}'),
		       agg.latest_change
		from services s
		left join users u on u.id = s.owner_id
		left join service_groups g on g.id = s.group_id
		left join service_state ss on ss.service_id = s.id
		left join lateral (
			select count(*) as total,
			       count(*) filter (where cs.status <> 'ok') as degraded,
			       count(*) filter (where cs.status in ('degraded', 'partial', 'major')) as affected,
			       coalesce(array_remove(array_agg(distinct c.group_name) filter (
			           where cs.status in ('degraded', 'partial', 'major')
			             and coalesce(c.group_name, '') <> ''), null), '{}') as groups,
			       max(cs.changed_at) as latest_change
			from components c
			join component_state cs on cs.component_id = c.id
			where c.service_id = s.id and c.active and not c.hidden
		) agg on true
		where s.id = $1 and s.active and s.status = 'published' and s.visibility = 'public'`,
		serviceID, ServiceKindMonitor)
	if err != nil {
		return nil, fmt.Errorf("read: vendor summary: %w", err)
	}
	defer rows.Close()

	list, err := scanVendorSummaries(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

// OwnedVendors is the public list shape, scoped to the published services of one
// person. The dashboard adds them for a signed in visitor in the browser, so the
// cached page stays public.
func (s *Store) OwnedVendors(ctx context.Context, userID int64) ([]VendorSummary, error) {
	rows, err := s.pool.Query(ctx, `
		select s.slug,
		       s.name,
		       coalesce(s.url, ''),
		       coalesce(s.category, ''),
		       coalesce(s.region, ''),
		       coalesce(s.logo_url, ''),
		       coalesce(ss.status, 'unknown'),
		       ss.changed_at,
		       s.last_polled_at,
		       coalesce(agg.total, 0),
		       coalesce(agg.degraded, 0),
		       s.pinned_at is not null,
		       s.kind,
		       case when s.kind = $2 then coalesce(u.name, '') else '' end,
		       case when s.kind = $2 then s.poll_interval_seconds else 0 end,
		       s.aliases,
		       coalesce(g.slug, ''),
		       coalesce(g.name, ''),
		       coalesce(ss.status_source, 'vendor'),
		       coalesce(ss.reported_status, ''),
		       coalesce(ss.derived_status, ''),
		       ss.source_updated_at,
		       coalesce(agg.affected, 0),
		       coalesce(agg.groups, '{}'),
		       agg.latest_change
		from services s
		left join users u on u.id = s.owner_id
		left join service_groups g on g.id = s.group_id
		left join service_state ss on ss.service_id = s.id
		left join lateral (
			select count(*) as total,
			       count(*) filter (where cs.status <> 'ok') as degraded,
			       count(*) filter (where cs.status in ('degraded', 'partial', 'major')) as affected,
			       coalesce(array_remove(array_agg(distinct c.group_name) filter (
			           where cs.status in ('degraded', 'partial', 'major')
			             and coalesce(c.group_name, '') <> ''), null), '{}') as groups,
			       max(cs.changed_at) as latest_change
			from components c
			join component_state cs on cs.component_id = c.id
			where c.service_id = s.id and c.active and not c.hidden
		) agg on true
		where s.active and s.status = 'published' and s.owner_id = $1
		order by s.pinned_at is not null desc, s.name`, userID, ServiceKindMonitor)
	if err != nil {
		return nil, fmt.Errorf("read: owned vendors: %w", err)
	}
	defer rows.Close()

	return scanVendorSummaries(rows)
}

// GetVendor returns one vendor's detail. viewer decides which rows are visible:
// the public sees the catalogue, an owner sees their own private services, and
// staff see everything.
func (s *Store) GetVendor(ctx context.Context, slug string, viewer Viewer) (*VendorDetail, error) {
	var v VendorDetail
	var serviceID int64
	var summaryText, summaryModel, summaryHash string
	var summaryAt *time.Time
	var groupSlug, groupName, groupLogoURL string
	var statusSource, reportedStatus, derivedStatus string
	var sourceUpdatedAt *time.Time

	err := s.pool.QueryRow(ctx, `
		select s.id, s.slug, s.name, coalesce(s.url, ''), coalesce(s.category, ''), coalesce(s.region, ''),
		       coalesce(s.logo_url, ''),
		       coalesce(ss.status, 'unknown'), ss.changed_at, s.last_polled_at, s.paused,
		       s.pinned_at is not null, s.kind,
		       case when s.kind = $4 then coalesce(u.name, '') else '' end,
		       case when s.kind = $4 then s.poll_interval_seconds else 0 end,
		       coalesce(sm.summary, ''), sm.generated_at,
		       coalesce(sm.model, ''), coalesce(sm.input_hash, ''), s.aliases,
		       coalesce(g.slug, ''), coalesce(g.name, ''), coalesce(g.logo_url, ''),
		       coalesce(s.profile, ''),
		       coalesce(ss.status_source, 'vendor'), coalesce(ss.reported_status, ''),
		       coalesce(ss.derived_status, ''), ss.source_updated_at
		from services s
		left join users u on u.id = s.owner_id
		left join service_state ss on ss.service_id = s.id
		left join service_summaries sm on sm.service_id = s.id
		left join service_groups g on g.id = s.group_id
		where s.slug = $1 and s.active and s.status = 'published'
		  and (s.visibility = 'public'
		       or ($2::bigint > 0 and s.owner_id = $2)
		       or $3::boolean)`, slug, viewer.UserID, viewer.IsStaff, ServiceKindMonitor,
	).Scan(&serviceID, &v.Slug, &v.Name, &v.URL, &v.Category, &v.Region, &v.LogoURL, &v.Status, &v.ChangedAt, &v.LastPolledAt, &v.Paused,
		&v.Pinned, &v.Kind, &v.OwnerName, &v.PollIntervalSeconds, &summaryText, &summaryAt, &summaryModel, &summaryHash,
		&v.Aliases, &groupSlug, &groupName, &groupLogoURL, &v.Profile,
		&statusSource, &reportedStatus, &derivedStatus, &sourceUpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read: get vendor %s: %w", slug, err)
	}
	if groupSlug != "" {
		v.Group = &GroupLink{Slug: groupSlug, Name: groupName, LogoURL: groupLogoURL}
	}
	if v.Kind == ServiceKindStatusPage && summaryText != "" && summaryAt != nil && s.summariesEnabled {
		v.GeneratedSummary = &GeneratedSummary{
			Text:        summaryText,
			GeneratedAt: *summaryAt,
			Model:       summaryModel,
			InputHash:   summaryHash,
		}
	}

	v.ComponentsList = []ComponentView{}
	v.RecentEvents = []EventView{}
	v.Incidents = []IncidentView{}

	rows, err := s.pool.Query(ctx, `
		select c.source_id, c.name, coalesce(c.group_name, ''), c.position,
		       coalesce(cs.status, 'unknown'), cs.changed_at, coalesce(cc.url, '')
		from components c
		left join component_state cs on cs.component_id = c.id
		left join component_checks cc on cc.component_id = c.id
		where c.service_id = $1 and c.active and not c.hidden
		order by c.position, c.name`, serviceID)
	if err != nil {
		return nil, fmt.Errorf("read: components %s: %w", slug, err)
	}
	for rows.Next() {
		var c ComponentView
		if err := rows.Scan(&c.SourceID, &c.Name, &c.Group, &c.Position, &c.Status, &c.ChangedAt, &c.URL); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read: scan component: %w", err)
		}
		v.ComponentsList = append(v.ComponentsList, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	v.Components = len(v.ComponentsList)
	v.Scope.Total = v.Components
	groupSet := map[string]bool{}
	var latestChange *time.Time
	for _, c := range v.ComponentsList {
		if c.Status != "ok" {
			v.Degraded++
		}
		switch c.Status {
		case "degraded", "partial", "major":
			v.Scope.Affected++
			if c.Group != "" {
				groupSet[c.Group] = true
			}
		}
		if c.ChangedAt != nil && (latestChange == nil || c.ChangedAt.After(*latestChange)) {
			at := *c.ChangedAt
			latestChange = &at
		}
	}
	groups := make([]string, 0, len(groupSet))
	for group := range groupSet {
		groups = append(groups, group)
	}
	sort.Strings(groups)
	v.Scope.Groups = groups
	applyStatusMetadata(&v.VendorSummary, statusSource, reportedStatus, derivedStatus, sourceUpdatedAt, latestChange)

	eventRows, err := s.pool.Query(ctx, `
		select e.id, e.status, coalesce(e.previous_status, ''), coalesce(c.name, ''), e.changed_at
		from status_events e
		left join components c on c.id = e.component_id
		where e.service_id = $1
		  and (e.component_id is null or not coalesce(c.hidden, false))
		order by e.changed_at desc
		limit 30`, serviceID)
	if err != nil {
		return nil, fmt.Errorf("read: events %s: %w", slug, err)
	}
	for eventRows.Next() {
		var e EventView
		if err := eventRows.Scan(&e.ID, &e.Status, &e.Previous, &e.Component, &e.ChangedAt); err != nil {
			eventRows.Close()
			return nil, fmt.Errorf("read: scan event: %w", err)
		}
		v.RecentEvents = append(v.RecentEvents, e)
	}
	eventRows.Close()
	if err := eventRows.Err(); err != nil {
		return nil, err
	}

	incRows, err := s.pool.Query(ctx, `
		select source_id, name, status, coalesce(impact, ''), started_at, resolved_at, coalesce(url, '')
		from incidents
		where service_id = $1
		order by started_at desc nulls last
		limit 20`, serviceID)
	if err != nil {
		return nil, fmt.Errorf("read: incidents %s: %w", slug, err)
	}
	for incRows.Next() {
		var i IncidentView
		if err := incRows.Scan(&i.SourceID, &i.Name, &i.Status, &i.Impact,
			&i.StartedAt, &i.ResolvedAt, &i.URL); err != nil {
			incRows.Close()
			return nil, fmt.Errorf("read: scan incident: %w", err)
		}
		v.Incidents = append(v.Incidents, i)
	}
	incRows.Close()
	if err := incRows.Err(); err != nil {
		return nil, err
	}

	// A recovery is stored and its summary is removed by the worker a moment
	// later. Do not let that small gap put a sentence about an outage above a
	// vendor that the official data now calls healthy.
	if v.GeneratedSummary != nil && v.Status == "ok" && v.Degraded == 0 {
		open := false
		for _, i := range v.Incidents {
			if i.ResolvedAt == nil {
				open = true
				break
			}
		}
		if !open {
			v.GeneratedSummary = nil
		}
	}
	return &v, nil
}

func (s *Store) FindVendor(ctx context.Context, nameOrSlug string) (string, error) {
	var slug string
	err := s.pool.QueryRow(ctx, `
		select slug from services
		where active and visibility = 'public' and status <> 'rejected'
		  and (lower(slug) = lower($1) or lower(name) = lower($1))
		order by status desc
		limit 1`, strings.TrimSpace(nameOrSlug)).Scan(&slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read: find vendor %q: %w", nameOrSlug, err)
	}
	return slug, nil
}

type Stats struct {
	Total    int `json:"total"`
	Healthy  int `json:"healthy"`
	Degraded int `json:"degraded"`
	Down     int `json:"down"`
	Unknown  int `json:"unknown"`
}

// ChangeView is one status change anywhere in the catalogue: what moved, from
// where to where, and when. Its id is the event's own, which identifies a feed
// item, and the vendor travels with it since a site-wide feed needs its name.
type ChangeView struct {
	ID           int64     `json:"id"`
	VendorSlug   string    `json:"vendorSlug"`
	VendorName   string    `json:"vendorName"`
	VendorRegion string    `json:"vendorRegion,omitempty"`
	Component    string    `json:"component,omitempty"`
	From         string    `json:"from,omitempty"`
	To           string    `json:"to"`
	ChangedAt    time.Time `json:"changedAt"`
}

// RecentChanges is the newest changes across the catalogue, newest first, for the
// site-wide feed. Only public, unowned vendors count, and only real changes: a
// first sighting has nothing before it, so it is not news anybody was told.
func (s *Store) RecentChanges(ctx context.Context, limit int) ([]ChangeView, error) {
	rows, err := s.pool.Query(ctx, `
		select e.id, v.slug, v.name, coalesce(v.region, ''), coalesce(c.name, ''),
		       coalesce(e.previous_status, ''), e.status, e.changed_at
		from status_events e
		join services v on v.id = e.service_id
		left join components c on c.id = e.component_id
		where v.active and v.status = 'published' and v.owner_id is null
		  and e.previous_status is not null
		  and (e.component_id is null or not coalesce(c.hidden, false))
		order by e.changed_at desc, e.id desc
		limit $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("read: recent changes: %w", err)
	}
	defer rows.Close()

	var out []ChangeView
	for rows.Next() {
		var c ChangeView
		if err := rows.Scan(&c.ID, &c.VendorSlug, &c.VendorName, &c.VendorRegion, &c.Component,
			&c.From, &c.To, &c.ChangedAt); err != nil {
			return nil, fmt.Errorf("read: scan change: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := s.pool.QueryRow(ctx, `
		select count(*),
		       count(*) filter (where coalesce(ss.status, 'unknown') in ('ok', 'maintenance')),
		       count(*) filter (where coalesce(ss.status, 'unknown') in ('degraded', 'partial')),
		       count(*) filter (where coalesce(ss.status, 'unknown') = 'major'),
		       count(*) filter (where coalesce(ss.status, 'unknown') = 'unknown')
		from services s
		left join service_state ss on ss.service_id = s.id
		where s.active and s.status = 'published' and s.visibility = 'public'`).Scan(&st.Total, &st.Healthy, &st.Degraded, &st.Down, &st.Unknown)
	if err != nil {
		return st, fmt.Errorf("read: stats: %w", err)
	}
	return st, nil
}
