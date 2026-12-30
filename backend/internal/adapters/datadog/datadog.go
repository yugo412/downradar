// Package datadog reads Datadog's regional status pages. Each region runs the
// same static status page app over a single config.json document: components,
// degradations (called incidents in the document) and maintenances. The old
// Statuspage API path answers HTTP 403, so the config document is the source.
// One service is one regional site, named by its URL.
package datadog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindDatadog = "datadog"

const (
	defaultEndpoint = "/config.json"
	bodyLimit       = 16 << 20
	// The document carries the whole history back to 2014. Only notices that are
	// still open, or that ended within this window, are reported.
	recentWindow = 30 * 24 * time.Hour
)

// Datadog uses the Statuspage-style component words, with the operational
// component as ok and maintenance as its own healthy state.
var datadogHealth = map[string]adapters.Health{
	"operational":          adapters.HealthOK,
	"degraded":             adapters.HealthDegraded,
	"degraded_performance": adapters.HealthDegraded,
	"partial_outage":       adapters.HealthPartial,
	"major_outage":         adapters.HealthMajor,
	"maintenance":          adapters.HealthMaintenance,
	"under_maintenance":    adapters.HealthMaintenance,
}

// The impact shown beside an incident is the worst state its affected
// components reached, written in the words the rest of the site uses.
var datadogImpact = map[adapters.Health]string{
	adapters.HealthMajor:       "major",
	adapters.HealthPartial:     "partial",
	adapters.HealthDegraded:    "degraded",
	adapters.HealthMaintenance: "maintenance",
}

type Datadog struct {
	client *http.Client
	now    func() time.Time
}

func NewDatadog(client *http.Client) *Datadog {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Datadog{client: client, now: time.Now}
}

func (d *Datadog) Kind() string { return KindDatadog }

type datadogComponent struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Position   int                `json:"position"`
	Status     string             `json:"status"`
	Type       string             `json:"type"`
	Components []datadogComponent `json:"components"`
}

type datadogComponentRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type datadogTimelineEntry struct {
	ComponentsAffected []datadogComponentRef `json:"componentsAffected"`
	CreatedAt          string                `json:"createdAt"`
	StartedAt          string                `json:"startedAt"`
	LastModifiedAt     string                `json:"lastModifiedAt"`
	Description        string                `json:"description"`
	ID                 string                `json:"id"`
	Status             string                `json:"status"`
	DeletedAt          string                `json:"deletedAt"`
}

type datadogNotice struct {
	ID                 string                 `json:"id"`
	Title              string                 `json:"title"`
	Description        string                 `json:"description"`
	CurrentStatus      string                 `json:"currentStatus"`
	Resolved           bool                   `json:"resolved"`
	PublishedDate      string                 `json:"publishedDate"`
	ResolvedDate       string                 `json:"resolvedDate"`
	LastModifiedAt     string                 `json:"lastModifiedAt"`
	ComponentsAffected []datadogComponentRef  `json:"componentsAffected"`
	Timeline           []datadogTimelineEntry `json:"timeline"`
}

type datadogMaintenance struct {
	ID                    string                 `json:"id"`
	Title                 string                 `json:"title"`
	CurrentStatus         string                 `json:"currentStatus"`
	PublishedDate         string                 `json:"publishedDate"`
	StartDate             string                 `json:"startDate"`
	CompletedDate         string                 `json:"completedDate"`
	LastModifiedAt        string                 `json:"lastModifiedAt"`
	ScheduledDescription  string                 `json:"scheduledDescription"`
	InProgressDescription string                 `json:"inProgressDescription"`
	CompletedDescription  string                 `json:"completedDescription"`
	ComponentsAffected    []datadogComponentRef  `json:"componentsAffected"`
	Timeline              []datadogTimelineEntry `json:"timeline"`
}

type datadogConfig struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	DomainPrefix string               `json:"domainPrefix"`
	CustomDomain string               `json:"customDomain"`
	Components   []datadogComponent   `json:"components"`
	Incidents    []datadogNotice      `json:"incidents"`
	Degradations []datadogNotice      `json:"degradations"`
	Maintenances []datadogMaintenance `json:"maintenances"`
}

func (d *Datadog) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	endpoint := t.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	pageURL := strings.TrimRight(t.URL, "/") + "/" + strings.TrimLeft(endpoint, "/")

	body, status, retryAfter, err := d.get(ctx, pageURL)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var cfg datadogConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("datadog: decode %s: %w", pageURL, err)
	}
	if cfg.ID == "" {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("datadog: %s is not a Datadog status page (missing id)", pageURL)
	}
	components := flattenComponents(cfg.Components)
	if len(components) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("datadog: %s lists no components", pageURL)
	}

	now := d.now().UTC()
	base := strings.TrimRight(strings.TrimSpace(t.URL), "/")
	rep := adapters.Report{
		PageID:            cfg.ID,
		FetchedAt:         now,
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}

	notices := mergeNotices(cfg.Incidents, cfg.Degradations)
	activeNotices := activeIncidents(notices)

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	for i, component := range components {
		if component.id == "" {
			continue
		}
		name := strings.TrimSpace(component.name)
		if name == "" {
			name = component.id
		}
		health := healthOf(component.status)
		statuses = append(statuses, health)
		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: component.id,
			Name:     name,
			Group:    component.group,
			Position: i + 1,
			Status:   health,
		})
	}

	global := adapters.Worst(statuses...)
	if len(activeNotices) > 0 {
		noticeHealth := adapters.HealthOK
		for _, notice := range activeNotices {
			refs := notice.ComponentsAffected
			if len(refs) == 0 {
				if latest, ok := latestTimeline(notice.Timeline); ok {
					refs = latest.ComponentsAffected
				}
			}
			noticeHealth = adapters.Worst(noticeHealth, affectedHealth(refs))
		}
		global = adapters.Worst(global, noticeHealth)
	}
	if hasActiveMaintenance(cfg.Maintenances) {
		global = adapters.Worst(global, adapters.HealthMaintenance)
	}
	rep.Global = global

	cutoff := now.Add(-recentWindow)
	for _, notice := range notices {
		item, ok := incidentOf(notice, base)
		if !ok {
			continue
		}
		if item.ResolvedAt != nil && item.ResolvedAt.Before(cutoff) && item.StartedAt.Before(cutoff) {
			continue
		}
		rep.Incidents = append(rep.Incidents, item)
	}
	for _, maintenance := range cfg.Maintenances {
		item, ok := maintenanceOf(maintenance, base)
		if !ok {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(maintenance.CurrentStatus))
		if status != "scheduled" && status != "in_progress" {
			if item.ResolvedAt != nil && item.ResolvedAt.Before(cutoff) && item.StartedAt.Before(cutoff) {
				continue
			}
		}
		rep.Incidents = append(rep.Incidents, item)
	}

	sort.SliceStable(rep.Incidents, func(i, j int) bool {
		a, b := rep.Incidents[i], rep.Incidents[j]
		if a.StartedAt.Equal(b.StartedAt) {
			return a.SourceID < b.SourceID
		}
		return a.StartedAt.After(b.StartedAt)
	})

	return rep, nil
}

func (d *Datadog) get(ctx context.Context, pageURL string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("datadog: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("datadog: request %s: %w", pageURL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("datadog: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("datadog: %s returned HTTP %d", pageURL, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

type flatComponent struct {
	id     string
	name   string
	group  string
	status string
	pos    int
}

func flattenComponents(items []datadogComponent) []flatComponent {
	sorted := append([]datadogComponent(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Position == sorted[j].Position {
			return sorted[i].Name < sorted[j].Name
		}
		return sorted[i].Position < sorted[j].Position
	})

	var out []flatComponent
	var walk func([]datadogComponent, string)
	walk = func(list []datadogComponent, group string) {
		for _, c := range list {
			if len(c.Components) > 0 {
				children := append([]datadogComponent(nil), c.Components...)
				sort.SliceStable(children, func(i, j int) bool {
					if children[i].Position == children[j].Position {
						return children[i].Name < children[j].Name
					}
					return children[i].Position < children[j].Position
				})
				walk(children, strings.TrimSpace(c.Name))
				continue
			}
			out = append(out, flatComponent{
				id:     strings.TrimSpace(c.ID),
				name:   c.Name,
				group:  group,
				status: c.Status,
				pos:    c.Position,
			})
		}
	}
	walk(sorted, "")
	return out
}

func mergeNotices(primary, secondary []datadogNotice) []datadogNotice {
	seen := make(map[string]bool, len(primary)+len(secondary))
	out := make([]datadogNotice, 0, len(primary)+len(secondary))
	for _, list := range [][]datadogNotice{primary, secondary} {
		for _, notice := range list {
			id := strings.TrimSpace(notice.ID)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, notice)
		}
	}
	return out
}

func activeIncidents(notices []datadogNotice) []datadogNotice {
	var out []datadogNotice
	for _, notice := range notices {
		status := strings.ToLower(strings.TrimSpace(notice.CurrentStatus))
		if notice.Resolved || status == "resolved" || status == "completed" || status == "canceled" || status == "cancelled" {
			continue
		}
		out = append(out, notice)
	}
	return out
}

func hasActiveMaintenance(items []datadogMaintenance) bool {
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.CurrentStatus), "in_progress") {
			return true
		}
	}
	return false
}

func latestTimeline(entries []datadogTimelineEntry) (datadogTimelineEntry, bool) {
	var latest datadogTimelineEntry
	var latestAt time.Time
	found := false
	for _, entry := range entries {
		if strings.TrimSpace(entry.DeletedAt) != "" {
			continue
		}
		at := firstTime(entry.StartedAt, entry.CreatedAt, entry.LastModifiedAt)
		if !found || at.After(latestAt) {
			latest = entry
			latestAt = at
			found = true
		}
	}
	return latest, found
}

func latestTimelineTime(entries []datadogTimelineEntry) time.Time {
	var latest time.Time
	for _, entry := range entries {
		if strings.TrimSpace(entry.DeletedAt) != "" {
			continue
		}
		if at := firstTime(entry.LastModifiedAt, entry.StartedAt, entry.CreatedAt); at.After(latest) {
			latest = at
		}
	}
	return latest
}

func earliestTimelineTime(entries []datadogTimelineEntry) time.Time {
	var earliest time.Time
	for _, entry := range entries {
		if strings.TrimSpace(entry.DeletedAt) != "" {
			continue
		}
		at := firstTime(entry.StartedAt, entry.CreatedAt)
		if at.IsZero() {
			continue
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	return earliest
}

func resolvedTimelineTime(entries []datadogTimelineEntry) time.Time {
	var resolved time.Time
	for _, entry := range entries {
		if strings.TrimSpace(entry.DeletedAt) != "" || !strings.EqualFold(strings.TrimSpace(entry.Status), "resolved") {
			continue
		}
		at := firstTime(entry.StartedAt, entry.CreatedAt, entry.LastModifiedAt)
		if at.After(resolved) {
			resolved = at
		}
	}
	return resolved
}

func incidentOf(notice datadogNotice, base string) (adapters.Incident, bool) {
	id := strings.TrimSpace(notice.ID)
	if id == "" {
		return adapters.Incident{}, false
	}

	status := strings.ToLower(strings.TrimSpace(notice.CurrentStatus))
	resolved := notice.Resolved || status == "resolved" || status == "completed" || status == "canceled" || status == "cancelled"
	if status == "" {
		if resolved {
			status = "resolved"
		} else {
			status = "investigating"
		}
	}

	started := firstTime(notice.PublishedDate)
	if started.IsZero() {
		started = earliestTimelineTime(notice.Timeline)
	}

	var resolvedAt *time.Time
	if resolved {
		at := firstTime(notice.ResolvedDate)
		if at.IsZero() {
			at = resolvedTimelineTime(notice.Timeline)
		}
		if at.IsZero() {
			at = firstTime(notice.LastModifiedAt)
		}
		if at.IsZero() {
			at = started
		}
		if !at.IsZero() {
			resolvedAt = &at
		}
	}

	name := strings.TrimSpace(notice.Title)
	if name == "" {
		name = strings.TrimSpace(notice.Description)
	}
	if name == "" {
		name = "Datadog incident"
	}

	return adapters.Incident{
		SourceID:   id,
		Name:       name,
		Status:     status,
		Impact:     noticeImpact(notice),
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        base + "/" + id,
	}, true
}

func maintenanceOf(item datadogMaintenance, base string) (adapters.Incident, bool) {
	id := strings.TrimSpace(item.ID)
	if id == "" {
		return adapters.Incident{}, false
	}

	status := strings.ToLower(strings.TrimSpace(item.CurrentStatus))
	if status == "" {
		if latest, ok := latestTimeline(item.Timeline); ok {
			status = strings.ToLower(strings.TrimSpace(latest.Status))
		}
	}
	if status == "" {
		status = "scheduled"
	}
	resolved := status == "completed" || status == "canceled" || status == "cancelled"

	started := firstTime(item.StartDate, item.PublishedDate)
	if started.IsZero() {
		started = earliestTimelineTime(item.Timeline)
	}

	var resolvedAt *time.Time
	if resolved {
		at := firstTime(item.CompletedDate)
		if at.IsZero() {
			at = latestTimelineTime(item.Timeline)
		}
		if at.IsZero() {
			at = firstTime(item.LastModifiedAt)
		}
		if at.IsZero() {
			at = started
		}
		if !at.IsZero() {
			resolvedAt = &at
		}
	}

	name := strings.TrimSpace(item.Title)
	if name == "" {
		switch status {
		case "scheduled":
			name = strings.TrimSpace(item.ScheduledDescription)
		case "in_progress":
			name = strings.TrimSpace(item.InProgressDescription)
		case "completed", "canceled", "cancelled":
			name = strings.TrimSpace(item.CompletedDescription)
		}
	}
	if name == "" {
		if latest, ok := latestTimeline(item.Timeline); ok {
			name = strings.TrimSpace(latest.Description)
		}
	}
	if name == "" {
		name = "Datadog maintenance"
	}

	return adapters.Incident{
		SourceID:   id,
		Name:       name,
		Status:     status,
		Impact:     "maintenance",
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        base + "/maintenances/" + id,
	}, true
}

func noticeImpact(notice datadogNotice) string {
	worst := adapters.HealthOK
	for _, ref := range notice.ComponentsAffected {
		worst = adapters.Worst(worst, healthOf(ref.Status))
	}
	for _, entry := range notice.Timeline {
		if strings.TrimSpace(entry.DeletedAt) != "" {
			continue
		}
		for _, ref := range entry.ComponentsAffected {
			worst = adapters.Worst(worst, healthOf(ref.Status))
		}
	}
	if impact, ok := datadogImpact[worst]; ok {
		return impact
	}
	return ""
}

func affectedHealth(refs []datadogComponentRef) adapters.Health {
	worst := adapters.HealthOK
	for _, ref := range refs {
		worst = adapters.Worst(worst, healthOf(ref.Status))
	}
	return worst
}

func healthOf(raw string) adapters.Health {
	if health, ok := datadogHealth[strings.ToLower(strings.TrimSpace(raw))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func firstTime(values ...string) time.Time {
	for _, value := range values {
		if at := parseTime(value); !at.IsZero() {
			return at
		}
	}
	return time.Time{}
}

func parseTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return at.UTC()
}

func init() {
	adapters.Register(NewDatadog(nil))
}
