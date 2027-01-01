package store

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"time"
)

type HomeStats struct {
	Total         int        `json:"total"`
	Operational   int        `json:"operational"`
	Degraded      int        `json:"degraded"`
	Major         int        `json:"major"`
	Maintenance   int        `json:"maintenance"`
	Unknown       int        `json:"unknown"`
	ProviderCount int        `json:"providerCount"`
	IssueCount    int        `json:"issueCount"`
	LatestPollAt  *time.Time `json:"latestPollAt,omitempty"`
}

type HomeIncident struct {
	Key                string     `json:"key"`
	VendorSlug         string     `json:"vendorSlug"`
	VendorName         string     `json:"vendorName"`
	VendorRegion       string     `json:"vendorRegion"`
	VendorCategory     string     `json:"vendorCategory"`
	VendorStatus       string     `json:"vendorStatus"`
	Name               string     `json:"name"`
	Status             string     `json:"status"`
	Impact             string     `json:"impact,omitempty"`
	StartedAt          *time.Time `json:"startedAt,omitempty"`
	ResolvedAt         *time.Time `json:"resolvedAt,omitempty"`
	URL                string     `json:"url,omitempty"`
	DegradedComponents int        `json:"degradedComponents"`
}

type Home struct {
	Stats           HomeStats       `json:"stats"`
	Pinned          []VendorSummary `json:"pinned"`
	Issues          []VendorSummary `json:"issues"`
	IssueTotal      int             `json:"issueTotal"`
	Limit           int             `json:"limit"`
	Offset          int             `json:"offset"`
	RecentIncidents []HomeIncident  `json:"recentIncidents"`
}

// Home returns the bounded data the first page needs: aggregate counts, pinned
// rows, one page of services with an issue and the newest incident cards. It
// never carries the whole catalogue or any component lists.
func (s *Store) Home(ctx context.Context, limit, offset int) (*Home, error) {
	if limit <= 0 {
		limit = 12
	}
	if offset < 0 {
		offset = 0
	}
	home := &Home{
		Pinned:          []VendorSummary{},
		Issues:          []VendorSummary{},
		RecentIncidents: []HomeIncident{},
		Limit:           limit,
		Offset:          offset,
	}

	if err := s.pool.QueryRow(ctx, `
		select count(*),
		       count(*) filter (where coalesce(ss.status, 'unknown') = 'ok'),
		       count(*) filter (where coalesce(ss.status, 'unknown') in ('degraded', 'partial')),
		       count(*) filter (where coalesce(ss.status, 'unknown') = 'major'),
		       count(*) filter (where coalesce(ss.status, 'unknown') = 'maintenance'),
		       count(*) filter (where coalesce(ss.status, 'unknown') not in ('ok', 'degraded', 'partial', 'major', 'maintenance')),
		       count(*) filter (where coalesce(ss.status, 'unknown') in ('degraded', 'partial', 'major')),
		       max(s.last_polled_at)
		from services s
		left join service_state ss on ss.service_id = s.id
		where s.active and s.status = 'published' and s.visibility = 'public'`,
	).Scan(
		&home.Stats.Total, &home.Stats.Operational, &home.Stats.Degraded,
		&home.Stats.Major, &home.Stats.Maintenance, &home.Stats.Unknown,
		&home.Stats.IssueCount, &home.Stats.LatestPollAt,
	); err != nil {
		return nil, fmt.Errorf("home: stats: %w", err)
	}

	urlRows, err := s.pool.Query(ctx, `
		select distinct coalesce(s.url, '')
		from services s
		where s.active and s.status = 'published' and s.visibility = 'public'
		  and s.kind <> $1 and coalesce(s.url, '') <> ''`, ServiceKindMonitor)
	if err != nil {
		return nil, fmt.Errorf("home: provider urls: %w", err)
	}
	hosts := map[string]bool{}
	for urlRows.Next() {
		var raw string
		if err := urlRows.Scan(&raw); err != nil {
			urlRows.Close()
			return nil, fmt.Errorf("home: scan provider url: %w", err)
		}
		if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
			hosts[parsed.Host] = true
		}
	}
	urlRows.Close()
	if err := urlRows.Err(); err != nil {
		return nil, fmt.Errorf("home: provider urls: %w", err)
	}
	home.Stats.ProviderCount = len(hosts)

	summaryColumns := `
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
		where s.active and s.status = 'published' and s.visibility = 'public'`

	pinnedRows, err := s.pool.Query(ctx, summaryColumns+`
		  and s.pinned_at is not null
		order by case coalesce(ss.status, 'unknown')
		           when 'major' then 3 when 'partial' then 2 when 'degraded' then 1 else 0 end desc,
		         s.name`, ServiceKindMonitor)
	if err != nil {
		return nil, fmt.Errorf("home: pinned: %w", err)
	}
	home.Pinned, err = scanVendorSummaries(pinnedRows)
	pinnedRows.Close()
	if err != nil {
		return nil, fmt.Errorf("home: scan pinned: %w", err)
	}
	if home.Pinned == nil {
		home.Pinned = []VendorSummary{}
	}

	issueRows, err := s.pool.Query(ctx, summaryColumns+`
		  and coalesce(ss.status, 'unknown') in ('degraded', 'partial', 'major')
		order by case coalesce(ss.status, 'unknown')
		           when 'major' then 3 when 'partial' then 2 when 'degraded' then 1 else 0 end desc,
		         s.name
		limit $2 offset $3`, ServiceKindMonitor, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("home: issues: %w", err)
	}
	home.Issues, err = scanVendorSummaries(issueRows)
	issueRows.Close()
	if err != nil {
		return nil, fmt.Errorf("home: scan issues: %w", err)
	}
	if home.Issues == nil {
		home.Issues = []VendorSummary{}
	}
	home.IssueTotal = home.Stats.IssueCount

	incRows, err := s.pool.Query(ctx, `
		select s.slug, s.name, coalesce(s.region, ''), coalesce(s.category, ''),
		       coalesce(ss.status, 'unknown'), i.source_id, i.name, i.status,
		       coalesce(i.impact, ''), i.started_at, i.resolved_at, coalesce(i.url, ''),
		       coalesce(agg.affected, 0)
		from incidents i
		join services s on s.id = i.service_id
		left join service_state ss on ss.service_id = s.id
		left join lateral (
			select count(*) as affected
			from components c
			join component_state cs on cs.component_id = c.id
			where c.service_id = s.id and c.active and not c.hidden
			  and cs.status in ('degraded', 'partial', 'major')
		) agg on true
		where s.active and s.status = 'published' and s.visibility = 'public'
		  and i.started_at is not null
		order by (i.resolved_at is null) desc, coalesce(i.resolved_at, i.started_at) desc
		limit 80`)
	if err != nil {
		return nil, fmt.Errorf("home: incidents: %w", err)
	}
	var raw []HomeIncident
	for incRows.Next() {
		var row HomeIncident
		var sourceID string
		if err := incRows.Scan(
			&row.VendorSlug, &row.VendorName, &row.VendorRegion, &row.VendorCategory,
			&row.VendorStatus, &sourceID, &row.Name, &row.Status,
			&row.Impact, &row.StartedAt, &row.ResolvedAt, &row.URL,
			&row.DegradedComponents,
		); err != nil {
			incRows.Close()
			return nil, fmt.Errorf("home: scan incident: %w", err)
		}
		row.Key = row.VendorSlug + "-" + sourceID
		raw = append(raw, row)
	}
	incRows.Close()
	if err := incRows.Err(); err != nil {
		return nil, fmt.Errorf("home: incidents: %w", err)
	}
	home.RecentIncidents = pickRecentIncidents(raw, 6)
	return home, nil
}

func pickRecentIncidents(rows []HomeIncident, limit int) []HomeIncident {
	byVendor := map[string][]HomeIncident{}
	order := []string{}
	for _, row := range rows {
		if _, seen := byVendor[row.VendorSlug]; !seen {
			order = append(order, row.VendorSlug)
		}
		byVendor[row.VendorSlug] = append(byVendor[row.VendorSlug], row)
	}
	timeOf := func(inc HomeIncident) time.Time {
		if inc.ResolvedAt != nil {
			return *inc.ResolvedAt
		}
		if inc.StartedAt != nil {
			return *inc.StartedAt
		}
		return time.Time{}
	}
	picked := []HomeIncident{}
	for _, slug := range order {
		list := byVendor[slug]
		var open, resolved []HomeIncident
		for _, row := range list {
			if row.ResolvedAt == nil {
				open = append(open, row)
			} else {
				resolved = append(resolved, row)
			}
		}
		sort.Slice(open, func(a, b int) bool { return timeOf(open[a]).After(timeOf(open[b])) })
		sort.Slice(resolved, func(a, b int) bool { return timeOf(resolved[a]).After(timeOf(resolved[b])) })
		if len(open) > 2 {
			open = open[:2]
		}
		if len(resolved) > 1 {
			resolved = resolved[:1]
		}
		picked = append(picked, open...)
		picked = append(picked, resolved...)
	}
	sort.SliceStable(picked, func(a, b int) bool {
		aResolved := picked[a].ResolvedAt != nil
		bResolved := picked[b].ResolvedAt != nil
		if aResolved != bResolved {
			return !aResolved
		}
		return timeOf(picked[a]).After(timeOf(picked[b]))
	})
	if len(picked) > limit {
		picked = picked[:limit]
	}
	if picked == nil {
		return []HomeIncident{}
	}
	return picked
}
