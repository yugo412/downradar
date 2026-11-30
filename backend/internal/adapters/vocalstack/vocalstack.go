// Package vocalstack reads the status page of VocalStack. The page on
// status.vocalstack.com is a custom shell: its HTML only names the parts, and the
// JavaScript it loads reads the JSON on api.vocalstack.com. The adapter reads
// that JSON rather than the page itself, which also keeps it working when the
// page host refuses a poller.
package vocalstack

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

const KindVocalStack = "vocalstack"

// The page and the data are on different hosts. The endpoint is fixed because it
// is only ever VocalStack's page, which is why the profile is hidden from the
// default picker.
const vocalstackStatusURL = "https://api.vocalstack.com/v1/status"

// The page names its states in its own words. A system is either working, only
// partly working, or down, and an old page that has stopped reporting says so
// rather than looking healthy.
var vocalstackState = map[string]adapters.Health{
	"operational": adapters.HealthOK,
	"degraded":    adapters.HealthDegraded,
	"outage":      adapters.HealthMajor,
	"maintenance": adapters.HealthMaintenance,
	"unknown":     adapters.HealthUnknown,
}

type VocalStack struct {
	client *http.Client
	url    string
}

func NewVocalStack(client *http.Client) *VocalStack {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &VocalStack{client: client, url: vocalstackStatusURL}
}

func (v *VocalStack) Kind() string { return KindVocalStack }

// vocalstackStatus is the document the page's script draws from. The day-by-day
// uptime is part of it but is not read here: the site keeps its own history from
// the reports it makes.
type vocalstackStatus struct {
	Status     string `json:"status"`
	CheckedAt  string `json:"checkedAt"`
	Components []struct {
		ID     string  `json:"id"`
		Name   string  `json:"name"`
		Status string  `json:"status"`
		Since  *string `json:"since"`
	} `json:"components"`
	Incidents []struct {
		ID        string `json:"id"`
		Component string `json:"component"`
		Name      string `json:"name"`
		Status    string `json:"status"`
		StartedAt string `json:"startedAt"`
		EndedAt   string `json:"endedAt"`
	} `json:"incidents"`
}

func (v *VocalStack) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	url := v.url
	if url == "" {
		url = vocalstackStatusURL
	}
	body, status, retryAfter, err := v.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var page vocalstackStatus
	if err := json.Unmarshal(body, &page); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("vocalstack: decode status: %w", err)
	}

	rep := adapters.Report{
		FetchedAt:  time.Now().UTC(),
		HTTPStatus: status,
		Raw:        body,
		Global:     vocalstackHealth(page.Status),
	}
	if at, err := time.Parse(time.RFC3339, page.CheckedAt); err == nil {
		rep.SourceUpdatedAt = at.UTC()
	}

	names := make(map[string]string, len(page.Components))
	var statuses []adapters.Health
	for position, component := range page.Components {
		id := strings.TrimSpace(component.ID)
		name := strings.TrimSpace(component.Name)
		if id == "" {
			id = name
		}
		if name == "" {
			name = id
		}
		if id == "" {
			continue
		}
		names[id] = name

		health := vocalstackHealth(component.Status)
		statuses = append(statuses, health)
		item := adapters.ComponentStatus{
			SourceID: id,
			Name:     name,
			Position: position + 1,
			Status:   health,
		}
		if component.Since != nil {
			if at, err := time.Parse(time.RFC3339, *component.Since); err == nil {
				item.ChangedAt = at.UTC()
			}
		}
		rep.Components = append(rep.Components, item)
	}
	if rep.Global == adapters.HealthUnknown && len(statuses) > 0 {
		rep.Global = adapters.Worst(statuses...)
	}

	for _, incident := range page.Incidents {
		started, err := time.Parse(time.RFC3339, incident.StartedAt)
		if err != nil {
			// A row with no readable start cannot be placed on the page and
			// would show as the zero time, so it is left out rather than drawn.
			continue
		}

		component := strings.TrimSpace(incident.Component)
		name := strings.TrimSpace(incident.Name)
		if name == "" {
			name = names[component]
		}
		if name == "" {
			name = component
		}
		if name == "" {
			name = "VocalStack status"
		}

		sourceID := strings.TrimSpace(incident.ID)
		if sourceID == "" {
			sourceID = component + "@" + incident.StartedAt
		}

		item := adapters.Incident{
			SourceID:  sourceID,
			Name:      name,
			StartedAt: started.UTC(),
		}
		if incident.EndedAt != "" {
			if at, err := time.Parse(time.RFC3339, incident.EndedAt); err == nil {
				resolved := at.UTC()
				item.ResolvedAt = &resolved
			}
		}

		item.Status = strings.ToLower(strings.TrimSpace(incident.Status))
		if item.Status == "" {
			if item.ResolvedAt != nil {
				item.Status = "resolved"
			} else {
				item.Status = "investigating"
			}
		}
		rep.Incidents = append(rep.Incidents, item)
	}

	return rep, nil
}

func vocalstackHealth(state string) adapters.Health {
	if health, ok := vocalstackState[strings.ToLower(strings.TrimSpace(state))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func (v *VocalStack) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vocalstack: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := v.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vocalstack: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("vocalstack: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("vocalstack: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewVocalStack(nil))
}
