// Package ibm reads IBM Cloud's status page. One service is one region (or the
// global set of resources): its components are the resources offered in that
// region, and its incidents are the status entries that name the region.
package ibm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindIBM = "ibm"

const (
	defaultCacheTTL     = 90 * time.Second
	enhancedStatusPath  = "/status/getEnhancedStatus"
	incidentPage        = "https://cloud.ibm.com/status"
	incidentPageHistory = "https://cloud.ibm.com/status?query=%s&selected=history"
)

// IBM reports a resource's health through its status field when it carries one,
// and through active incidents otherwise. The status field is usually empty,
// which means normal.
var ibmStatusHealth = map[string]adapters.Health{
	"":                  adapters.HealthOK,
	"ok":                adapters.HealthOK,
	"normal":            adapters.HealthOK,
	"available":         adapters.HealthOK,
	"active":            adapters.HealthOK,
	"operational":       adapters.HealthOK,
	"degraded":          adapters.HealthDegraded,
	"warning":           adapters.HealthDegraded,
	"minor":             adapters.HealthDegraded,
	"partial":           adapters.HealthPartial,
	"partial_outage":    adapters.HealthPartial,
	"disrupted":         adapters.HealthPartial,
	"disruption":        adapters.HealthPartial,
	"major":             adapters.HealthMajor,
	"critical":          adapters.HealthMajor,
	"outage":            adapters.HealthMajor,
	"major_outage":      adapters.HealthMajor,
	"down":              adapters.HealthMajor,
	"maintenance":       adapters.HealthMaintenance,
	"under_maintenance": adapters.HealthMaintenance,
}

type IBM struct {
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

func NewIBM(client *http.Client) *IBM {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newIBM(client, defaultCacheTTL, time.Now)
}

func newIBM(client *http.Client, ttl time.Duration, now func() time.Time) *IBM {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &IBM{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (i *IBM) Kind() string { return KindIBM }

type enhancedDocument struct {
	Regions     map[string]regionGroup `json:"regions"`
	Resources   []resource             `json:"resources"`
	StatusItems []statusItem           `json:"statusItems"`
}

type regionGroup struct {
	Children      []string                `json:"children"`
	Locales       regionLocale            `json:"locales"`
	RegionLocales map[string]regionLocale `json:"regionLocales"`
}

type regionLocale struct {
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
}

type resource struct {
	ResourceID  string           `json:"resourceID"`
	DisplayName string           `json:"displayName"`
	Regions     []resourceRegion `json:"regions"`
}

type resourceRegion struct {
	RegionID string `json:"regionId"`
	Status   string `json:"status"`
}

type statusItem struct {
	ID               string    `json:"id"`
	RecordID         string    `json:"recordID"`
	RSSID            string    `json:"rssId"`
	Type             string    `json:"type"`
	State            string    `json:"state"`
	CompletionCode   string    `json:"completionCode"`
	Classification   string    `json:"classification"`
	ShortDescription string    `json:"shortDescription"`
	Name             string    `json:"name"`
	Regions          []string  `json:"regions"`
	ResourceIDs      []string  `json:"resourceIDs"`
	OutageStart      flexInt64 `json:"outageStart"`
	OutageEnd        flexInt64 `json:"outageEnd"`
	UpdateTime       flexInt64 `json:"updateTime"`
	DateRaw          flexInt64 `json:"dateRaw"`
	Sev              flexInt64 `json:"sev"`
	CreationTime     string    `json:"creationTime"`
}

// flexInt64 accepts the numbers IBM sends both as JSON numbers and as strings,
// with an empty string or null meaning absent.
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" {
		*f = 0
		return nil
	}
	raw = strings.Trim(raw, `"`)
	if raw == "" || raw == "null" {
		*f = 0
		return nil
	}
	if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
		*f = flexInt64(value)
		return nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fmt.Errorf("ibm: parse number %q: %w", raw, err)
	}
	*f = flexInt64(int64(value))
	return nil
}

func (i *IBM) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	region, err := regionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := apiBase(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	endpoint := base + enhancedStatusPath
	outcome, err := i.getCached(ctx, endpoint, "application/json", 16<<20)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}, err
		}
		return adapters.Report{}, err
	}

	var doc enhancedDocument
	if err := json.Unmarshal(outcome.body, &doc); err != nil {
		return adapters.Report{HTTPStatus: outcome.status},
			fmt.Errorf("ibm: decode %s: %w", endpoint, err)
	}

	key := strings.ToLower(region)
	if !doc.hasRegion(key) {
		return adapters.Report{HTTPStatus: outcome.status},
			fmt.Errorf("ibm: region %q is not in the status document", region)
	}

	type regionalResource struct {
		resource resource
		status   string
	}
	var selected []regionalResource
	for _, res := range doc.Resources {
		status, ok := regionStatus(res, key)
		if !ok {
			continue
		}
		selected = append(selected, regionalResource{resource: res, status: status})
	}
	if len(selected) == 0 {
		return adapters.Report{HTTPStatus: outcome.status},
			fmt.Errorf("ibm: region %q lists no services", region)
	}
	sort.SliceStable(selected, func(a, b int) bool {
		left := strings.ToLower(strings.TrimSpace(selected[a].resource.DisplayName))
		right := strings.ToLower(strings.TrimSpace(selected[b].resource.DisplayName))
		if left == right {
			return strings.ToLower(selected[a].resource.ResourceID) < strings.ToLower(selected[b].resource.ResourceID)
		}
		return left < right
	})

	regionEvents := doc.eventsForRegion(key)
	globalEffects, resourceEffects := activeEffects(regionEvents)

	rep := adapters.Report{
		PageID:            "cloud.ibm.com/status/" + key,
		FetchedAt:         i.now().UTC(),
		HTTPStatus:        outcome.status,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	statuses := make([]adapters.Health, 0, len(selected))
	for index, item := range selected {
		res := item.resource
		name := strings.TrimSpace(res.DisplayName)
		if name == "" {
			name = strings.TrimSpace(res.ResourceID)
		}
		health := statusHealth(item.status)
		for _, effect := range globalEffects {
			health = adapters.Worst(health, effect)
		}
		for _, effect := range resourceEffects[strings.ToLower(strings.TrimSpace(res.ResourceID))] {
			health = adapters.Worst(health, effect)
		}
		statuses = append(statuses, health)

		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: strings.TrimSpace(res.ResourceID),
			Name:     name,
			Position: index + 1,
			Status:   health,
		})
	}
	rep.Global = adapters.Worst(statuses...)

	rep.Incidents = incidentsFor(regionEvents, key)
	if updated := doc.sourceUpdatedAt(); !updated.IsZero() {
		rep.SourceUpdatedAt = updated
	}

	return rep, nil
}

func (d enhancedDocument) hasRegion(key string) bool {
	if key == "global" {
		return true
	}
	for _, group := range d.Regions {
		for _, child := range group.Children {
			if strings.EqualFold(strings.TrimSpace(child), key) {
				return true
			}
		}
	}
	for _, res := range d.Resources {
		for _, region := range res.Regions {
			if strings.EqualFold(strings.TrimSpace(region.RegionID), key) {
				return true
			}
		}
	}
	return false
}

func regionStatus(res resource, key string) (string, bool) {
	for _, region := range res.Regions {
		if strings.EqualFold(strings.TrimSpace(region.RegionID), key) {
			return region.Status, true
		}
	}
	return "", false
}

func (d enhancedDocument) eventsForRegion(key string) []statusItem {
	out := make([]statusItem, 0, len(d.StatusItems))
	for _, item := range d.StatusItems {
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		if kind != "incident" && kind != "maintenance" {
			continue
		}
		if !eventMatchesRegion(item, key) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func eventMatchesRegion(item statusItem, key string) bool {
	if len(item.Regions) == 0 {
		return true
	}
	for _, raw := range item.Regions {
		region := strings.ToLower(strings.TrimSpace(raw))
		if region == key {
			return true
		}
		if key != "global" && region == "global" {
			return true
		}
	}
	return false
}

func activeEffects(events []statusItem) ([]adapters.Health, map[string][]adapters.Health) {
	var global []adapters.Health
	byResource := map[string][]adapters.Health{}
	for _, item := range events {
		health, ok := activeEffect(item)
		if !ok {
			continue
		}
		if len(item.ResourceIDs) == 0 {
			global = append(global, health)
			continue
		}
		for _, raw := range item.ResourceIDs {
			id := strings.ToLower(strings.TrimSpace(raw))
			if id == "" {
				continue
			}
			byResource[id] = append(byResource[id], health)
		}
	}
	return global, byResource
}

func activeEffect(item statusItem) (adapters.Health, bool) {
	state := strings.ToLower(strings.TrimSpace(item.State))
	completion := strings.ToLower(strings.TrimSpace(item.CompletionCode))
	switch strings.ToLower(strings.TrimSpace(item.Type)) {
	case "incident":
		if state == "resolved" {
			return adapters.HealthOK, false
		}
		if strings.EqualFold(strings.TrimSpace(item.Classification), "potential-cie") {
			return adapters.HealthDegraded, true
		}
		return severityHealth(int(item.Sev)), true
	case "maintenance":
		if state != "in-progress" {
			return adapters.HealthOK, false
		}
		switch completion {
		case "successful", "failed", "cancelled":
			return adapters.HealthOK, false
		}
		return adapters.HealthMaintenance, true
	default:
		return adapters.HealthOK, false
	}
}

func severityHealth(sev int) adapters.Health {
	switch {
	case sev == 1:
		return adapters.HealthMajor
	case sev == 2:
		return adapters.HealthPartial
	default:
		return adapters.HealthDegraded
	}
}

func incidentsFor(events []statusItem, key string) []adapters.Incident {
	seen := make(map[string]bool, len(events))
	out := make([]adapters.Incident, 0, len(events))
	for index, item := range events {
		incident, ok := incidentOf(item, index, key)
		if !ok || seen[incident.SourceID] {
			continue
		}
		seen[incident.SourceID] = true
		out = append(out, incident)
	}
	sort.SliceStable(out, func(a, b int) bool {
		left, right := out[a].StartedAt, out[b].StartedAt
		if left.Equal(right) {
			return out[a].SourceID < out[b].SourceID
		}
		if left.IsZero() {
			return false
		}
		if right.IsZero() {
			return true
		}
		return left.After(right)
	})
	return out
}

func incidentOf(item statusItem, index int, region string) (adapters.Incident, bool) {
	kind := strings.ToLower(strings.TrimSpace(item.Type))
	state := strings.ToLower(strings.TrimSpace(item.State))
	id := strings.TrimSpace(item.ID)
	if id == "" {
		id = strings.TrimSpace(item.RecordID)
	}
	if id == "" {
		id = strings.TrimSpace(item.RSSID)
	}
	if id == "" {
		id = fmt.Sprintf("%s-%d-%d", kind, item.OutageStart, index)
	}

	name := strings.TrimSpace(item.ShortDescription)
	if name == "" {
		base := strings.TrimSpace(item.Name)
		if base == "" {
			base = "IBM Cloud"
		}
		if state == "resolved" {
			name = "RESOLVED: " + base
		} else {
			name = "ISSUE: " + base
		}
	}

	started := msTime(item.OutageStart)
	if started.IsZero() && strings.TrimSpace(item.CreationTime) != "" {
		if at, err := time.Parse(time.RFC3339, strings.TrimSpace(item.CreationTime)); err == nil {
			started = at.UTC()
		}
	}
	if started.IsZero() {
		started = msTime(item.UpdateTime)
	}
	if started.IsZero() {
		started = msTime(item.DateRaw)
	}

	status := "investigating"
	if kind == "maintenance" {
		switch state {
		case "in-progress":
			status = "in-progress"
		case "scheduled", "new":
			status = "scheduled"
		case "complete", "completed", "resolved":
			status = "resolved"
		}
	} else if state == "resolved" {
		status = "resolved"
	}

	var resolvedAt *time.Time
	if status == "resolved" {
		at := msTime(item.OutageEnd)
		if at.IsZero() {
			at = msTime(item.UpdateTime)
		}
		if !at.IsZero() {
			resolvedAt = &at
		}
	}

	impact := "maintenance"
	if kind == "incident" {
		switch int(item.Sev) {
		case 1:
			impact = "critical"
		case 2:
			impact = "major"
		default:
			impact = "minor"
		}
	}

	link := incidentPage
	if rawID := strings.TrimSpace(item.ID); rawID != "" {
		link = fmt.Sprintf(incidentPageHistory, url.QueryEscape(rawID))
	}

	return adapters.Incident{
		SourceID:   "ibm:" + id,
		Name:       name,
		Status:     status,
		Impact:     impact,
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        link,
	}, true
}

func msTime(value flexInt64) time.Time {
	ms := int64(value)
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func (d enhancedDocument) sourceUpdatedAt() time.Time {
	var latest time.Time
	for _, item := range d.StatusItems {
		at := msTime(item.UpdateTime)
		if at.After(latest) {
			latest = at
		}
	}
	return latest
}

func regionFor(target adapters.Target) (string, error) {
	if region := strings.TrimSpace(target.Endpoint); region != "" {
		return region, nil
	}
	parsed, err := url.Parse(strings.TrimSpace(target.URL))
	if err == nil {
		if region := strings.TrimSpace(parsed.Query().Get("region")); region != "" {
			return region, nil
		}
	}
	return "", fmt.Errorf("ibm: target %q names no region; set endpoint or a region query parameter", target.URL)
}

func apiBase(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("ibm: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("ibm: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func statusHealth(raw string) adapters.Health {
	key := strings.ToLower(strings.TrimSpace(raw))
	if health, ok := ibmStatusHealth[key]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// getCached fetches the one large status document once per TTL. Concurrent
// misses wait on the same request, so every region service shares one download.
func (i *IBM) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := i.cached(target); ok {
		return result, nil
	}
	value, err, _ := i.group.Do(target, func() (any, error) {
		if result, ok := i.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := i.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		i.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (i *IBM) cached(target string) (fetchResult, bool) {
	if i.ttl <= 0 {
		return fetchResult{}, false
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	entry, ok := i.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if i.now().Sub(entry.fetched) >= i.ttl {
		delete(i.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (i *IBM) store(target string, body []byte, status int) {
	if i.ttl <= 0 {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	now := i.now()
	for key, entry := range i.cache {
		if now.Sub(entry.fetched) >= i.ttl {
			delete(i.cache, key)
		}
	}
	i.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (i *IBM) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("ibm: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := i.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("ibm: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("ibm: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("ibm: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewIBM(nil))
}
