// Package shinory reads the status page of Shinory. The page on
// status.shinory.ru is a Vite shell: its HTML only loads the application, and
// the application draws the page from a JSON summary on status.core.shinory.ru.
// The adapter reads that summary rather than the page itself.
package shinory

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindShinory = "shinory"

// The page and the summary are on different hosts. The endpoint is fixed
// because it is only ever Shinory's page, which is why the profile is hidden
// from the default picker.
const shinorySummaryURL = "https://status.core.shinory.ru/api/v1/public/summary"

// Shinory's own announcements have no address of their own; its incident page is
// where a reader can see them.
const shinoryIncidentsURL = "https://status.shinory.ru/p/incidents"

// The page names its monitor states in its own words. A paused or pending check
// has no answer to report, so it is unknown rather than healthy.
var shinoryState = map[string]adapters.Health{
	"up":       adapters.HealthOK,
	"degraded": adapters.HealthDegraded,
	"down":     adapters.HealthMajor,
	"pending":  adapters.HealthUnknown,
	"paused":   adapters.HealthUnknown,
}

type Shinory struct {
	client *http.Client
	url    string
}

func NewShinory(client *http.Client) *Shinory {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Shinory{client: client, url: shinorySummaryURL}
}

func (s *Shinory) Kind() string { return KindShinory }

type shinorySummary struct {
	Total         int                   `json:"total"`
	Up            int                   `json:"up"`
	Degraded      int                   `json:"degraded"`
	Down          int                   `json:"down"`
	Paused        int                   `json:"paused"`
	Pending       int                   `json:"pending"`
	AllOK         bool                  `json:"all_ok"`
	GeneratedAt   string                `json:"generated_at"`
	Categories    []shinoryCategory     `json:"categories"`
	Announcements []shinoryAnnouncement `json:"announcements"`
}

type shinoryCategory struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Monitors []shinoryMonitor `json:"monitors"`
}

type shinoryMonitor struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Type       string  `json:"type"`
	URL        string  `json:"url"`
	Status     string  `json:"status"`
	DownSince  *string `json:"down_since"`
	Interval   int     `json:"interval_sec"`
	HideDetail bool    `json:"hide_details"`
}

type shinoryAnnouncement struct {
	ID             string            `json:"id"`
	Type           string            `json:"type"`
	Title          string            `json:"title"`
	Status         string            `json:"status"`
	Impact         string            `json:"impact"`
	ScheduledAt    *string           `json:"scheduled_at"`
	ScheduledUntil *string           `json:"scheduled_until"`
	MonitorIDs     []string          `json:"monitor_ids"`
	Updates        []json.RawMessage `json:"updates"`
	CreatedAt      string            `json:"created_at"`
	ResolvedAt     *string           `json:"resolved_at"`
}

func (s *Shinory) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	url := s.url
	if url == "" {
		url = shinorySummaryURL
	}
	body, status, retryAfter, err := s.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var summary shinorySummary
	if err := json.Unmarshal(body, &summary); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("shinory: decode summary: %w", err)
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		Global:            shinoryGlobal(summary),
		ReplaceComponents: true,
	}
	if at, err := time.Parse(time.RFC3339Nano, summary.GeneratedAt); err == nil {
		rep.SourceUpdatedAt = at.UTC()
	}

	included := adapters.LowerSet(t.Include)
	position := 0
	for _, category := range summary.Categories {
		group := strings.TrimSpace(category.Name)
		for _, monitor := range category.Monitors {
			id := strings.TrimSpace(monitor.ID)
			name := strings.TrimSpace(monitor.Name)
			if id == "" {
				id = name
			}
			if name == "" {
				name = id
			}
			if id == "" {
				continue
			}
			if included != nil && !included[strings.ToLower(name)] && !included[strings.ToLower(id)] {
				continue
			}

			position++
			rep.Components = append(rep.Components, adapters.ComponentStatus{
				SourceID: id,
				Name:     name,
				Group:    group,
				Position: position,
				Status:   shinoryHealth(monitor.Status),
			})
		}
	}

	for _, announcement := range summary.Announcements {
		if announcement.ID == "" || strings.EqualFold(announcement.Status, "scheduled") {
			continue
		}

		name := strings.TrimSpace(announcement.Title)
		if name == "" {
			name = strings.TrimSpace(announcement.Type)
		}
		if name == "" {
			name = "Incident"
		}
		item := adapters.Incident{
			SourceID: announcement.ID,
			Name:     name,
			Status:   strings.ToLower(strings.TrimSpace(announcement.Status)),
			Impact:   strings.ToLower(strings.TrimSpace(announcement.Impact)),
			URL:      shinoryIncidentsURL,
		}

		started := strings.TrimSpace(announcement.CreatedAt)
		if announcement.ScheduledAt != nil && strings.TrimSpace(*announcement.ScheduledAt) != "" {
			started = strings.TrimSpace(*announcement.ScheduledAt)
		}
		if at, err := time.Parse(time.RFC3339Nano, started); err == nil {
			item.StartedAt = at.UTC()
		}
		if announcement.ResolvedAt != nil && strings.TrimSpace(*announcement.ResolvedAt) != "" {
			if at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*announcement.ResolvedAt)); err == nil {
				resolved := at.UTC()
				item.ResolvedAt = &resolved
			}
		}
		rep.Incidents = append(rep.Incidents, item)
	}

	return rep, nil
}

// shinoryGlobal follows the counts the summary already made. A paused or pending
// monitor does not turn a working page into an outage, but it leaves a page with
// no working monitors unknown.
func shinoryGlobal(summary shinorySummary) adapters.Health {
	switch {
	case summary.Down > 0:
		return adapters.HealthMajor
	case summary.Degraded > 0:
		return adapters.HealthDegraded
	case summary.Up > 0:
		return adapters.HealthOK
	default:
		return adapters.HealthUnknown
	}
}

func shinoryHealth(state string) adapters.Health {
	if health, ok := shinoryState[strings.ToLower(strings.TrimSpace(state))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func (s *Shinory) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("shinory: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("shinory: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("shinory: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("shinory: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewShinory(nil))
}
