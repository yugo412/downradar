// Package heroku reads Heroku's status page. The page's own JSON reports the
// three platform systems, Apps, Data and Tools, plus the open incidents and the
// scheduled maintenance. One service covers the platform, and those systems are
// its components.
package heroku

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindHeroku = "heroku"

const (
	defaultStatusPath = "/api/v4/current-status"
	defaultCacheTTL   = 90 * time.Second
	incidentPage      = "https://status.heroku.com/incidents/"
)

// The status page names a system's health by a colour. Green is normal, yellow
// is degraded, red is a major fault and blue is maintenance.
var herokuHealth = map[string]adapters.Health{
	"green":  adapters.HealthOK,
	"yellow": adapters.HealthDegraded,
	"red":    adapters.HealthMajor,
	"blue":   adapters.HealthMaintenance,
}

var herokuImpact = map[string]string{
	"green":  "informational",
	"yellow": "degraded",
	"red":    "major",
	"blue":   "maintenance",
}

type Heroku struct {
	client *http.Client

	ttl   time.Duration
	now   func() time.Time
	mu    sync.Mutex
	cache map[string]cachedResponse
	group singleflight.Group
}

type cachedResponse struct {
	body    []byte
	status  int
	fetched time.Time
}

type fetchResult struct {
	body   []byte
	status int
}

type fetchError struct {
	err        error
	status     int
	retryAfter time.Duration
}

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

func NewHeroku(client *http.Client) *Heroku {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newHeroku(client, defaultCacheTTL, time.Now)
}

func newHeroku(client *http.Client, ttl time.Duration, now func() time.Time) *Heroku {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Heroku{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (h *Heroku) Kind() string { return KindHeroku }

type statusDocument struct {
	Status    []systemStatus `json:"status"`
	Incidents []notice       `json:"incidents"`
	Scheduled []notice       `json:"scheduled"`
}

type systemStatus struct {
	System string `json:"system"`
	Status string `json:"status"`
}

type notice struct {
	ID         int64        `json:"id"`
	Title      string       `json:"title"`
	State      string       `json:"state"`
	CreatedAt  string       `json:"created_at"`
	UpdatedAt  string       `json:"updated_at"`
	ResolvedAt *string      `json:"resolved_at"`
	Href       string       `json:"href"`
	FullURL    string       `json:"full_url"`
	Systems    []statusItem `json:"systems"`
}

type statusItem struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (h *Heroku) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	target, err := statusURL(t)
	if err != nil {
		return adapters.Report{}, err
	}

	outcome, err := h.getCached(ctx, target, "application/json", 4<<20)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}, err
		}
		return adapters.Report{}, err
	}

	var doc statusDocument
	if err := json.Unmarshal(outcome.body, &doc); err != nil {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("heroku: decode %s: %w", target, err)
	}

	rep := adapters.Report{
		PageID:            "status.heroku.com",
		FetchedAt:         h.now().UTC(),
		HTTPStatus:        outcome.status,
		Raw:               outcome.body,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	for index, system := range doc.Status {
		name := strings.TrimSpace(system.System)
		if name == "" {
			continue
		}
		health := healthOf(system.Status)
		statuses = append(statuses, health)
		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: sourceID(name),
			Name:     name,
			Position: index + 1,
			Status:   health,
		})
	}
	if len(statuses) == 0 {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("heroku: %s lists no systems", target)
	}
	rep.Global = adapters.Worst(statuses...)

	seen := make(map[string]bool, len(doc.Incidents)+len(doc.Scheduled))
	for _, items := range [][]notice{doc.Incidents, doc.Scheduled} {
		for _, item := range items {
			incident, ok := incidentOf(item)
			if !ok || seen[incident.SourceID] {
				continue
			}
			seen[incident.SourceID] = true
			rep.Incidents = append(rep.Incidents, incident)
		}
	}

	return rep, nil
}

func healthOf(raw string) adapters.Health {
	health, ok := herokuHealth[strings.ToLower(strings.TrimSpace(raw))]
	if !ok {
		return adapters.HealthUnknown
	}
	return health
}

func sourceID(name string) string {
	slug := strings.ToLower(strings.TrimSpace(name))
	slug = strings.ReplaceAll(slug, " ", "-")
	return "heroku:" + slug
}

func incidentOf(item notice) (adapters.Incident, bool) {
	title := strings.TrimSpace(item.Title)
	if title == "" && item.ID == 0 && strings.TrimSpace(item.FullURL) == "" {
		return adapters.Incident{}, false
	}

	id := strconv.FormatInt(item.ID, 10)
	if item.ID == 0 {
		id = strings.TrimSpace(item.FullURL)
		if id == "" {
			id = strings.TrimSpace(item.Href)
		}
		if id == "" {
			id = title
		}
	}

	name := title
	if name == "" {
		name = "Heroku incident"
	}

	state := strings.ToLower(strings.TrimSpace(item.State))
	status := "investigating"
	switch state {
	case "resolved", "closed":
		status = "resolved"
	case "upcoming":
		status = "scheduled"
	case "monitoring":
		status = "monitoring"
	case "identified":
		status = "identified"
	case "open", "investigating":
		status = "investigating"
	default:
		if state != "" {
			status = state
		}
	}

	started := parseTime(item.CreatedAt)
	if started.IsZero() {
		started = parseTime(item.UpdatedAt)
	}

	var resolvedAt *time.Time
	if status == "resolved" {
		at := parseTime(valueOf(item.ResolvedAt))
		if at.IsZero() {
			at = parseTime(item.UpdatedAt)
		}
		if !at.IsZero() {
			resolvedAt = &at
		}
	}

	link := strings.TrimSpace(item.FullURL)
	if link == "" {
		link = strings.TrimSpace(item.Href)
	}
	if link == "" && item.ID != 0 {
		link = incidentPage + id
	}

	return adapters.Incident{
		SourceID:   "heroku:" + id,
		Name:       name,
		Status:     status,
		Impact:     impactOf(item, status),
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        link,
	}, true
}

func impactOf(item notice, status string) string {
	if status == "scheduled" {
		return "maintenance"
	}
	worst := ""
	severity := -1
	for _, system := range item.Systems {
		key := strings.ToLower(strings.TrimSpace(system.Status))
		health := healthOf(key)
		if health.Severity() > severity {
			worst = herokuImpact[key]
			severity = health.Severity()
		}
	}
	if worst == "" {
		return "informational"
	}
	return worst
}

func parseTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func valueOf(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func statusURL(t adapters.Target) (string, error) {
	raw := strings.TrimSpace(t.URL)
	if raw == "" {
		return "", fmt.Errorf("heroku: target has no url")
	}
	endpoint := strings.TrimSpace(t.Endpoint)
	if endpoint == "" {
		endpoint = defaultStatusPath
	}
	if parsed, err := url.Parse(endpoint); err == nil && parsed.IsAbs() {
		return parsed.String(), nil
	}
	base := strings.TrimRight(raw, "/")
	if parsed, err := url.Parse(base); err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("heroku: target url %q has no scheme or host", raw)
	}
	return base + "/" + strings.TrimLeft(endpoint, "/"), nil
}

// getCached fetches the one status document once per TTL. Concurrent polls wait
// on the same request, so every service reading the platform shares a download.
func (h *Heroku) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := h.cached(target); ok {
		return result, nil
	}
	value, err, _ := h.group.Do(target, func() (any, error) {
		if result, ok := h.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := h.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		h.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (h *Heroku) cached(target string) (fetchResult, bool) {
	if h.ttl <= 0 {
		return fetchResult{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if h.now().Sub(entry.fetched) >= h.ttl {
		delete(h.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (h *Heroku) store(target string, body []byte, status int) {
	if h.ttl <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for key, entry := range h.cache {
		if now.Sub(entry.fetched) >= h.ttl {
			delete(h.cache, key)
		}
	}
	h.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (h *Heroku) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("heroku: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("heroku: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("heroku: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("heroku: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewHeroku(nil))
}
