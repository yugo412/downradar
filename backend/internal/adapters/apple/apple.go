// Package apple reads Apple's system status page. Apple publishes one JSON
// document for every service it runs, and its own page draws from it.
package apple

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

const KindApple = "apple"

// The document is fixed because it only ever describes Apple's own services,
// which is why the profile is hidden from the default picker.
const appleStatusURL = "https://www.apple.com/support/systemstatus/data/system_status_en_US.js"

// Only an ongoing event changes what a service is doing now. Everything else
// is history or a notice about a later window.
var appleEventHealth = map[string]adapters.Health{
	"outage":      adapters.HealthMajor,
	"issue":       adapters.HealthDegraded,
	"performance": adapters.HealthDegraded,
	"maintenance": adapters.HealthMaintenance,
}

type Apple struct {
	client *http.Client
	url    string
}

func NewApple(client *http.Client) *Apple {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Apple{client: client, url: appleStatusURL}
}

func (a *Apple) Kind() string { return KindApple }

type appleStatus struct {
	Services []appleService `json:"services"`
}

type appleService struct {
	ServiceName string       `json:"serviceName"`
	Events      []appleEvent `json:"events"`
}

type appleEvent struct {
	EventType   string `json:"eventType"`
	EventStatus string `json:"eventStatus"`
}

func (a *Apple) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	url := a.url
	if url == "" {
		url = appleStatusURL
	}

	body, status, retryAfter, err := a.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var page appleStatus
	if err := json.Unmarshal(body, &page); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("apple: decode status: %w", err)
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}

	var statuses []adapters.Health
	for position, service := range page.Services {
		name := strings.TrimSpace(service.ServiceName)
		if name == "" {
			continue
		}

		health := appleServiceHealth(service.Events)
		statuses = append(statuses, health)
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: appleSourceID(name),
			Name:     name,
			Group:    "Apple",
			Position: position + 1,
			Status:   health,
		})
	}

	if len(statuses) > 0 {
		rep.Global = adapters.Worst(statuses...)
	} else {
		rep.Global = adapters.HealthUnknown
	}

	return rep, nil
}

// appleServiceHealth is the worst ongoing event, or ok when nothing is open.
func appleServiceHealth(events []appleEvent) adapters.Health {
	var ongoing []adapters.Health
	for _, event := range events {
		if !strings.EqualFold(strings.TrimSpace(event.EventStatus), "ongoing") {
			continue
		}
		health, ok := appleEventHealth[strings.ToLower(strings.TrimSpace(event.EventType))]
		if !ok {
			health = adapters.HealthUnknown
		}
		ongoing = append(ongoing, health)
	}
	if len(ongoing) == 0 {
		return adapters.HealthOK
	}
	return adapters.Worst(ongoing...)
}

// appleSourceID is the stable address of a service: its name, lower cased and
// separated by dashes. Apple keeps the names the same between polls.
func appleSourceID(name string) string {
	var out strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
			dash = false
		case !dash && out.Len() > 0:
			out.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(out.String(), "-")
}

func (a *Apple) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("apple: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json, text/javascript")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("apple: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("apple: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("apple: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewApple(nil))
}
