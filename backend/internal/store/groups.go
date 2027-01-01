package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrGroupNameTaken is a group name another group already answers to. The name
// is what the edit form autocompletes on, so it is refused rather than numbered.
var ErrGroupNameTaken = errors.New("store: group name taken")

// Group is one holding: a product name, its url and logo, and the services that
// belong to it. ServiceCount is what the management list draws; the detail page
// counts the rows it received.
type Group struct {
	ID           int64     `json:"id"`
	Slug         string    `json:"slug"`
	Name         string    `json:"name"`
	URL          string    `json:"url,omitempty"`
	LogoURL      string    `json:"logoUrl,omitempty"`
	ServiceCount int       `json:"serviceCount"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// GroupDetail carries the group and the services a visitor may see in it.
type GroupDetail struct {
	Group
	Services []VendorSummary `json:"services"`
}

// GroupLink is the small piece a service page needs to say which group it is in
// and where that group lives.
type GroupLink struct {
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	LogoURL string `json:"logoUrl,omitempty"`
}

const groupColumns = `
	g.id, g.slug, g.name, coalesce(g.url, ''), coalesce(g.logo_url, ''),
	(select count(*)
	 from services s
	 where s.group_id = g.id and s.kind = 'status_page'
	   and s.active and s.status = 'published' and s.visibility = 'public'),
	g.created_at, g.updated_at`

// ListGroups returns every group for the management list, by name.
func (s *Store) ListGroups(ctx context.Context) ([]Group, error) {
	rows, err := s.pool.Query(ctx, `
		select `+groupColumns+`
		from service_groups g
		order by g.name`)
	if err != nil {
		return nil, fmt.Errorf("groups: list: %w", err)
	}
	defer rows.Close()

	out := []Group{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Slug, &g.Name, &g.URL, &g.LogoURL,
			&g.ServiceCount, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, fmt.Errorf("groups: scan: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GetGroup reads a group and the services in it that are on the site: active,
// published, and in the catalogue. A removed or private row keeps its group
// when it comes back, but is not shown here.
func (s *Store) GetGroup(ctx context.Context, slug string) (*GroupDetail, error) {
	var g GroupDetail
	err := s.pool.QueryRow(ctx, `
		select `+groupColumns+`
		from service_groups g
		where g.slug = $1`, slug,
	).Scan(&g.ID, &g.Slug, &g.Name, &g.URL, &g.LogoURL,
		&g.ServiceCount, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("groups: get %s: %w", slug, err)
	}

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
		       g.slug,
		       g.name,
		       coalesce(ss.status_source, 'vendor'),
		       coalesce(ss.reported_status, ''),
		       coalesce(ss.derived_status, ''),
		       ss.source_updated_at,
		       coalesce(agg.affected, 0),
		       coalesce(agg.groups, '{}'),
		       agg.latest_change
		from services s
		join service_groups g on g.id = s.group_id
		left join users u on u.id = s.owner_id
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
		where g.slug = $1
		  and s.kind = $3
		  and s.active and s.status = 'published' and s.visibility = 'public'
		order by s.name`, slug, ServiceKindMonitor, ServiceKindStatusPage)
	if err != nil {
		return nil, fmt.Errorf("groups: services %s: %w", slug, err)
	}
	defer rows.Close()

	g.Services, err = scanVendorSummaries(rows)
	if err != nil {
		return nil, fmt.Errorf("groups: scan services %s: %w", slug, err)
	}
	if g.Services == nil {
		g.Services = []VendorSummary{}
	}
	return &g, nil
}

type NewGroup struct {
	Name    string
	URL     string
	LogoURL string
}

// CreateGroup adds a group and returns the address it answers to. The slug is
// made from the name; a name two groups already use is refused.
func (s *Store) CreateGroup(ctx context.Context, in NewGroup) (string, error) {
	slug, err := s.uniqueGroupSlug(ctx, Slugify(in.Name))
	if err != nil {
		return "", err
	}

	if _, err := s.pool.Exec(ctx, `
		insert into service_groups (slug, name, url, logo_url)
		values ($1, $2, nullif($3, ''), nullif($4, ''))`,
		slug, in.Name, in.URL, in.LogoURL,
	); err != nil {
		if isUniqueViolation(err) {
			return "", ErrGroupNameTaken
		}
		return "", fmt.Errorf("groups: create %s: %w", slug, err)
	}
	return slug, nil
}

// GroupPatch carries only the fields to change. A nil field is left alone; an
// empty string clears a nullable column. The slug never changes, so links from
// a service page keep working after a rename.
type GroupPatch struct {
	Name    *string
	URL     *string
	LogoURL *string
}

func (p GroupPatch) Empty() bool {
	return p.Name == nil && p.URL == nil && p.LogoURL == nil
}

func (s *Store) UpdateGroup(ctx context.Context, slug string, p GroupPatch) error {
	tag, err := s.pool.Exec(ctx, `
		update service_groups set
			name     = coalesce($2::text, name),
			url      = case when $3::text is null then url else nullif($3::text, '') end,
			logo_url = case when $4::text is null then logo_url else nullif($4::text, '') end,
			updated_at = now()
		where slug = $1`,
		slug, p.Name, p.URL, p.LogoURL)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrGroupNameTaken
		}
		return fmt.Errorf("groups: update %s: %w", slug, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteGroup removes the group for good. The foreign key leaves its services
// in place, ungrouped.
func (s *Store) DeleteGroup(ctx context.Context, slug string) error {
	tag, err := s.pool.Exec(ctx, `delete from service_groups where slug = $1`, slug)
	if err != nil {
		return fmt.Errorf("groups: delete %s: %w", slug, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GroupExists answers whether a service may point at this group, before the
// update runs into the foreign key.
func (s *Store) GroupExists(ctx context.Context, id int64) (bool, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx,
		`select exists (select 1 from service_groups where id = $1)`, id,
	).Scan(&exists); err != nil {
		return false, fmt.Errorf("groups: check %d: %w", id, err)
	}
	return exists, nil
}

// uniqueGroupSlug is uniqueSlug for groups: "new" is left free for the page that
// adds one, and the loop ends with a numbered address rather than failing.
func (s *Store) uniqueGroupSlug(ctx context.Context, base string) (string, error) {
	if base == "" {
		base = "group"
	}
	for i := 1; i <= 50; i++ {
		candidate := base
		if i > 1 {
			candidate = fmt.Sprintf("%s-%d", base, i)
		}
		if candidate == "new" {
			continue
		}

		var exists bool
		if err := s.pool.QueryRow(ctx,
			`select exists (select 1 from service_groups where slug = $1)`, candidate,
		).Scan(&exists); err != nil {
			return "", fmt.Errorf("groups: slug check %s: %w", candidate, err)
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("groups: no free slug for %q", base)
}
