// Package playstation reads the status page of PlayStation Network. The page
// calls a per-region JSON document that lists every country, so the adapter
// reads that document and picks the United States rather than the page itself.
package playstation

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

const KindPlayStation = "playstation"

// The endpoint is fixed because it is only ever PlayStation's page, which is
// why the profile is hidden from the default picker.
const playstationStatusURL = "https://status.playstation.com/data/statuses/region/SCEA.json"

const playstationCountry = "US"

const playstationGroup = "PlayStation Network"

// A service carries the states it is in, and the worst one is what a visitor
// sees. A service with no state at all is working.
var playstationState = map[string]adapters.Health{
	"outage":      adapters.HealthMajor,
	"degraded":    adapters.HealthDegraded,
	"maintenance": adapters.HealthMaintenance,
}

type PlayStation struct {
	client *http.Client
	url    string
}

func NewPlayStation(client *http.Client) *PlayStation {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &PlayStation{client: client, url: playstationStatusURL}
}

func (p *PlayStation) Kind() string { return KindPlayStation }

type playstationStateEntry struct {
	StatusType string `json:"statusType"`
}

type playstationService struct {
	ServiceID   string                  `json:"serviceId"`
	ServiceName string                  `json:"serviceName"`
	Status      []playstationStateEntry `json:"status"`
}

type playstationRegion struct {
	RegionName string `json:"regionName"`
	Countries  []struct {
		CountryCode string               `json:"countryCode"`
		Services    []playstationService `json:"services"`
	} `json:"countries"`
}

func (p *PlayStation) Fetch(ctx context.Context, target adapters.Target) (adapters.Report, error) {
	url := p.url
	if url == "" {
		url = playstationStatusURL
	}
	body, status, retryAfter, err := p.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var region playstationRegion
	if err := json.Unmarshal(body, &region); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("playstation: decode status: %w", err)
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}

	var statuses []adapters.Health
	for _, country := range region.Countries {
		if !strings.EqualFold(country.CountryCode, playstationCountry) {
			continue
		}
		for position, service := range country.Services {
			name := strings.TrimSpace(service.ServiceName)
			id := playstationSlug(name)
			if id == "" {
				continue
			}

			health := playstationHealth(service.Status)
			statuses = append(statuses, health)
			rep.Components = append(rep.Components, adapters.ComponentStatus{
				SourceID: id,
				Name:     name,
				Group:    playstationGroup,
				Position: position + 1,
				Status:   health,
			})
		}
	}

	if len(statuses) > 0 {
		rep.Global = adapters.Worst(statuses...)
	} else {
		rep.Global = adapters.HealthUnknown
	}

	return rep, nil
}

// playstationHealth takes the worst state a service reports. An empty list is
// the page saying the service is working.
func playstationHealth(entries []playstationStateEntry) adapters.Health {
	if len(entries) == 0 {
		return adapters.HealthOK
	}

	statuses := make([]adapters.Health, 0, len(entries))
	for _, entry := range entries {
		statuses = append(statuses, playstationStateType(entry.StatusType))
	}
	return adapters.Worst(statuses...)
}

func playstationStateType(state string) adapters.Health {
	if health, ok := playstationState[strings.ToLower(strings.TrimSpace(state))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// playstationSlug is the stable id a service is stored under. The page has ids
// of its own, but they are not documented as stable, so the name is used.
func playstationSlug(value string) string {
	var out strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(value) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && out.Len() > 0 {
				out.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(out.String(), "-")
}

func (p *PlayStation) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("playstation: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("playstation: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("playstation: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("playstation: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewPlayStation(nil))
}
