// Package coros reads COROS's server status page. The page is a Vue app whose
// data comes from /api/server/status, guarded by a csrfToken cookie that the
// page sets and the API also wants in an x-csrf-token header. One service is
// one region (US, CN or EU), whose components are the platform integrations
// the page reports for that region.
package coros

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

const KindCoros = "coros"

const (
	defaultStatusPath = "/api/server/status"
	bodyLimit         = 8 << 20
)

// COROS reports one state per integration, from blue through yellow to red.
// Limited means at least 90% success and a major outage means below that.
var corosHealth = map[int]adapters.Health{
	1: adapters.HealthOK,
	2: adapters.HealthDegraded,
	3: adapters.HealthMajor,
}

// The API names each integration by a numeric type. The labels are the ones
// the page's English bundle carries, including the two that stay in Chinese.
var corosServices = map[int]string{
	2:  "Strava",
	4:  "Training Peaks",
	5:  "Decathlon",
	6:  "Relive",
	7:  "Runna",
	8:  "Komoot",
	9:  "Final Surge",
	10: "WikiLoc",
	11: "Nike Run Club",
	12: "Stryd",
	13: "Keep",
	14: "RunningQuotient",
	15: "Adidas Running",
	16: "Runalyze",
	17: "Codoon",
	18: "2bulu",
	19: "Joyrun",
	20: "Xtep",
	21: "Athletics",
	22: "Wxsport",
	23: "第一赛道",
	24: "跑团管家",
}

type region struct {
	Slug string
	ID   int
}

var corosRegions = map[string]region{
	"us": {Slug: "us", ID: 1},
	"cn": {Slug: "cn", ID: 2},
	"eu": {Slug: "eu", ID: 3},
}

var corosRegionIDs = map[string]string{
	"1": "us",
	"2": "cn",
	"3": "eu",
}

type Coros struct {
	client *http.Client
}

func NewCoros(client *http.Client) *Coros {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Coros{client: client}
}

func (c *Coros) Kind() string { return KindCoros }

type corosPayload struct {
	Code    int          `json:"code"`
	Message string       `json:"message"`
	Data    []corosEntry `json:"data"`
}

type corosEntry struct {
	Type      int   `json:"type"`
	Status    int   `json:"status"`
	Timestamp int64 `json:"timestamp"`
}

func (c *Coros) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	r, err := regionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	pageURL, statusURL, err := urlsFor(t, r)
	if err != nil {
		return adapters.Report{}, err
	}

	token, pageStatus, pageRetry, err := c.pageToken(ctx, pageURL)
	if err != nil {
		return adapters.Report{HTTPStatus: pageStatus, RetryAfter: pageRetry}, err
	}

	body, status, retryAfter, err := c.status(ctx, statusURL, token, pageURL)
	if err != nil && status == http.StatusForbidden {
		// The token is per page load and can go stale between the page and the
		// API call, so refresh it once before giving up.
		token, pageStatus, pageRetry, err = c.pageToken(ctx, pageURL)
		if err != nil {
			return adapters.Report{HTTPStatus: pageStatus, RetryAfter: pageRetry}, err
		}
		body, status, retryAfter, err = c.status(ctx, statusURL, token, pageURL)
	}
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var payload corosPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("coros: decode json: %w", err)
	}
	if payload.Code != 200 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("coros: %s returned code %d: %s", statusURL, payload.Code, payload.Message)
	}
	if len(payload.Data) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("coros: %s lists no services", statusURL)
	}

	statuses := make([]adapters.Health, 0, len(payload.Data))
	components := make([]adapters.ComponentStatus, 0, len(payload.Data))
	include := adapters.LowerSet(t.Include)
	var updated time.Time

	for i, item := range payload.Data {
		name := serviceName(item.Type)
		health := healthOf(item.Status)
		at := entryTime(item.Timestamp)
		if at.After(updated) {
			updated = at
		}
		statuses = append(statuses, health)

		if len(include) > 0 && !include[strings.ToLower(strings.TrimSpace(name))] {
			continue
		}
		components = append(components, adapters.ComponentStatus{
			SourceID:  strconv.Itoa(item.Type),
			Name:      name,
			Position:  i + 1,
			Status:    health,
			ChangedAt: at,
		})
	}

	return adapters.Report{
		Global:            adapters.Worst(statuses...),
		Components:        components,
		ReplaceComponents: true,
		PageID:            "coros.com/status/" + r.Slug,
		FetchedAt:         time.Now().UTC(),
		SourceUpdatedAt:   updated,
		HTTPStatus:        status,
		Raw:               body,
	}, nil
}

func regionFor(t adapters.Target) (region, error) {
	raw := strings.ToLower(strings.TrimSpace(t.Endpoint))
	if raw == "" {
		if parsed, err := url.Parse(strings.TrimSpace(t.URL)); err == nil {
			raw = strings.ToLower(strings.TrimSpace(parsed.Query().Get("region")))
		}
	}
	if raw == "" {
		return region{}, fmt.Errorf("coros: target %q names no region; set endpoint to us, cn or eu", t.URL)
	}
	if slug, ok := corosRegionIDs[raw]; ok {
		raw = slug
	}
	r, ok := corosRegions[raw]
	if !ok {
		return region{}, fmt.Errorf("coros: unknown region %q; use us, cn or eu", raw)
	}
	return r, nil
}

func urlsFor(t adapters.Target, r region) (string, string, error) {
	raw := strings.TrimSpace(t.URL)
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("coros: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", "", fmt.Errorf("coros: target url %q has no scheme or host", raw)
	}
	statusURL := &url.URL{
		Scheme: parsed.Scheme,
		Host:   parsed.Host,
		Path:   defaultStatusPath,
	}
	query := statusURL.Query()
	query.Set("regionId", strconv.Itoa(r.ID))
	statusURL.RawQuery = query.Encode()
	return parsed.String(), statusURL.String(), nil
}

func (c *Coros) pageToken(ctx context.Context, pageURL string) (string, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return "", 0, 0, fmt.Errorf("coros: build page request: %w", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", 0, 0, fmt.Errorf("coros: request %s: %w", pageURL, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, bodyLimit))
	if resp.StatusCode != http.StatusOK {
		return "", resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("coros: %s returned HTTP %d", pageURL, resp.StatusCode)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "csrfToken" && cookie.Value != "" {
			return cookie.Value, resp.StatusCode, 0, nil
		}
	}
	return "", resp.StatusCode, 0, fmt.Errorf("coros: %s set no csrfToken cookie", pageURL)
}

func (c *Coros) status(ctx context.Context, statusURL, token, pageURL string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("coros: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)
	req.Header.Set("x-csrf-token", token)
	req.Header.Set("Referer", pageURL)
	req.AddCookie(&http.Cookie{Name: "csrfToken", Value: token})

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("coros: request %s: %w", statusURL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("coros: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("coros: %s returned HTTP %d", statusURL, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func serviceName(kind int) string {
	if name, ok := corosServices[kind]; ok {
		return name
	}
	return fmt.Sprintf("Service %d", kind)
}

func healthOf(status int) adapters.Health {
	if health, ok := corosHealth[status]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func entryTime(epoch int64) time.Time {
	if epoch <= 0 {
		return time.Time{}
	}
	return time.Unix(epoch, 0).UTC()
}

func init() {
	adapters.Register(NewCoros(nil))
}
