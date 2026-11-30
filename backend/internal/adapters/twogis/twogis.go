// Package twogis reads the status page of the 2GIS platform. The page on
// platform.2gis.ru/status is a custom Next.js shell: the data it draws lives on
// status-page.api.2gis.com, so the adapter reads that JSON rather than the page.
package twogis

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

const KindTwoGIS = "twogis"

// The status page and its data are on different hosts. The endpoint is fixed
// because it is only ever 2GIS's page, which is why the profile is hidden from
// the default picker.
const twogisStatusURL = "https://status-page.api.2gis.com/api/v1/status"

// The page names each state in its own words. A service is either working,
// partly working, or down; no_data means the checks have not reported.
var twogisState = map[string]adapters.Health{
	"stable":                   adapters.HealthOK,
	"partially_unstable":       adapters.HealthDegraded,
	"partially_unstable_short": adapters.HealthDegraded,
	"partially_unstable_long":  adapters.HealthDegraded,
	"unstable":                 adapters.HealthMajor,
	"unstable_and_partial":     adapters.HealthMajor,
	"no_data":                  adapters.HealthUnknown,
	"unknown":                  adapters.HealthUnknown,
}

// The page groups its services into three sections and names them itself. The
// names are kept here rather than fetched from the platform API, which needs an
// X-Brand header and a second request on every poll. A code that is not here
// falls back to a readable form of the code.
type twogisService struct {
	name  string
	group string
}

var twogisServices = map[string]twogisService{
	"tiles-api":           {"Map Tiles API", "Maps"},
	"tiles-raster-api":    {"Raster Tiles API", "Maps"},
	"static-api":          {"Static API", "Maps"},
	"places-api":          {"Places API", "Search"},
	"geocoder-api":        {"Geocoder API", "Search"},
	"suggest-api":         {"Suggest API", "Search"},
	"categories-api":      {"Categories API", "Search"},
	"regions-api":         {"Regions API", "Search"},
	"markers-api":         {"Markers API", "Search"},
	"routing-api":         {"Routing API", "Navigation"},
	"directions-api":      {"Directions API", "Navigation"},
	"distance-matrix-api": {"Distance Matrix API", "Navigation"},
	"tsp-api":             {"TSP API", "Navigation"},
	"isochrone-api":       {"Isochrone API", "Navigation"},
	"map-matching-api":    {"Map Matching API", "Navigation"},
	"radar-api":           {"Radar API", "Navigation"},
}

type TwoGIS struct {
	client *http.Client
	url    string
}

func NewTwoGIS(client *http.Client) *TwoGIS {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &TwoGIS{client: client, url: twogisStatusURL}
}

func (t *TwoGIS) Kind() string { return KindTwoGIS }

// twogisStatus is the document the page's script draws from. A service carries
// its daily history rather than a single current state, so the last day is what
// the page shows as the state now.
type twogisStatus struct {
	Meta struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"meta"`
	Result struct {
		LastUpdate string `json:"last_update"`
		Services   []struct {
			Code       string `json:"code"`
			LastUpdate string `json:"last_update"`
			Days       []struct {
				Date   string `json:"date"`
				Status string `json:"status"`
			} `json:"days"`
		} `json:"services"`
	} `json:"result"`
}

func (t *TwoGIS) Fetch(ctx context.Context, target adapters.Target) (adapters.Report, error) {
	url := t.url
	if url == "" {
		url = twogisStatusURL
	}
	body, status, retryAfter, err := t.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var page twogisStatus
	if err := json.Unmarshal(body, &page); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("twogis: decode status: %w", err)
	}
	if page.Meta.Code != 0 && page.Meta.Code != http.StatusOK {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("twogis: status endpoint answered %d: %s", page.Meta.Code, page.Meta.Message)
	}

	rep := adapters.Report{
		FetchedAt:  time.Now().UTC(),
		HTTPStatus: status,
		Raw:        body,
	}
	if at, err := time.Parse(time.RFC3339, page.Result.LastUpdate); err == nil {
		rep.SourceUpdatedAt = at.UTC()
	}

	var statuses []adapters.Health
	for position, service := range page.Result.Services {
		code := strings.ToLower(strings.TrimSpace(service.Code))
		if code == "" {
			continue
		}

		// The page shows the last day in the list as the state now. A service
		// with no day at all has nothing to report.
		current, latest := "", ""
		for _, day := range service.Days {
			if day.Date >= latest {
				latest = day.Date
				current = day.Status
			}
		}
		health := twogisHealth(current)
		statuses = append(statuses, health)

		name, group := twogisServiceName(code)
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: code,
			Name:     name,
			Group:    group,
			Position: position + 1,
			Status:   health,
		})

		if rep.SourceUpdatedAt.IsZero() && service.LastUpdate != "" {
			if at, err := time.Parse(time.RFC3339, service.LastUpdate); err == nil {
				rep.SourceUpdatedAt = at.UTC()
			}
		}
	}

	if len(statuses) > 0 {
		rep.Global = adapters.Worst(statuses...)
	} else {
		rep.Global = adapters.HealthUnknown
	}

	return rep, nil
}

func twogisHealth(state string) adapters.Health {
	if health, ok := twogisState[strings.ToLower(strings.TrimSpace(state))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// twogisServiceName is the page's own name and group for a service. A code the
// page adds later still gets a readable name, without a group, so the row is
// never blank.
func twogisServiceName(code string) (string, string) {
	if service, ok := twogisServices[code]; ok {
		return service.name, service.group
	}

	parts := strings.Split(strings.ReplaceAll(code, "_", "-"), "-")
	for i, part := range parts {
		switch {
		case strings.EqualFold(part, "api"):
			parts[i] = "API"
		case part == "":
		default:
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, " "), ""
}

func (t *TwoGIS) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("twogis: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("twogis: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("twogis: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("twogis: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewTwoGIS(nil))
}
