// Package aclclouds reads ACLClouds' own status page from the public JSON
// document behind it. The document carries the overall state, groups of
// top-level components and the current and resolved incidents the page shows.
package aclclouds

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindACLClouds = "aclclouds"

const (
	defaultEndpoint = "/api/public/status"
	bodyLimit       = 8 << 20
	pageID          = "aclclouds.com"
)

var healthByStatus = map[string]adapters.Health{
	"operational":    adapters.HealthOK,
	"ok":             adapters.HealthOK,
	"degraded":       adapters.HealthDegraded,
	"partial_outage": adapters.HealthPartial,
	"partial":        adapters.HealthPartial,
	"major_outage":   adapters.HealthMajor,
	"outage":         adapters.HealthMajor,
	"major":          adapters.HealthMajor,
	"maintenance":    adapters.HealthMaintenance,
	"unknown":        adapters.HealthUnknown,
}

var impactByStatus = map[string]string{
	"degraded":       "degraded",
	"partial_outage": "partial",
	"partial":        "partial",
	"major_outage":   "major",
	"outage":         "major",
	"major":          "major",
	"maintenance":    "maintenance",
}

type ACLClouds struct {
	client *http.Client
}

func NewACLClouds(client *http.Client) *ACLClouds {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &ACLClouds{client: client}
}

func init() {
	adapters.Register(NewACLClouds(nil))
}

func (a *ACLClouds) Kind() string { return KindACLClouds }

type aclcloudsPayload struct {
	Overall      string              `json:"overall"`
	UpdatedAt    string              `json:"updated_at"`
	Groups       []aclcloudsGroup    `json:"groups"`
	Incidents    aclcloudsIncidents  `json:"incidents"`
	Maintenances []aclcloudsMaintRow `json:"maintenances"`
}

type aclcloudsGroup struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	Components []aclcloudsComponent `json:"components"`
}

type aclcloudsComponent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type aclcloudsIncidents struct {
	Current  []aclcloudsIncident `json:"current"`
	Resolved []aclcloudsIncident `json:"resolved"`
}

type aclcloudsIncident struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	StartedAt  string `json:"started_at"`
	ResolvedAt string `json:"resolved_at"`
}

type aclcloudsMaintRow struct {
	ID           string                          `json:"id"`
	Title        string                          `json:"title"`
	Message      string                          `json:"message"`
	Status       string                          `json:"status"`
	InProgress   bool                            `json:"in_progress"`
	StartsAt     string                          `json:"starts_at"`
	StartedAt    string                          `json:"started_at"`
	ResolvedAt   string                          `json:"resolved_at"`
	Translations map[string]aclcloudsTranslation `json:"translations"`
}

type aclcloudsTranslation struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

func (a *ACLClouds) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	page, endpoint, err := endpoints(t)
	if err != nil {
		return adapters.Report{}, err
	}

	body, status, retryAfter, err := a.get(ctx, endpoint)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var payload aclcloudsPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("aclclouds: decode %s: %w", endpoint, err)
	}

	include := adapters.LowerSet(t.Include)
	position := 0
	statuses := make([]adapters.Health, 0)
	rep := adapters.Report{
		PageID:            pageID,
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}
	if updated, err := time.Parse(time.RFC3339, strings.TrimSpace(payload.UpdatedAt)); err == nil {
		rep.SourceUpdatedAt = updated.UTC()
	}

	for _, group := range payload.Groups {
		groupName := strings.TrimSpace(group.Name)
		if groupName == "" {
			groupName = strings.TrimSpace(group.ID)
		}
		for _, component := range group.Components {
			id := strings.TrimSpace(component.ID)
			if id == "" {
				continue
			}
			position++
			name := strings.TrimSpace(component.Name)
			if name == "" {
				name = id
			}
			health := healthOf(component.Status)
			statuses = append(statuses, health)
			if len(include) > 0 &&
				!include[strings.ToLower(name)] && !include[strings.ToLower(id)] {
				continue
			}
			rep.Components = append(rep.Components, adapters.ComponentStatus{
				SourceID: id,
				Name:     name,
				Group:    groupName,
				Position: position,
				Status:   health,
			})
		}
	}
	if len(statuses) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("aclclouds: %s lists no components", endpoint)
	}

	if health, ok := healthByStatus[strings.ToLower(strings.TrimSpace(payload.Overall))]; ok {
		rep.Global = health
	} else {
		rep.Global = adapters.Worst(statuses...)
	}

	for _, item := range append(payload.Incidents.Current, payload.Incidents.Resolved...) {
		if incident, ok := incidentOf(item, page); ok {
			rep.Incidents = append(rep.Incidents, incident)
		}
	}
	for _, item := range payload.Maintenances {
		if incident, ok := maintenanceOf(item, page); ok {
			rep.Incidents = append(rep.Incidents, incident)
		}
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

func healthOf(raw string) adapters.Health {
	if health, ok := healthByStatus[strings.ToLower(strings.TrimSpace(raw))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func incidentOf(item aclcloudsIncident, page string) (adapters.Incident, bool) {
	id := strings.TrimSpace(item.ID)
	if id == "" {
		return adapters.Incident{}, false
	}

	status := strings.ToLower(strings.TrimSpace(item.Status))
	resolvedAt, hasResolved := parseOptionalTime(item.ResolvedAt)
	resolved := hasResolved || status == "resolved" || status == "completed" || status == "cancelled" || status == "canceled"
	if resolved {
		status = "resolved"
	}
	if status == "" {
		status = "investigating"
	}

	name := strings.TrimSpace(item.Title)
	if name == "" {
		name = "ACLClouds incident"
	}

	return adapters.Incident{
		SourceID:   id,
		Name:       name,
		Status:     status,
		Impact:     impactByStatus[strings.ToLower(strings.TrimSpace(item.Status))],
		StartedAt:  parseTime(item.StartedAt),
		ResolvedAt: resolvedAt,
		URL:        page,
	}, true
}

func maintenanceOf(item aclcloudsMaintRow, page string) (adapters.Incident, bool) {
	id := strings.TrimSpace(item.ID)
	if id == "" {
		return adapters.Incident{}, false
	}

	status := strings.ToLower(strings.TrimSpace(item.Status))
	resolvedAt, hasResolved := parseOptionalTime(item.ResolvedAt)
	if item.InProgress {
		status = "in_progress"
	}
	if hasResolved || status == "resolved" || status == "completed" || status == "cancelled" || status == "canceled" {
		status = "resolved"
	}
	if status == "" {
		status = "scheduled"
	}

	title := strings.TrimSpace(item.Title)
	if english, ok := item.Translations["en"]; ok && strings.TrimSpace(english.Title) != "" {
		title = strings.TrimSpace(english.Title)
	}
	if title == "" {
		title = "ACLClouds maintenance"
	}

	startedAt := item.StartsAt
	if strings.TrimSpace(startedAt) == "" {
		startedAt = item.StartedAt
	}

	return adapters.Incident{
		SourceID:   id,
		Name:       title,
		Status:     status,
		Impact:     "maintenance",
		StartedAt:  parseTime(startedAt),
		ResolvedAt: resolvedAt,
		URL:        page,
	}, true
}

func endpoints(t adapters.Target) (string, string, error) {
	rawURL := strings.TrimSpace(t.URL)
	if rawURL == "" {
		rawURL = "https://aclclouds.com/en/status"
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", "", fmt.Errorf("aclclouds: parse target url %q: %w", rawURL, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", "", fmt.Errorf("aclclouds: target url %q has no scheme or host", rawURL)
	}

	endpoint := strings.TrimSpace(t.Endpoint)
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = parsed.Scheme + "://" + parsed.Host + "/" + strings.TrimLeft(endpoint, "/")
	}
	return parsed.String(), endpoint, nil
}

func parseTime(raw string) time.Time {
	parsed, _ := parseOptionalTime(raw)
	if parsed == nil {
		return time.Time{}
	}
	return *parsed
}

func parseOptionalTime(raw string) (*time.Time, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, false
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, false
	}
	utc := parsed.UTC()
	return &utc, true
}

func (a *ACLClouds) get(ctx context.Context, endpoint string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("aclclouds: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("aclclouds: request %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("aclclouds: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("aclclouds: %s returned HTTP %d", endpoint, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}
