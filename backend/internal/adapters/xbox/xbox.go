// Package xbox reads the status of Xbox Live. The page on support.xbox.com is a
// shell, and the data it draws comes from xnotify.xboxlive.com, so the adapter
// reads that JSON rather than the page.
package xbox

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

const KindXbox = "xbox"

// The only page this adapter reads is Xbox Live's own, so the endpoint is fixed
// and the profile is hidden from the default picker.
const xboxStatusURL = "https://xnotify.xboxlive.com/servicestatusv6/US/en-US"

// The page numbers its states. None is operational, Impacted is a service that
// is not fully working, and ScheduledMaintenance is planned work.
var xboxState = map[int]adapters.Health{
	1: adapters.HealthOK,
	2: adapters.HealthDegraded,
	3: adapters.HealthMaintenance,
}

const xboxGroup = "Xbox Live"

type Xbox struct {
	client *http.Client
	url    string
}

func NewXbox(client *http.Client) *Xbox {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Xbox{client: client, url: xboxStatusURL}
}

func (x *Xbox) Kind() string { return KindXbox }

// xboxStatus is the document the page's script draws from. CoreServices are the
// rows the page shows; Titles are the games listed under them and are not part
// of the service surface.
type xboxStatus struct {
	Status struct {
		Overall struct {
			State       string `json:"State"`
			ID          int    `json:"Id"`
			LastUpdated string `json:"LastUpdated"`
		} `json:"Overall"`
	} `json:"Status"`
	CoreServices []struct {
		ID     int    `json:"Id"`
		Name   string `json:"Name"`
		Status struct {
			Name string `json:"Name"`
			ID   int    `json:"Id"`
		} `json:"Status"`
	} `json:"CoreServices"`
}

func (x *Xbox) Fetch(ctx context.Context, target adapters.Target) (adapters.Report, error) {
	url := x.url
	if url == "" {
		url = xboxStatusURL
	}
	body, status, retryAfter, err := x.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var page xboxStatus
	if err := json.Unmarshal(body, &page); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("xbox: decode status: %w", err)
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}
	if at, err := time.Parse(time.RFC3339, page.Status.Overall.LastUpdated); err == nil {
		rep.SourceUpdatedAt = at.UTC()
	}

	var statuses []adapters.Health
	for position, service := range page.CoreServices {
		name := strings.TrimSpace(service.Name)
		if name == "" {
			continue
		}

		health := xboxHealth(service.Status.ID)
		statuses = append(statuses, health)
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: xboxSlug(name),
			Name:     name,
			Group:    xboxGroup,
			Position: position + 1,
			Status:   health,
		})
	}

	if len(statuses) > 0 {
		rep.Global = adapters.Worst(statuses...)
	} else {
		rep.Global = xboxHealth(page.Status.Overall.ID)
	}

	return rep, nil
}

func xboxHealth(id int) adapters.Health {
	if health, ok := xboxState[id]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// xboxSlug is the id a service falls back to, so the row keeps a stable
// identity between polls even though the page only shows a display name.
func xboxSlug(value string) string {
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

func (x *Xbox) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("xbox: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := x.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("xbox: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("xbox: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("xbox: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewXbox(nil))
}
