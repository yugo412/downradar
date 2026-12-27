// Package emailvalidation reads Email Validation LLC's published status
// metadata. The status page's live states and incidents are served as
// /status.json, the document the page itself loads, and the daily outage
// records behind its 90 day chart are served as /status/history.json. Only
// those published status files are read: the validation API is never called
// and no service is probed.
package emailvalidation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindEmailValidation = "emailvalidation"

const (
	defaultPage     = "https://email-validation.org/status/"
	statusPath      = "/status.json"
	historyPath     = "/status/history.json"
	defaultCacheTTL = 90 * time.Second
	// The page itself treats a status document older than this as unknown, so
	// a stalled publisher read the same way here.
	staleAfter = 15 * time.Minute
	pageID     = "email-validation.org"
)

var healthByState = map[string]adapters.Health{
	"operational":    adapters.HealthOK,
	"degraded":       adapters.HealthDegraded,
	"partial_outage": adapters.HealthPartial,
	"outage":         adapters.HealthMajor,
	"major_outage":   adapters.HealthMajor,
	"maintenance":    adapters.HealthMaintenance,
	"unknown":        adapters.HealthUnknown,
}

// The page lists these components in this order. Anything else the publisher
// adds later is humanised from its key and placed after them.
var componentOrder = []string{"website", "api", "bulk", "sign_in", "payments", "support"}

var componentLabels = map[string]string{
	"website":  "Website",
	"api":      "API",
	"bulk":     "Bulk processing",
	"sign_in":  "Sign-in",
	"payments": "Payments",
	"support":  "Support",
}

type EmailValidation struct {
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

func NewEmailValidation(client *http.Client) *EmailValidation {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newEmailValidation(client, defaultCacheTTL, time.Now)
}

func newEmailValidation(client *http.Client, ttl time.Duration, now func() time.Time) *EmailValidation {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &EmailValidation{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (e *EmailValidation) Kind() string { return KindEmailValidation }

type historyDocument struct {
	Available    bool                    `json:"available"`
	RecordedFrom string                  `json:"recorded_from"`
	Period       historyPeriod           `json:"period"`
	Components   map[string][]historyDay `json:"components"`
	Method       string                  `json:"method"`
}

type historyPeriod struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Days     int    `json:"days"`
	TimeZone string `json:"time_zone"`
}

type historyDay struct {
	Day             string `json:"day"`
	MeasuredMinutes int    `json:"measured_minutes"`
	OutageMinutes   int    `json:"outage_minutes"`
}

type statusDocument struct {
	Status     string            `json:"status"`
	Components map[string]string `json:"components"`
	UpdatedAt  string            `json:"updated_at"`
	Incidents  []statusIncident  `json:"incidents"`
}

type statusIncident struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Component  string `json:"component"`
	StartedAt  string `json:"started_at"`
	ResolvedAt string `json:"resolved_at"`
	Body       string `json:"body"`
}

func (e *EmailValidation) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	statusURL, historyURL, err := sourceURLs(t)
	if err != nil {
		return adapters.Report{}, err
	}

	historyBody, historyStatus, retryAfter, err := e.getCached(ctx, historyURL, "application/json", 1<<20)
	if err != nil {
		return adapters.Report{HTTPStatus: historyStatus, RetryAfter: retryAfter}, err
	}

	var history historyDocument
	if err := json.Unmarshal(historyBody, &history); err != nil {
		return adapters.Report{HTTPStatus: historyStatus, Raw: historyBody},
			fmt.Errorf("emailvalidation: decode %s: %w", historyURL, err)
	}
	if !history.Available {
		return adapters.Report{HTTPStatus: historyStatus, Raw: historyBody},
			fmt.Errorf("emailvalidation: %s says history is not available", historyURL)
	}
	if len(history.Components) == 0 {
		return adapters.Report{HTTPStatus: historyStatus, Raw: historyBody},
			fmt.Errorf("emailvalidation: %s lists no components", historyURL)
	}

	statusBody, status, retryAfter, err := e.getCached(ctx, statusURL, "application/json", 1<<20)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter}, err
	}

	var current statusDocument
	if err := json.Unmarshal(statusBody, &current); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: statusBody},
			fmt.Errorf("emailvalidation: decode %s: %w", statusURL, err)
	}
	if len(current.Components) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: statusBody},
			fmt.Errorf("emailvalidation: %s lists no components", statusURL)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(current.UpdatedAt))
	if err != nil {
		return adapters.Report{HTTPStatus: status, Raw: statusBody},
			fmt.Errorf("emailvalidation: %s has an invalid updated_at: %w", statusURL, err)
	}
	updatedAt = updatedAt.UTC()
	now := e.now().UTC()
	stale := now.Sub(updatedAt) > staleAfter

	rep := adapters.Report{
		PageID:            pageID,
		FetchedAt:         now,
		HTTPStatus:        status,
		SourceUpdatedAt:   updatedAt,
		Raw:               statusBody,
		ReplaceComponents: true,
	}

	keys := componentKeys(history.Components, current.Components)
	include := adapters.LowerSet(t.Include)
	statuses := make([]adapters.Health, 0, len(keys))
	for index, key := range keys {
		raw, present := current.Components[key]
		health := adapters.HealthUnknown
		if !stale && present {
			health = healthOf(raw)
		}
		statuses = append(statuses, health)

		name := componentLabel(key)
		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: "email-validation:" + key,
			Name:     name,
			Position: index + 1,
			Status:   health,
		})
	}

	rep.Global = adapters.Worst(statuses...)
	if !stale {
		if overall, ok := healthByState[normalizeState(current.Status)]; ok && overall.Severity() > rep.Global.Severity() {
			rep.Global = overall
		}
	} else {
		rep.Global = adapters.HealthUnknown
	}

	pageURL := strings.TrimRight(sourcePage(t), "/") + "/#incidents"
	for _, inc := range current.Incidents {
		item, ok := incidentOf(inc, pageURL)
		if !ok {
			continue
		}
		rep.Incidents = append(rep.Incidents, item)
	}

	return rep, nil
}

func sourcePage(t adapters.Target) string {
	raw := strings.TrimSpace(t.URL)
	if raw == "" {
		return defaultPage
	}
	return raw
}

func sourceURLs(t adapters.Target) (string, string, error) {
	raw := sourcePage(t)
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", "", fmt.Errorf("emailvalidation: target url %q has no scheme or host", raw)
	}
	origin := parsed.Scheme + "://" + parsed.Host
	return origin + statusPath, origin + historyPath, nil
}

func componentKeys(history map[string][]historyDay, current map[string]string) []string {
	present := make(map[string]bool, len(history)+len(current))
	for key := range history {
		present[key] = true
	}
	for key := range current {
		present[key] = true
	}

	out := make([]string, 0, len(present))
	seen := make(map[string]bool, len(present))
	for _, key := range componentOrder {
		if present[key] {
			out = append(out, key)
			seen[key] = true
		}
	}
	var rest []string
	for key := range present {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func componentLabel(key string) string {
	if label, ok := componentLabels[key]; ok {
		return label
	}
	parts := strings.FieldsFunc(key, func(r rune) bool { return r == '_' || r == '-' })
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	if len(parts) == 0 {
		return key
	}
	return strings.Join(parts, " ")
}

func normalizeState(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func healthOf(raw string) adapters.Health {
	if health, ok := healthByState[normalizeState(raw)]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func incidentOf(inc statusIncident, pageURL string) (adapters.Incident, bool) {
	id := strings.TrimSpace(inc.ID)
	title := strings.TrimSpace(inc.Title)
	if id == "" || title == "" {
		return adapters.Incident{}, false
	}
	started, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(inc.StartedAt))
	if err != nil {
		return adapters.Incident{}, false
	}

	item := adapters.Incident{
		SourceID:  "email-validation:" + id,
		Name:      title,
		Status:    strings.TrimSpace(inc.Status),
		StartedAt: started.UTC(),
		URL:       pageURL,
	}
	if component := strings.TrimSpace(inc.Component); component != "" {
		item.Impact = componentLabel(component)
	}
	if raw := strings.TrimSpace(inc.ResolvedAt); raw != "" {
		if resolved, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			at := resolved.UTC()
			item.ResolvedAt = &at
		}
	}
	return item, true
}

func (e *EmailValidation) getCached(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	if result, ok := e.cached(target); ok {
		return result.body, result.status, 0, nil
	}
	value, err, _ := e.group.Do(target, func() (any, error) {
		if result, ok := e.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := e.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		e.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return nil, fe.status, fe.retryAfter, fe.err
		}
		return nil, 0, 0, err
	}
	result := value.(fetchResult)
	return result.body, result.status, 0, nil
}

func (e *EmailValidation) cached(target string) (fetchResult, bool) {
	if e.ttl <= 0 {
		return fetchResult{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, ok := e.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if e.now().Sub(entry.fetched) >= e.ttl {
		delete(e.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (e *EmailValidation) store(target string, body []byte, status int) {
	if e.ttl <= 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	for key, entry := range e.cache {
		if now.Sub(entry.fetched) >= e.ttl {
			delete(e.cache, key)
		}
	}
	e.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (e *EmailValidation) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("emailvalidation: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("emailvalidation: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("emailvalidation: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("emailvalidation: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewEmailValidation(nil))
}
