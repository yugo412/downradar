// Package googleaistudio reads Google AI Studio's status page, which covers AI
// Studio and the Gemini API. The page is an Angular app whose incident history,
// including the current state, is loaded from a Google RPC endpoint. The page's
// public config names both that endpoint and the API key its own client sends,
// so the adapter reads the config and calls the RPC the same way the page does.
//
// The page has no component statuses of its own: it derives its state from the
// incident list. An incident without a resolved update is open, a major one
// makes the page a full outage and a moderate one a partial outage. The three
// service groups the page shows (API, Multimodal Live API and Google AI Studio)
// become the components, each derived from the open incidents that name it.
// The endpoint has no maintenance state, only incidents of either severity.
package googleaistudio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindGoogleAIStudio = "google-ai-studio"

const (
	defaultPageURL = "https://aistudio.google.com/status"
	pageID         = "aistudio.google.com/status"
	bodyLimit      = 8 << 20
	rpcMethod      = "/$rpc/google.internal.alkali.applications.makersuite.v1.MakerSuiteService/ListIncidentsHistory"
	// The page's config changes rarely, so it is cached for a day. An expired
	// config is refetched, and a stale one is kept only briefly while a refetch
	// is failing.
	configTTL        = 24 * time.Hour
	configStaleGrace = 5 * time.Minute
)

var configScript = regexp.MustCompile(`(?s)<script[^>]*type=["']application/json["'][^>]*>(.*?)</script>`)

var serviceNames = map[int]struct {
	id   string
	name string
}{
	1: {"gemini-api", "Gemini API"},
	2: {"multimodal-live-api", "Multimodal Live API"},
	3: {"google-ai-studio", "Google AI Studio"},
}

var serviceOrder = []int{1, 2, 3}

var severityImpact = map[int]string{
	1: "degraded",
	2: "major",
}

var updateStatus = map[int]string{
	1: "investigating",
	2: "identified",
	3: "monitoring",
	4: "resolved",
}

type GoogleAIStudio struct {
	client *http.Client

	mu       sync.Mutex
	config   pageConfig
	configAt time.Time
	// now and ttl are fields so tests can move the clock and shorten the
	// cache without waiting a day.
	now        func() time.Time
	ttl        time.Duration
	staleGrace time.Duration
}

func NewGoogleAIStudio(client *http.Client) *GoogleAIStudio {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &GoogleAIStudio{
		client:     client,
		now:        time.Now,
		ttl:        configTTL,
		staleGrace: configStaleGrace,
	}
}

func (g *GoogleAIStudio) Kind() string { return KindGoogleAIStudio }

type pageConfig struct {
	rpcBase string
	apiKey  string
}

type incident struct {
	id       string
	name     string
	severity int
	services []int
	updates  []update
}

type update struct {
	status int
	at     time.Time
}

func (g *GoogleAIStudio) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	page, err := targetPage(t)
	if err != nil {
		return adapters.Report{}, err
	}

	config, pageStatus, pageRetry, err := g.configFor(ctx, page)
	if err != nil {
		return adapters.Report{HTTPStatus: pageStatus, RetryAfter: pageRetry}, err
	}

	parsed, _ := url.Parse(page)
	origin := parsed.Scheme + "://" + parsed.Host
	rpcURL := strings.TrimRight(config.rpcBase, "/") + rpcMethod
	body, status, retryAfter, err := g.rpc(ctx, rpcURL, origin, page, config.apiKey)
	if err != nil && retryableConfigStatus(status) {
		// The cached key or RPC host may have rotated. Drop the cached config
		// and try once more with a freshly read page before failing the poll.
		g.invalidateConfig()
		config, _, _, configErr := g.configFor(ctx, page)
		if configErr != nil {
			return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
		}
		rpcURL = strings.TrimRight(config.rpcBase, "/") + rpcMethod
		body, status, retryAfter, err = g.rpc(ctx, rpcURL, origin, page, config.apiKey)
	}
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	items, err := parseIncidents(body)
	if err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body}, err
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		PageID:            pageID,
		ReplaceComponents: true,
	}

	active := make([]incident, 0, len(items))
	serviceStatus := make(map[int]adapters.Health, len(serviceOrder))
	var latestUpdate time.Time

	for _, item := range items {
		resolvedAt, resolved, started, latest := timesOf(item)
		statusText, impact := incidentState(item, resolved)
		rep.Incidents = append(rep.Incidents, adapters.Incident{
			SourceID:   item.id,
			Name:       incidentName(item),
			Status:     statusText,
			Impact:     impact,
			StartedAt:  started,
			ResolvedAt: resolvedAt,
			URL:        page,
		})
		if latest.After(latestUpdate) {
			latestUpdate = latest
		}
		if resolved {
			continue
		}
		active = append(active, item)
		for _, service := range item.services {
			if _, ok := serviceNames[service]; !ok {
				continue
			}
			health := adapters.HealthPartial
			if item.severity == 2 {
				health = adapters.HealthMajor
			}
			if current, exists := serviceStatus[service]; !exists || health.Severity() > current.Severity() {
				serviceStatus[service] = health
			}
		}
	}
	if !latestUpdate.IsZero() {
		rep.SourceUpdatedAt = latestUpdate
	}

	switch {
	case len(active) == 0:
		rep.Global = adapters.HealthOK
	case hasMajor(active):
		rep.Global = adapters.HealthMajor
	default:
		rep.Global = adapters.HealthPartial
	}

	include := adapters.LowerSet(t.Include)
	for position, id := range serviceOrder {
		entry := serviceNames[id]
		health := adapters.HealthOK
		if current, ok := serviceStatus[id]; ok {
			health = current
		}
		if len(include) > 0 && !include[strings.ToLower(entry.id)] && !include[strings.ToLower(entry.name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: entry.id,
			Name:     entry.name,
			Position: position + 1,
			Status:   health,
		})
	}

	sort.SliceStable(rep.Incidents, func(i, j int) bool {
		a, b := rep.Incidents[i], rep.Incidents[j]
		if a.StartedAt.Equal(b.StartedAt) {
			return a.SourceID < b.SourceID
		}
		return a.StartedAt.After(b.StartedAt)
	})

	return rep, nil
}

func retryableConfigStatus(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusUnauthorized || status == http.StatusForbidden
}

// configFor returns the page's RPC config, reading the page only when the cache
// is empty or past its TTL. If a refetch fails after expiry, a stale config is
// kept for a short grace period so a transient page error does not fail the
// poll while the last known config is still valid.
func (g *GoogleAIStudio) configFor(ctx context.Context, page string) (pageConfig, int, time.Duration, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.now()
	cached := g.config.rpcBase != "" && g.config.apiKey != ""
	if cached && now.Sub(g.configAt) < g.ttl {
		return g.config, 0, 0, nil
	}

	body, status, retryAfter, err := g.get(ctx, page, "text/html")
	if err == nil {
		var config pageConfig
		config, err = readConfig(body)
		if err == nil {
			g.config = config
			g.configAt = now
			return config, status, 0, nil
		}
	}
	if cached && now.Sub(g.configAt) <= g.ttl+g.staleGrace {
		return g.config, 0, 0, nil
	}
	return pageConfig{}, status, retryAfter, err
}

func (g *GoogleAIStudio) invalidateConfig() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.config = pageConfig{}
	g.configAt = time.Time{}
}

func targetPage(t adapters.Target) (string, error) {
	raw := strings.TrimSpace(t.URL)
	if raw == "" {
		raw = defaultPageURL
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("google-ai-studio: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("google-ai-studio: target url %q has no scheme or host", raw)
	}
	return parsed.String(), nil
}

func readConfig(body []byte) (pageConfig, error) {
	for _, match := range configScript.FindAllSubmatch(body, -1) {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(match[1], &fields); err != nil {
			continue
		}
		var base, key string
		if err := json.Unmarshal(fields["CoJqbf"], &base); err != nil || strings.TrimSpace(base) == "" {
			continue
		}
		if err := json.Unmarshal(fields["WIu0Nc"], &key); err != nil || strings.TrimSpace(key) == "" {
			continue
		}
		parsed, err := url.Parse(strings.TrimSpace(base))
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			continue
		}
		return pageConfig{rpcBase: strings.TrimSpace(base), apiKey: strings.TrimSpace(key)}, nil
	}
	return pageConfig{}, fmt.Errorf("google-ai-studio: page has no RPC config")
}

func parseIncidents(body []byte) ([]incident, error) {
	var top []json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("google-ai-studio: decode incident response: %w", err)
	}
	if len(top) == 0 || isNull(top[0]) {
		return nil, nil
	}

	var outer []json.RawMessage
	if err := json.Unmarshal(top[0], &outer); err != nil {
		return nil, fmt.Errorf("google-ai-studio: decode incident response: %w", err)
	}
	if len(outer) == 0 || isNull(outer[0]) {
		return nil, nil
	}

	var list []json.RawMessage
	if err := json.Unmarshal(outer[0], &list); err != nil {
		return nil, fmt.Errorf("google-ai-studio: decode incident list: %w", err)
	}

	out := make([]incident, 0, len(list))
	for _, raw := range list {
		item, ok := parseIncident(raw)
		if ok {
			out = append(out, item)
		}
	}
	return out, nil
}

func parseIncident(raw json.RawMessage) (incident, bool) {
	var fields []json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) < 3 {
		return incident{}, false
	}
	id := stringAt(fields, 0)
	if id == "" {
		return incident{}, false
	}
	item := incident{
		id:       id,
		name:     stringAt(fields, 1),
		severity: intAt(fields, 2),
		services: intListAt(fields, 5),
	}
	if primary := intAt(fields, 4); primary != 0 && len(item.services) == 0 {
		item.services = []int{primary}
	}

	if len(fields) > 3 {
		var updates []json.RawMessage
		if json.Unmarshal(fields[3], &updates) == nil {
			for _, rawUpdate := range updates {
				item.updates = append(item.updates, parseUpdate(rawUpdate))
			}
		}
	}
	return item, true
}

func parseUpdate(raw json.RawMessage) update {
	var fields []json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return update{}
	}
	return update{
		status: intAt(fields, 0),
		at:     updateTime(fields),
	}
}

func updateTime(fields []json.RawMessage) time.Time {
	if len(fields) > 2 && !isNull(fields[2]) {
		var stamp []json.RawMessage
		if json.Unmarshal(fields[2], &stamp) == nil && len(stamp) > 0 {
			seconds := int64At(stamp, 0)
			if seconds > 0 {
				return time.Unix(seconds, 0).UTC()
			}
		}
	}
	if len(fields) > 1 {
		raw := stringAt(fields, 1)
		if at, err := time.Parse("2006-01-02 15:04", raw); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func timesOf(item incident) (resolvedAt *time.Time, resolved bool, started, latest time.Time) {
	for _, upd := range item.updates {
		if !upd.at.IsZero() {
			if started.IsZero() || upd.at.Before(started) {
				started = upd.at
			}
			if latest.IsZero() || upd.at.After(latest) {
				latest = upd.at
			}
		}
		if upd.status == 4 {
			resolved = true
			if !upd.at.IsZero() && (resolvedAt == nil || upd.at.After(*resolvedAt)) {
				at := upd.at
				resolvedAt = &at
			}
		}
	}
	if resolved && resolvedAt == nil {
		if !latest.IsZero() {
			at := latest
			resolvedAt = &at
		} else if !started.IsZero() {
			at := started
			resolvedAt = &at
		}
	}
	return resolvedAt, resolved, started, latest
}

func incidentState(item incident, resolved bool) (string, string) {
	impact := severityImpact[item.severity]
	if resolved {
		return "resolved", impact
	}
	latest := -1
	for i, upd := range item.updates {
		if latest == -1 || newerUpdate(upd, item.updates[latest]) {
			latest = i
		}
	}
	if latest >= 0 {
		if status := updateStatus[item.updates[latest].status]; status != "" && status != "resolved" {
			return status, impact
		}
	}
	// An update without a state of its own keeps the state before it.
	prior := -1
	for i, upd := range item.updates {
		status := updateStatus[upd.status]
		if status == "" || status == "resolved" {
			continue
		}
		if prior == -1 || newerUpdate(upd, item.updates[prior]) {
			prior = i
		}
	}
	if prior >= 0 {
		return updateStatus[item.updates[prior].status], impact
	}
	return "investigating", impact
}

func newerUpdate(candidate, current update) bool {
	switch {
	case candidate.at.IsZero() && current.at.IsZero():
		return true
	case candidate.at.IsZero():
		return false
	case current.at.IsZero():
		return true
	case candidate.at.After(current.at):
		return true
	case candidate.at.Equal(current.at):
		return true
	default:
		return false
	}
}

func incidentName(item incident) string {
	if name := strings.TrimSpace(item.name); name != "" {
		return name
	}
	return "Google AI Studio incident"
}

func hasMajor(items []incident) bool {
	for _, item := range items {
		if item.severity == 2 {
			return true
		}
	}
	return false
}

func (g *GoogleAIStudio) get(ctx context.Context, target, accept string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("google-ai-studio: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("google-ai-studio: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("google-ai-studio: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("google-ai-studio: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func (g *GoogleAIStudio) rpc(ctx context.Context, target, origin, referer, apiKey string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader([]byte("[]")))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("google-ai-studio: build RPC request: %w", err)
	}
	req.Header.Set("Accept", "application/json+protobuf")
	req.Header.Set("Content-Type", "application/json+protobuf")
	req.Header.Set("X-User-Agent", "grpc-web-javascript/0.1")
	req.Header.Set("X-Goog-Api-Key", apiKey)
	req.Header.Set("X-Goog-AuthUser", "0")
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", referer)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("google-ai-studio: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("google-ai-studio: read RPC body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("google-ai-studio: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func isNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

func stringAt(fields []json.RawMessage, index int) string {
	if index >= len(fields) {
		return ""
	}
	var value string
	if err := json.Unmarshal(fields[index], &value); err != nil {
		return ""
	}
	return value
}

func intAt(fields []json.RawMessage, index int) int {
	if index >= len(fields) {
		return 0
	}
	return parseInt(fields[index])
}

func int64At(fields []json.RawMessage, index int) int64 {
	if index >= len(fields) {
		return 0
	}
	return parseInt64(fields[index])
}

func intListAt(fields []json.RawMessage, index int) []int {
	if index >= len(fields) {
		return nil
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(fields[index], &raw); err != nil {
		return nil
	}
	out := make([]int, 0, len(raw))
	for _, entry := range raw {
		if value := parseInt(entry); value != 0 {
			out = append(out, value)
		}
	}
	return out
}

func parseInt(raw json.RawMessage) int {
	return int(parseInt64(raw))
}

func parseInt64(raw json.RawMessage) int64 {
	var number int64
	if err := json.Unmarshal(raw, &number); err == nil {
		return number
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil {
			return parsed
		}
	}
	var float float64
	if err := json.Unmarshal(raw, &float); err == nil {
		return int64(float)
	}
	return 0
}

func init() {
	adapters.Register(NewGoogleAIStudio(nil))
}
