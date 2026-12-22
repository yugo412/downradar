// Package vultr reads Vultr's server status. One service is one region: the
// shared status document lists every region's alerts, and the region's own
// health is the worst ongoing alert it carries.
package vultr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindVultr = "vultr"

const (
	statusPath        = "/status.json"
	defaultStatusBase = "https://status.vultr.com"
	incidentPage      = "https://status.vultr.com/"
	defaultCacheTTL   = 90 * time.Second
)

// The status page itself names each region row OK, Service Impacted, Planned
// Service or Completed. The JSON document carries the alerts behind that row;
// severity and category appear on some alerts while live ones only carry the
// subject, so the words in the subject are the fallback.
var severityHealth = map[string]adapters.Health{
	"critical":    adapters.HealthMajor,
	"major":       adapters.HealthMajor,
	"outage":      adapters.HealthMajor,
	"high":        adapters.HealthMajor,
	"warning":     adapters.HealthDegraded,
	"minor":       adapters.HealthDegraded,
	"degraded":    adapters.HealthDegraded,
	"low":         adapters.HealthDegraded,
	"maintenance": adapters.HealthMaintenance,
	"info":        adapters.HealthOK,
	"normal":      adapters.HealthOK,
}

var impactOfHealth = map[adapters.Health]string{
	adapters.HealthMajor:       "major",
	adapters.HealthPartial:     "partial",
	adapters.HealthDegraded:    "degraded",
	adapters.HealthMaintenance: "maintenance",
	adapters.HealthUnknown:     "unknown",
}

var (
	endTimePattern = regexp.MustCompile(`(?i)\bEnd Time\s*:?\s*(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}(?::\d{2})?)\s*UTC\b`)
)

type Vultr struct {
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
	body       []byte
	status     int
	retryAfter time.Duration
}

type fetchError struct {
	err        error
	status     int
	retryAfter time.Duration
}

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

func NewVultr(client *http.Client) *Vultr {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newVultr(client, defaultCacheTTL, time.Now)
}

func newVultr(client *http.Client, ttl time.Duration, now func() time.Time) *Vultr {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Vultr{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (v *Vultr) Kind() string { return KindVultr }

type statusDocument struct {
	ServiceAlerts []alert                   `json:"service_alerts"`
	Regions       map[string]regionSnapshot `json:"regions"`
}

type regionSnapshot struct {
	Location    string  `json:"location"`
	Country     string  `json:"country"`
	CountryName string  `json:"country_name"`
	Alerts      []alert `json:"alerts"`
}

type alert struct {
	ID        string  `json:"id"`
	Region    string  `json:"region"`
	Subject   string  `json:"subject"`
	Status    string  `json:"status"`
	Severity  string  `json:"severity"`
	Category  string  `json:"category"`
	StartDate string  `json:"start_date"`
	UpdatedAt string  `json:"updated_at"`
	Entries   []entry `json:"entries"`
}

type entry struct {
	UpdatedAt string `json:"updated_at"`
	Message   string `json:"message"`
}

func (v *Vultr) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	region, err := regionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := statusBase(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}
	statusURL := base + statusPath

	outcome, err := v.getCached(ctx, statusURL, "application/json", 8<<20)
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
			fmt.Errorf("vultr: decode %s: %w", statusURL, err)
	}
	if len(doc.Regions) == 0 {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("vultr: %s lists no regions", statusURL)
	}

	key, snapshot, ok := findRegion(doc.Regions, region)
	if !ok {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("vultr: region %q is not in the status document", region)
	}

	rep := adapters.Report{
		PageID:            "status.vultr.com/" + key,
		FetchedAt:         v.now().UTC(),
		HTTPStatus:        outcome.status,
		Raw:               outcome.body,
		ReplaceComponents: true,
	}

	global := regionHealth(snapshot.Alerts)
	for _, serviceAlert := range doc.ServiceAlerts {
		scope := strings.TrimSpace(serviceAlert.Region)
		if scope != "" && !strings.EqualFold(scope, key) {
			continue
		}
		if !alertResolved(serviceAlert) {
			if health := alertHealth(serviceAlert); health.Severity() > global.Severity() {
				global = health
			}
		}
	}
	rep.Global = global

	name := strings.TrimSpace(snapshot.Location)
	if name == "" {
		name = key
	}
	component := adapters.ComponentStatus{
		SourceID: key,
		Name:     name,
		Group:    strings.TrimSpace(snapshot.CountryName),
		Position: 1,
		Status:   global,
	}
	include := adapters.LowerSet(t.Include)
	if len(include) == 0 || include[strings.ToLower(name)] || include[strings.ToLower(key)] {
		rep.Components = append(rep.Components, component)
	}

	rep.Incidents = incidentsFor(key, snapshot.Alerts, doc.ServiceAlerts, name)

	return rep, nil
}

func regionFor(target adapters.Target) (string, error) {
	if region := strings.TrimSpace(target.Endpoint); region != "" {
		return strings.ToLower(region), nil
	}
	if parsed, err := url.Parse(strings.TrimSpace(target.URL)); err == nil {
		if region := strings.TrimSpace(parsed.Query().Get("region")); region != "" {
			return strings.ToLower(region), nil
		}
		if fragment := strings.TrimSpace(parsed.Fragment); fragment != "" {
			if i := strings.IndexByte(fragment, '?'); i >= 0 {
				fragment = fragment[:i]
			}
			if fragment != "" {
				return strings.ToLower(fragment), nil
			}
		}
	}
	return "", fmt.Errorf("vultr: target %q names no region; set endpoint to a region id", target.URL)
}

func statusBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultStatusBase, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("vultr: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("vultr: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func findRegion(regions map[string]regionSnapshot, region string) (string, regionSnapshot, bool) {
	for key, snapshot := range regions {
		if strings.EqualFold(strings.TrimSpace(key), region) {
			return strings.ToLower(strings.TrimSpace(key)), snapshot, true
		}
	}
	return "", regionSnapshot{}, false
}

func regionHealth(alerts []alert) adapters.Health {
	healths := make([]adapters.Health, 0, len(alerts))
	for _, item := range alerts {
		if alertResolved(item) {
			continue
		}
		healths = append(healths, alertHealth(item))
	}
	if len(healths) == 0 {
		return adapters.HealthOK
	}
	return adapters.Worst(healths...)
}

func alertResolved(item alert) bool {
	switch strings.ToLower(strings.TrimSpace(item.Status)) {
	case "resolved", "completed", "closed", "cancelled", "canceled":
		return true
	}
	return false
}

func alertHealth(item alert) adapters.Health {
	severity := strings.ToLower(strings.TrimSpace(item.Severity))
	category := strings.ToLower(strings.TrimSpace(item.Category))
	subject := strings.ToLower(strings.TrimSpace(item.Subject))

	if health, ok := severityHealth[severity]; ok && health != adapters.HealthOK {
		return health
	}
	if health, ok := severityHealth[category]; ok && health != adapters.HealthOK {
		return health
	}
	switch {
	case strings.Contains(severity, "maint") || strings.Contains(category, "maint") || strings.Contains(subject, "maint"):
		return adapters.HealthMaintenance
	case strings.Contains(subject, "outage") || strings.Contains(subject, "down") || strings.Contains(subject, "unavailable"):
		return adapters.HealthMajor
	case strings.Contains(subject, "degrad") || strings.Contains(subject, "performance") || strings.Contains(subject, "impact"):
		return adapters.HealthDegraded
	}
	if health, ok := severityHealth[severity]; ok {
		return health
	}
	if health, ok := severityHealth[category]; ok {
		return health
	}
	return adapters.HealthDegraded
}

func incidentsFor(region string, alerts, serviceAlerts []alert, location string) []adapters.Incident {
	out := make([]adapters.Incident, 0, len(alerts))
	seen := make(map[string]bool, len(alerts))
	anchor := incidentPage + "#" + strings.ToUpper(region)

	add := func(item alert) {
		id := strings.TrimSpace(item.ID)
		startedAt := parseTime(item.StartDate)
		if startedAt.IsZero() {
			return
		}
		if id == "" {
			id = region + "@" + item.StartDate
		}
		if seen[id] {
			return
		}
		seen[id] = true

		name := strings.TrimSpace(item.Subject)
		if name == "" {
			if location != "" {
				name = location + " status"
			} else {
				name = "Vultr status"
			}
		}

		health := alertHealth(item)
		resolved := alertResolved(item)
		status := "investigating"
		if health == adapters.HealthMaintenance {
			status = "in progress"
		}
		var resolvedAt *time.Time
		if resolved {
			status = "resolved"
			if at := resolvedTime(item, startedAt); !at.IsZero() {
				resolvedAt = &at
			}
		}

		out = append(out, adapters.Incident{
			SourceID:   id,
			Name:       name,
			Status:     status,
			Impact:     impactOfHealth[health],
			StartedAt:  startedAt.UTC(),
			ResolvedAt: resolvedAt,
			URL:        anchor,
		})
	}

	for _, item := range alerts {
		add(item)
	}
	for _, item := range serviceAlerts {
		scope := strings.TrimSpace(item.Region)
		if scope != "" && !strings.EqualFold(scope, region) {
			continue
		}
		add(item)
	}
	return out
}

func resolvedTime(item alert, startedAt time.Time) time.Time {
	if at := parseTime(item.UpdatedAt); !at.IsZero() {
		return at.UTC()
	}
	for _, e := range item.Entries {
		if match := endTimePattern.FindStringSubmatch(e.Message); match != nil {
			value := strings.ReplaceAll(match[1], "T", " ")
			for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
				if at, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
					return at.UTC()
				}
			}
		}
	}
	var latest time.Time
	for _, e := range item.Entries {
		if at := parseTime(e.UpdatedAt); at.After(latest) {
			latest = at
		}
	}
	if !latest.IsZero() {
		return latest.UTC()
	}
	return startedAt.UTC()
}

func parseTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z0700"} {
		if at, err := time.Parse(layout, value); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

// getCached fetches the shared status document once per TTL. Concurrent misses
// wait on the same request, so all 33 regions share one download per cycle.
func (v *Vultr) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := v.cached(target); ok {
		return result, nil
	}

	value, err, _ := v.group.Do(target, func() (any, error) {
		if result, ok := v.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := v.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		v.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (v *Vultr) cached(target string) (fetchResult, bool) {
	if v.ttl <= 0 {
		return fetchResult{}, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, ok := v.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if v.now().Sub(entry.fetched) >= v.ttl {
		delete(v.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (v *Vultr) store(target string, body []byte, status int) {
	if v.ttl <= 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	for key, entry := range v.cache {
		if now.Sub(entry.fetched) >= v.ttl {
			delete(v.cache, key)
		}
	}
	v.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (v *Vultr) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vultr: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := v.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vultr: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("vultr: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("vultr: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewVultr(nil))
}
