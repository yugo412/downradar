package store

import (
	"context"
	"fmt"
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
	ServiceID          int64      `json:"-"`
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

	if err := s.pool.QueryRow(ctx, `
		select count(distinct nullif(split_part(split_part(s.url, '://', 2), '/', 1), ''))
		from services s
		where s.active and s.status = 'published' and s.visibility = 'public'
		  and s.kind <> $1 and coalesce(s.url, '') <> ''`, ServiceKindMonitor,
	).Scan(&home.Stats.ProviderCount); err != nil {
		return nil, fmt.Errorf("home: provider count: %w", err)
	}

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

	issueRows, err := s.pool.Query(ctx, `
		with page as (
			select s.id, s.slug, s.name, coalesce(s.url, '') as url, coalesce(s.category, '') as category,
			       coalesce(s.region, '') as region, coalesce(s.logo_url, '') as logo_url,
			       s.aliases, s.kind, s.poll_interval_seconds, s.owner_id, s.group_id,
			       s.pinned_at, s.last_polled_at,
			       coalesce(ss.status, 'unknown') as status, ss.changed_at,
			       coalesce(ss.status_source, 'vendor') as status_source,
			       coalesce(ss.reported_status, '') as reported_status,
			       coalesce(ss.derived_status, '') as derived_status,
			       ss.source_updated_at
			from services s
			left join service_state ss on ss.service_id = s.id
			where s.active and s.status = 'published' and s.visibility = 'public'
			  and coalesce(ss.status, 'unknown') in ('degraded', 'partial', 'major')
			order by case coalesce(ss.status, 'unknown')
			           when 'major' then 3 when 'partial' then 2 when 'degraded' then 1 else 0 end desc,
			         s.name
			limit $2 offset $3
		)
		select p.slug, p.name, p.url, p.category, p.region, p.logo_url,
		       p.status, p.changed_at, p.last_polled_at,
		       coalesce(agg.total, 0), coalesce(agg.degraded, 0),
		       p.pinned_at is not null,
		       p.kind,
		       case when p.kind = $1 then coalesce(u.name, '') else '' end,
		       case when p.kind = $1 then p.poll_interval_seconds else 0 end,
		       p.aliases,
		       coalesce(g.slug, ''), coalesce(g.name, ''),
		       p.status_source, p.reported_status, p.derived_status, p.source_updated_at,
		       coalesce(agg.affected, 0), coalesce(agg.groups, '{}'), agg.latest_change
		from page p
		left join users u on u.id = p.owner_id
		left join service_groups g on g.id = p.group_id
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
			where c.service_id = p.id and c.active and not c.hidden
		) agg on true
		order by case p.status
		           when 'major' then 3 when 'partial' then 2 when 'degraded' then 1 else 0 end desc,
		         p.name`, ServiceKindMonitor, limit, offset)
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

	baseIncidentQuery := `
		select i.id, s.id, s.slug, s.name, coalesce(s.region, ''), coalesce(s.category, ''),
		       coalesce(ss.status, 'unknown'), i.source_id, i.name, i.status,
		       coalesce(i.impact, ''), i.started_at, i.resolved_at, coalesce(i.url, '')
		from incidents i
		join services s on s.id = i.service_id
		left join service_state ss on ss.service_id = s.id
		where s.active and s.status = 'published' and s.visibility = 'public'
		  and i.started_at is not null`
	loadIncidents := func(where, order string, limit int) ([]HomeIncident, error) {
		rows, err := s.pool.Query(ctx, baseIncidentQuery+" and "+where+" order by "+order+" limit $1", limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []HomeIncident
		for rows.Next() {
			var row HomeIncident
			var incidentID int64
			var sourceID string
			if err := rows.Scan(
				&incidentID, &row.ServiceID, &row.VendorSlug, &row.VendorName,
				&row.VendorRegion, &row.VendorCategory, &row.VendorStatus,
				&sourceID, &row.Name, &row.Status, &row.Impact,
				&row.StartedAt, &row.ResolvedAt, &row.URL,
			); err != nil {
				return nil, err
			}
			row.Key = row.VendorSlug + "-" + sourceID
			out = append(out, row)
		}
		return out, rows.Err()
	}
	openRows, err := loadIncidents("i.resolved_at is null", "i.started_at desc", 80)
	if err != nil {
		return nil, fmt.Errorf("home: open incidents: %w", err)
	}
	resolvedRows, err := loadIncidents("i.resolved_at is not null", "i.resolved_at desc", 80)
	if err != nil {
		return nil, fmt.Errorf("home: resolved incidents: %w", err)
	}
	raw := append(openRows, resolvedRows...)
	picked := pickRecentIncidents(raw, 6)
	ids := make([]int64, 0, len(picked))
	seen := map[int64]bool{}
	for _, row := range picked {
		if !seen[row.ServiceID] {
			seen[row.ServiceID] = true
			ids = append(ids, row.ServiceID)
		}
	}
	affected := map[int64]int{}
	if len(ids) > 0 {
		affRows, err := s.pool.Query(ctx, `
			select c.service_id, count(*)
			from components c
			join component_state cs on cs.component_id = c.id
			where c.service_id = any($1::bigint[])
			  and c.active and not c.hidden
			  and cs.status in ('degraded', 'partial', 'major')
			group by c.service_id`, ids)
		if err != nil {
			return nil, fmt.Errorf("home: incident affected counts: %w", err)
		}
		for affRows.Next() {
			var id int64
			var count int
			if err := affRows.Scan(&id, &count); err != nil {
				affRows.Close()
				return nil, fmt.Errorf("home: scan incident affected count: %w", err)
			}
			affected[id] = count
		}
		affRows.Close()
		if err := affRows.Err(); err != nil {
			return nil, fmt.Errorf("home: incident affected counts: %w", err)
		}
	}
	for i := range picked {
		picked[i].DegradedComponents = affected[picked[i].ServiceID]
	}
	home.RecentIncidents = picked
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
