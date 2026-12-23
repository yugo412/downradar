// Package salesforce reads Salesforce's Trust status. One service is one
// location (NA, EMEA or APAC): its components are the active products that
// have instances there, and its incidents are the active incidents that name
// an instance in that location or affect every location. The product catalog
// and instance membership change rarely, while the instance statuses and
// incidents are read on every poll.
package salesforce

import (
	"context"
	"encoding/json"
	"errors"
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

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindSalesforce = "salesforce"

const (
	defaultAPIBase   = "https://api.status.salesforce.com/v1"
	statusRoot       = "https://status.salesforce.com"
	defaultCacheTTL  = 90 * time.Second
	catalogCacheTTL  = 15 * time.Minute
	productsPath     = "/products"
	previewPath      = "/instances/status/preview?statusOnly=true"
	activeIncidents  = "/incidents/active"
	productsLimit    = 2 << 20
	productLimit     = 4 << 20
	previewLimit     = 16 << 20
	incidentsLimit   = 4 << 20
	defaultUserAgent = adapters.UserAgent
)

// Salesforce's instance status names the most severe ongoing event, and says
// whether it touches a core service. A major core incident takes the instance
// down, a minor one degrades it, and a non core incident only affects one
// feature. Maintenance is its own state either way.
var salesforceHealth = map[string]adapters.Health{
	"OK":                     adapters.HealthOK,
	"MAJOR_INCIDENT_CORE":    adapters.HealthMajor,
	"MINOR_INCIDENT_CORE":    adapters.HealthPartial,
	"MAINTENANCE_CORE":       adapters.HealthMaintenance,
	"MAJOR_INCIDENT_NONCORE": adapters.HealthDegraded,
	"MINOR_INCIDENT_NONCORE": adapters.HealthDegraded,
	"MAINTENANCE_NONCORE":    adapters.HealthMaintenance,
}

var (
	camelBoundary   = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	digitBoundary   = regexp.MustCompile(`([A-Za-z])([0-9])`)
	acronymBoundary = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
)

type Salesforce struct {
	client *http.Client
	api    string

	ttl        time.Duration
	catalogTTL time.Duration
	now        func() time.Time
	mu         sync.Mutex
	cache      map[string]cachedResponse
	group      singleflight.Group
}

type cachedResponse struct {
	body      []byte
	status    int
	expiresAt time.Time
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

func NewSalesforce(client *http.Client) *Salesforce {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newSalesforce(client, defaultAPIBase, defaultCacheTTL, catalogCacheTTL, time.Now)
}

func newSalesforce(client *http.Client, api string, ttl, catalogTTL time.Duration, now func() time.Time) *Salesforce {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Salesforce{
		client:     client,
		api:        strings.TrimRight(api, "/"),
		ttl:        ttl,
		catalogTTL: catalogTTL,
		now:        now,
		cache:      map[string]cachedResponse{},
	}
}

func (s *Salesforce) Kind() string { return KindSalesforce }

type product struct {
	Key             string `json:"key"`
	Name            string `json:"name"`
	AltDisplayName  string `json:"altDisplayName"`
	Order           int    `json:"order"`
	IsActive        bool   `json:"isActive"`
	ProductCategory struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"productCategory"`
}

type productDetail struct {
	Key       string     `json:"key"`
	Instances []instance `json:"Instances"`
}

type instance struct {
	Key         string `json:"key"`
	Location    string `json:"location"`
	Status      string `json:"status"`
	UpdatedAt   string `json:"updatedAt"`
	Environment string `json:"environment"`
}

type incident struct {
	ID           int64    `json:"id"`
	Status       string   `json:"status"`
	Type         string   `json:"type"`
	CreatedAt    string   `json:"createdAt"`
	IsCore       bool     `json:"isCore"`
	AffectsAll   bool     `json:"affectsAll"`
	ServiceKeys  []string `json:"serviceKeys"`
	InstanceKeys []string `json:"instanceKeys"`
	Impacts      []struct {
		StartTime string `json:"startTime"`
		EndTime   string `json:"endTime"`
		Severity  string `json:"severity"`
		Type      string `json:"type"`
	} `json:"IncidentImpacts"`
}

func (s *Salesforce) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	location, err := locationFor(t)
	if err != nil {
		return adapters.Report{}, err
	}

	previewURL := s.api + previewPath
	previewOutcome, err := s.getCached(ctx, previewURL, s.ttl, previewLimit)
	if err != nil {
		return s.reportError(err), err
	}
	var instances []instance
	if err := json.Unmarshal(previewOutcome.body, &instances); err != nil {
		return adapters.Report{HTTPStatus: previewOutcome.status, Raw: previewOutcome.body},
			fmt.Errorf("salesforce: decode instance statuses: %w", err)
	}

	statusByKey := make(map[string]adapters.Health, len(instances))
	locationByKey := make(map[string]string, len(instances))
	found := false
	for _, item := range instances {
		key := strings.TrimSpace(item.Key)
		if key == "" {
			continue
		}
		statusByKey[key] = healthOf(item.Status)
		locationByKey[key] = strings.ToUpper(strings.TrimSpace(item.Location))
		if locationByKey[key] == location {
			found = true
		}
	}
	if !found {
		return adapters.Report{HTTPStatus: previewOutcome.status, Raw: previewOutcome.body},
			fmt.Errorf("salesforce: endpoint %q is not a location in the status document", location)
	}

	productsOutcome, err := s.getCached(ctx, s.api+productsPath, s.catalogTTL, productsLimit)
	if err != nil {
		return s.reportError(err), err
	}
	var products []product
	if err := json.Unmarshal(productsOutcome.body, &products); err != nil {
		return adapters.Report{HTTPStatus: productsOutcome.status, Raw: productsOutcome.body},
			fmt.Errorf("salesforce: decode products: %w", err)
	}

	type rankedComponent struct {
		component adapters.ComponentStatus
		order     int
	}
	ranked := make([]rankedComponent, 0, len(products))
	for _, p := range products {
		if !p.IsActive {
			continue
		}
		key := strings.TrimSpace(p.Key)
		if key == "" {
			continue
		}
		detailOutcome, err := s.getCached(ctx, s.api+productsPath+"/"+url.PathEscape(key), s.catalogTTL, productLimit)
		if err != nil {
			return s.reportError(err), err
		}
		var detail productDetail
		if err := json.Unmarshal(detailOutcome.body, &detail); err != nil {
			return adapters.Report{HTTPStatus: detailOutcome.status, Raw: detailOutcome.body},
				fmt.Errorf("salesforce: decode product %s: %w", key, err)
		}
		health, ok := productHealth(detail.Instances, location, statusByKey)
		if !ok {
			continue
		}
		ranked = append(ranked, rankedComponent{
			component: adapters.ComponentStatus{
				SourceID: key,
				Name:     productName(p),
				Group:    strings.TrimSpace(p.ProductCategory.Name),
				Status:   health,
			},
			order: p.Order,
		})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].order == ranked[j].order {
			return ranked[i].component.SourceID < ranked[j].component.SourceID
		}
		return ranked[i].order < ranked[j].order
	})

	rep := adapters.Report{
		PageID:            "status.salesforce.com/" + location,
		FetchedAt:         s.now().UTC(),
		HTTPStatus:        previewOutcome.status,
		Raw:               previewOutcome.body,
		ReplaceComponents: true,
	}
	for i, item := range ranked {
		component := item.component
		component.Position = i + 1
		rep.Components = append(rep.Components, component)
	}

	regionStatuses := make([]adapters.Health, 0, len(instances))
	for _, item := range instances {
		if locationByKey[strings.TrimSpace(item.Key)] == location {
			regionStatuses = append(regionStatuses, healthOf(item.Status))
		}
	}
	rep.Global = adapters.Worst(regionStatuses...)

	incidentsURL := s.api + activeIncidents
	if outcome, incErr := s.getCached(ctx, incidentsURL, s.ttl, incidentsLimit); incErr == nil {
		var active []incident
		if jsonErr := json.Unmarshal(outcome.body, &active); jsonErr == nil {
			for _, item := range active {
				if !incidentMatches(item, location, locationByKey) {
					continue
				}
				converted, ok := incidentOf(item)
				if ok {
					rep.Incidents = append(rep.Incidents, converted)
				}
			}
		}
	}

	return rep, nil
}

// productHealth is the worst status among the product's instances in one
// location. A product with no instance there is left out of that location's
// component list.
func productHealth(instances []instance, location string, statusByKey map[string]adapters.Health) (adapters.Health, bool) {
	var statuses []adapters.Health
	for _, item := range instances {
		if strings.ToUpper(strings.TrimSpace(item.Location)) != location {
			continue
		}
		key := strings.TrimSpace(item.Key)
		health, ok := statusByKey[key]
		if !ok {
			health = healthOf(item.Status)
		}
		statuses = append(statuses, health)
	}
	if len(statuses) == 0 {
		return adapters.HealthOK, false
	}
	return adapters.Worst(statuses...), true
}

func productName(p product) string {
	for _, value := range []string{p.Name, p.AltDisplayName, p.Key} {
		if name := strings.TrimSpace(value); name != "" {
			return name
		}
	}
	return "Salesforce product"
}

func healthOf(raw string) adapters.Health {
	if health, ok := salesforceHealth[strings.ToUpper(strings.TrimSpace(raw))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func incidentMatches(item incident, location string, locationByKey map[string]string) bool {
	if item.AffectsAll {
		return true
	}
	for _, key := range item.InstanceKeys {
		if locationByKey[strings.TrimSpace(key)] == location {
			return true
		}
	}
	return false
}

func incidentOf(item incident) (adapters.Incident, bool) {
	status := incidentStatus(item.Status)
	if status == "" || status == "resolved" {
		return adapters.Incident{}, false
	}
	out := adapters.Incident{
		SourceID: strconv.FormatInt(item.ID, 10),
		Name:     incidentName(item),
		Status:   status,
		Impact:   incidentImpact(item),
		URL:      statusRoot + "/incidents/" + strconv.FormatInt(item.ID, 10),
	}
	if at := incidentStart(item); !at.IsZero() {
		out.StartedAt = at
	}
	return out, true
}

func incidentName(item incident) string {
	name := "Salesforce"
	if len(item.ServiceKeys) > 0 {
		if label := humanizeKey(item.ServiceKeys[0]); label != "" {
			name = label
		}
		if len(item.ServiceKeys) > 1 {
			name += fmt.Sprintf(" (+%d more)", len(item.ServiceKeys)-1)
		}
	}
	kind := strings.ToLower(strings.TrimSpace(item.Type))
	if kind == "" {
		kind = "incident"
	}
	return name + " " + kind
}

func incidentImpact(item incident) string {
	impact := ""
	for _, entry := range item.Impacts {
		switch strings.ToLower(strings.TrimSpace(entry.Severity)) {
		case "critical", "major":
			return "major"
		case "minor", "moderate":
			impact = "degraded"
		case "maintenance":
			impact = "maintenance"
		}
	}
	if impact != "" {
		return impact
	}
	if strings.Contains(strings.ToLower(item.Type), "disruption") {
		return "major"
	}
	return "degraded"
}

func incidentStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "resolved":
		return "resolved"
	case "monitoring":
		return "monitoring"
	case "identified":
		return "identified"
	case "investigating":
		return "investigating"
	case "in progress", "in_progress":
		return "in_progress"
	case "scheduled":
		return "scheduled"
	}
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), " ", "_")
}

func incidentStart(item incident) time.Time {
	var earliest time.Time
	for _, entry := range item.Impacts {
		at := parseTime(entry.StartTime)
		if at.IsZero() {
			continue
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	if earliest.IsZero() {
		return parseTime(item.CreatedAt)
	}
	return earliest
}

func parseTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if at, err := time.Parse(time.RFC3339, raw); err == nil {
		return at.UTC()
	}
	if at, err := time.Parse("2006-01-02T15:04:05.000Z", raw); err == nil {
		return at.UTC()
	}
	return time.Time{}
}

// humanizeKey turns an API key such as Customer360Audiences or coreService into
// words, so an incident title can name the service it touches.
func humanizeKey(key string) string {
	value := strings.TrimSpace(key)
	if value == "" {
		return ""
	}
	value = strings.NewReplacer("_", " ", "-", " ").Replace(value)
	value = camelBoundary.ReplaceAllString(value, "$1 $2")
	value = digitBoundary.ReplaceAllString(value, "$1 $2")
	value = acronymBoundary.ReplaceAllString(value, "$1 $2")
	words := strings.Fields(value)
	for i, word := range words {
		if word == strings.ToUpper(word) && len([]rune(word)) > 1 {
			continue
		}
		runes := []rune(word)
		words[i] = strings.ToUpper(string(runes[0])) + string(runes[1:])
	}
	return strings.Join(words, " ")
}

// locationFor reads the location code from the target endpoint. A region query
// parameter on the url is a fallback so a target without an endpoint still
// works.
func locationFor(t adapters.Target) (string, error) {
	location := strings.TrimSpace(t.Endpoint)
	if location == "" {
		if parsed, err := url.Parse(strings.TrimSpace(t.URL)); err == nil {
			location = strings.TrimSpace(parsed.Query().Get("region"))
			if location == "" {
				location = strings.TrimSpace(parsed.Query().Get("location"))
			}
		}
	}
	if location == "" {
		return "", fmt.Errorf("salesforce: target %q names no location; set endpoint to NA, EMEA or APAC", t.URL)
	}
	return strings.ToUpper(location), nil
}

func (s *Salesforce) reportError(err error) adapters.Report {
	var fe *fetchError
	if errors.As(err, &fe) {
		return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}
	}
	return adapters.Report{}
}

// getCached fetches a URL once per TTL. Concurrent misses wait on the same
// request, so the three location services share the product catalog, the
// instance status document and the active incidents list.
func (s *Salesforce) getCached(ctx context.Context, target string, ttl time.Duration, limit int64) (fetchResult, error) {
	if result, ok := s.cached(target, ttl); ok {
		return result, nil
	}
	value, err, _ := s.group.Do(target, func() (any, error) {
		if result, ok := s.cached(target, ttl); ok {
			return result, nil
		}
		body, status, retryAfter, err := s.get(ctx, target, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		s.store(target, ttl, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (s *Salesforce) cached(target string, ttl time.Duration) (fetchResult, bool) {
	if ttl <= 0 {
		return fetchResult{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if !s.now().Before(entry.expiresAt) {
		delete(s.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (s *Salesforce) store(target string, ttl time.Duration, body []byte, status int) {
	if ttl <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for key, entry := range s.cache {
		if !now.Before(entry.expiresAt) {
			delete(s.cache, key)
		}
	}
	s.cache[target] = cachedResponse{body: body, status: status, expiresAt: now.Add(ttl)}
}

func (s *Salesforce) get(ctx context.Context, target string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("salesforce: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("salesforce: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("salesforce: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("salesforce: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewSalesforce(nil))
}
