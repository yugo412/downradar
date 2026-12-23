// Package wp-engine reads WP Engine's status page, which runs on StatusHub. The
// page is a shell and the data lives in its JSON API: /api/statuses lists each
// group and service with its current state and the incidents it carries, and
// each incident is read from /api/incidents/<id>. One service is one region,
// named by its endpoint.
package wpengine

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

const KindWPEngine = "wp-engine"

const (
	statusPath        = "/api/statuses"
	incidentPath      = "/api/incidents/"
	defaultStatusBase = "https://wpenginestatus.com"
	pageHost          = "wpenginestatus.com"
	defaultCacheTTL   = 90 * time.Second
)

// StatusHub numbers a service's state from 1 to 3, as the page's own
// name_for_statuses config spells them out: Operating normally, Performance
// issues and Service disruption.
var statusHealth = map[int]adapters.Health{
	1: adapters.HealthOK,
	2: adapters.HealthDegraded,
	3: adapters.HealthMajor,
}

// An incident update's type is how StatusHub names the stage of the notice.
var updateStatus = map[int]string{
	0: "investigating",
	1: "identified",
	2: "monitoring",
	3: "resolved",
}

var impactOfStatus = map[int]string{
	1: "",
	2: "degraded",
	3: "major",
}

type WPEngine struct {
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

func NewWPEngine(client *http.Client) *WPEngine {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newWPEngine(client, defaultCacheTTL, time.Now)
}

func newWPEngine(client *http.Client, ttl time.Duration, now func() time.Time) *WPEngine {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &WPEngine{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (w *WPEngine) Kind() string { return KindWPEngine }

type statusDocument struct {
	Groups []statusGroup `json:"groups"`
}

type statusGroup struct {
	ID       int64           `json:"group_id"`
	Name     string          `json:"group_name"`
	Services []statusService `json:"services"`
}

type statusService struct {
	ID          int64   `json:"service_id"`
	Name        string  `json:"service_name"`
	Status      int     `json:"status"`
	IncidentIDs []int64 `json:"incident_ids"`
}

type incidentDocument struct {
	ID             int64            `json:"id"`
	Title          string           `json:"title"`
	TimestampStart int64            `json:"timestamp_start"`
	TimestampEnd   int64            `json:"timestamp_end"`
	Updates        []incidentUpdate `json:"updates"`
	Flags          incidentFlags    `json:"flags"`
}

type incidentFlags struct {
	Deleted bool `json:"deleted"`
}

type incidentUpdate struct {
	ID        int64             `json:"id"`
	Timestamp int64             `json:"timestamp"`
	Type      int               `json:"type"`
	Services  []incidentService `json:"services"`
}

type incidentService struct {
	ServiceID   int64  `json:"service_id"`
	ServiceName string `json:"service_name"`
	Status      int    `json:"status"`
}

type selectedService struct {
	Group   statusGroup
	Service statusService
}

func (w *WPEngine) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	selector, err := serviceFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := statusBase(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}
	statusURL := base + statusPath

	outcome, err := w.getCached(ctx, statusURL, "application/json", 8<<20)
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
			fmt.Errorf("wp-engine: decode %s: %w", statusURL, err)
	}
	if len(doc.Groups) == 0 {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("wp-engine: %s lists no groups", statusURL)
	}

	selected, ok := findService(doc.Groups, selector)
	if !ok {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("wp-engine: service %q is not in the status document", selector)
	}

	name := strings.TrimSpace(selected.Service.Name)
	id := strconv.FormatInt(selected.Service.ID, 10)
	if selected.Service.ID == 0 {
		id = fold(name)
	}
	if name == "" {
		name = id
	}

	rep := adapters.Report{
		PageID:            pageHost + "/" + id,
		FetchedAt:         w.now().UTC(),
		HTTPStatus:        outcome.status,
		Raw:               outcome.body,
		ReplaceComponents: true,
		Global:            healthOf(selected.Service.Status),
	}
	component := adapters.ComponentStatus{
		SourceID: id,
		Name:     name,
		Group:    strings.TrimSpace(selected.Group.Name),
		Position: 1,
		Status:   rep.Global,
	}
	include := adapters.LowerSet(t.Include)
	if len(include) == 0 || include[strings.ToLower(name)] || include[strings.ToLower(id)] {
		rep.Components = append(rep.Components, component)
	}

	rep.Incidents, rep.SourceUpdatedAt = w.incidents(ctx, base, selected.Service.IncidentIDs)

	return rep, nil
}

func (w *WPEngine) incidents(ctx context.Context, base string, ids []int64) ([]adapters.Incident, time.Time) {
	var out []adapters.Incident
	var updated time.Time
	seen := make(map[int64]bool, len(ids))

	for _, id := range ids {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true

		url := base + incidentPath + strconv.FormatInt(id, 10)
		outcome, err := w.getCached(ctx, url, "application/json", 8<<20)
		if err != nil {
			// The incident history is beside the state rather than behind it, so
			// a failed incident read still leaves the status report usable.
			continue
		}
		var doc incidentDocument
		if err := json.Unmarshal(outcome.body, &doc); err != nil {
			continue
		}
		if doc.Flags.Deleted {
			continue
		}

		item := incidentOf(doc, base)
		if item.SourceID == "" {
			continue
		}
		out = append(out, item)

		for _, update := range doc.Updates {
			if at := unixTime(update.Timestamp); at.After(updated) {
				updated = at
			}
		}
	}

	return out, updated
}

func incidentOf(doc incidentDocument, base string) adapters.Incident {
	id := strconv.FormatInt(doc.ID, 10)
	if doc.ID == 0 {
		id = ""
	}

	item := adapters.Incident{
		SourceID:  id,
		Name:      strings.TrimSpace(doc.Title),
		StartedAt: unixTime(doc.TimestampStart),
		URL:       base + "/incidents/" + id,
	}

	latest, hasLatest := latestUpdate(doc.Updates)
	if doc.TimestampEnd > 0 {
		resolved := unixTime(doc.TimestampEnd)
		item.ResolvedAt = &resolved
		item.Status = "resolved"
	} else if hasLatest {
		item.Status = updateStatusOf(latest.Type)
	} else {
		item.Status = "investigating"
	}

	if hasLatest {
		item.Impact = impactOf(latest.Services)
	}
	return item
}

func latestUpdate(updates []incidentUpdate) (incidentUpdate, bool) {
	if len(updates) == 0 {
		return incidentUpdate{}, false
	}
	latest := updates[0]
	for _, update := range updates[1:] {
		if update.Timestamp > latest.Timestamp {
			latest = update
		}
	}
	return latest, true
}

func updateStatusOf(kind int) string {
	if status, ok := updateStatus[kind]; ok {
		return status
	}
	return "investigating"
}

// impactOf reads the worst state an incident put its services in, so a notice
// that left every region operating normally carries no impact badge.
func impactOf(services []incidentService) string {
	worst := 0
	for _, service := range services {
		if service.Status > worst {
			worst = service.Status
		}
	}
	if impact, ok := impactOfStatus[worst]; ok {
		return impact
	}
	return "unknown"
}

func healthOf(code int) adapters.Health {
	if health, ok := statusHealth[code]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func unixTime(seconds int64) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0).UTC()
}

func serviceFor(target adapters.Target) (string, error) {
	selector := strings.TrimSpace(target.Endpoint)
	if selector != "" {
		return selector, nil
	}
	return "", fmt.Errorf("wp-engine: target %q names no service; set endpoint to a service id or name", target.URL)
}

// findService matches the endpoint against a service's id, its name or the
// folded spelling of the name, so "North America" and "north-america" both
// select the same row.
func findService(groups []statusGroup, selector string) (selectedService, bool) {
	want := fold(selector)
	for _, group := range groups {
		for _, service := range group.Services {
			if service.ID == 0 && strings.TrimSpace(service.Name) == "" {
				continue
			}
			if selector == strconv.FormatInt(service.ID, 10) ||
				(service.Name != "" && fold(service.Name) == want) {
				return selectedService{Group: group, Service: service}, true
			}
		}
	}
	return selectedService{}, false
}

// fold lowercases a value and drops separators, so an endpoint written as a
// slug reads the same as the page's own label.
func fold(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.NewReplacer(" ", "", "-", "", "_", "", "/", "").Replace(value)
}

func statusBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultStatusBase, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("wp-engine: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("wp-engine: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// getCached fetches each shared document once per TTL. Concurrent misses wait
// on the same request, so the region services sharing one status document and
// its incidents do not multiply the downloads.
func (w *WPEngine) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := w.cached(target); ok {
		return result, nil
	}

	value, err, _ := w.group.Do(target, func() (any, error) {
		if result, ok := w.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := w.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		w.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (w *WPEngine) cached(target string) (fetchResult, bool) {
	if w.ttl <= 0 {
		return fetchResult{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	entry, ok := w.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if w.now().Sub(entry.fetched) >= w.ttl {
		delete(w.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (w *WPEngine) store(target string, body []byte, status int) {
	if w.ttl <= 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	for key, entry := range w.cache {
		if now.Sub(entry.fetched) >= w.ttl {
			delete(w.cache, key)
		}
	}
	w.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (w *WPEngine) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("wp-engine: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := w.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("wp-engine: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("wp-engine: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("wp-engine: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewWPEngine(nil))
}
