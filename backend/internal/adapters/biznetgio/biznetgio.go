// Package biznetgio reads Biznet Gio's own status page. The page is an Alpine
// frontend and the data comes from a JSON API on port 8443, so the overall
// state, the region and group tree, the incidents and the maintenance are read
// from there.
package biznetgio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindBiznetGio = "biznetgio"

const defaultAPIBase = "https://status.biznetgio.com:8443/api/"

// The page names its states in the words the site uses for its own components.
var biznetgioHealth = map[string]adapters.Health{
	"operational":        adapters.HealthOK,
	"performance_issues": adapters.HealthDegraded,
	"partial_outage":     adapters.HealthPartial,
	"major_outage":       adapters.HealthMajor,
	"maintenance":        adapters.HealthMaintenance,
}

// An incident carries the same words as its impact, except that a resolved one
// reports operational, which is not an impact and gets no badge.
var biznetgioImpact = map[string]string{
	"performance_issues": "degraded",
	"partial_outage":     "partial",
	"major_outage":       "major",
	"maintenance":        "maintenance",
}

type BiznetGio struct {
	client *http.Client
}

func NewBiznetGio(client *http.Client) *BiznetGio {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &BiznetGio{client: client}
}

func (b *BiznetGio) Kind() string { return KindBiznetGio }

type biznetgioPage struct {
	Status struct {
		Indicator   string `json:"indicator"`
		Description string `json:"description"`
	} `json:"status"`
	Services  []biznetgioNode     `json:"services"`
	Incidents []biznetgioIncident `json:"incidents"`
	Scheduled []biznetgioMaint    `json:"scheduled_maintenances"`
	Page      biznetgioDetails    `json:"page"`
}

// biznetgioNode is a region, a group or a service. A region and a group carry
// no status of their own; the service leaves do.
type biznetgioNode struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	Type        string          `json:"type"`
	Children    []biznetgioNode `json:"children"`
}

type biznetgioIncident struct {
	ID         int64   `json:"id"`
	Title      string  `json:"title"`
	Status     string  `json:"status"`
	Impact     string  `json:"impact"`
	CreatedAt  string  `json:"created_at"`
	UpdatedAt  string  `json:"updated_at"`
	ResolvedAt string  `json:"resolved_at"`
	IncidentAt string  `json:"incident_datetime"`
	ServiceIDs []int64 `json:"service_ids"`
}

type biznetgioMaint struct {
	ID         int64   `json:"id"`
	Title      string  `json:"title"`
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	ServiceIDs []int64 `json:"service_ids"`
}

type biznetgioDetails struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	TimeZone  string `json:"time_zone"`
	UpdatedAt string `json:"updated_at"`
}

func (b *BiznetGio) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	base := apiBase(t)

	body, status, retryAfter, err := b.get(ctx, base+"status.json")
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var page biznetgioPage
	if err := json.Unmarshal(body, &page); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("biznetgio: decode status: %w", err)
	}
	if len(page.Services) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("biznetgio: %s lists no services", t.URL)
	}

	rep := adapters.Report{
		PageID:          strings.TrimSpace(page.Page.URL),
		FetchedAt:       time.Now().UTC(),
		HTTPStatus:      status,
		Raw:             body,
		SourceUpdatedAt: biznetgioTime(page.Page.UpdatedAt),
	}
	if rep.PageID == "" {
		rep.PageID = t.URL
	}

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	position := 0

	var walk func(nodes []biznetgioNode, path []string)
	walk = func(nodes []biznetgioNode, path []string) {
		for _, n := range nodes {
			name := strings.TrimSpace(n.Name)
			if n.Type == "service" {
				if name == "" {
					continue
				}
				health := biznetgioHealthOf(n.Status)
				statuses = append(statuses, health)
				position++
				if len(include) > 0 && !include[strings.ToLower(name)] {
					continue
				}
				id := strconv.FormatInt(n.ID, 10)
				if n.ID == 0 {
					id = name
				}
				rep.Components = append(rep.Components, adapters.ComponentStatus{
					SourceID: id,
					Name:     name,
					Group:    strings.Join(path, " / "),
					Position: position,
					Status:   health,
				})
				continue
			}
			if name == "" {
				walk(n.Children, path)
				continue
			}
			next := append(append([]string(nil), path...), name)
			walk(n.Children, next)
		}
	}
	walk(page.Services, nil)

	if position == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("biznetgio: %s lists no services", t.URL)
	}

	rep.Global = biznetgioHealthOf(page.Status.Indicator)
	if rep.Global == adapters.HealthUnknown {
		rep.Global = adapters.Worst(statuses...)
	}

	// The history is a separate request; a page that lists only its open
	// incidents still says something, so a failure there is not a failed poll.
	if history, _, _, histErr := b.get(ctx, base+"incidents?days=90"); histErr == nil {
		var incidents []biznetgioIncident
		if err := json.Unmarshal(history, &incidents); err == nil {
			page.Incidents = incidents
		}
	}
	if maintenance, _, _, maintErr := b.get(ctx, base+"maintenance?days=90"); maintErr == nil {
		var items []biznetgioMaint
		if err := json.Unmarshal(maintenance, &items); err == nil {
			page.Scheduled = items
		}
	}

	seen := make(map[string]bool)
	add := func(item adapters.Incident) {
		if item.SourceID == "" || seen[item.SourceID] {
			return
		}
		seen[item.SourceID] = true
		rep.Incidents = append(rep.Incidents, item)
	}
	for _, incident := range page.Incidents {
		add(biznetgioIncidentOf(incident))
	}

	// A maintenance that has already ended is history, not a notice; only the
	// upcoming and the running one are kept.
	now := time.Now().UTC()
	for _, m := range page.Scheduled {
		start := biznetgioTime(m.StartTime)
		end := biznetgioTime(m.EndTime)
		if !end.IsZero() && end.Before(now) {
			continue
		}
		item := adapters.Incident{
			SourceID:  "maintenance-" + strconv.FormatInt(m.ID, 10),
			Name:      strings.TrimSpace(m.Title),
			Status:    "scheduled",
			Impact:    "maintenance",
			StartedAt: start,
		}
		if !start.IsZero() && !start.After(now) {
			item.Status = "in_progress"
		}
		add(item)
	}

	return rep, nil
}

func biznetgioIncidentOf(i biznetgioIncident) adapters.Incident {
	started := biznetgioTime(i.IncidentAt)
	if started.IsZero() {
		started = biznetgioTime(i.CreatedAt)
	}
	item := adapters.Incident{
		SourceID:  strconv.FormatInt(i.ID, 10),
		Name:      strings.TrimSpace(i.Title),
		Status:    strings.ToLower(strings.TrimSpace(i.Status)),
		Impact:    biznetgioImpact[strings.ToLower(strings.TrimSpace(i.Impact))],
		StartedAt: started,
	}
	if ended := biznetgioTime(i.ResolvedAt); !ended.IsZero() {
		item.ResolvedAt = &ended
	}
	if item.Status == "" {
		if item.ResolvedAt != nil {
			item.Status = "resolved"
		} else {
			item.Status = "investigating"
		}
	}
	return item
}

// biznetgioTime reads the timestamps the API writes, which carry an offset and
// fractional seconds.
func biznetgioTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if at, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return at.UTC()
	}
	return time.Time{}
}

func biznetgioHealthOf(state string) adapters.Health {
	if health, ok := biznetgioHealth[strings.ToLower(strings.TrimSpace(state))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// apiBase is the API root, which is on a different port from the page itself.
// A relative endpoint is resolved against the vendor url for a profile that
// only names the path.
func apiBase(t adapters.Target) string {
	base := strings.TrimSpace(t.Endpoint)
	if base == "" {
		base = defaultAPIBase
	}
	if strings.HasPrefix(base, "/") {
		if u, err := url.Parse(t.URL); err == nil {
			u.Path = base
			u.RawQuery = ""
			base = u.String()
		}
	}
	return strings.TrimRight(base, "/") + "/"
}

func (b *BiznetGio) get(ctx context.Context, target string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("biznetgio: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("biznetgio: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("biznetgio: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("biznetgio: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewBiznetGio(nil))
}
