// Package sap reads SAP's Trust Center cloud service status. One service is one
// data center: its components are the products offered there, grouped by the
// SAP solution that owns them, and its incidents are the events SAP records
// against those products in that data center.
package sap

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

const KindSAP = "sap"

const (
	defaultCacheTTL = 90 * time.Second
	productsPath    = "/bin/sapdxc/proxy.ctcsl.products.json"
	incidentPage    = "https://www.sap.com/about/trust-center/cloud-service-status.html"
	// SAP's CDN refuses the shared downradar user agent on the Trust Center
	// API, so this one keeps a curl compatible prefix and still names us.
	userAgent = "curl/8.5.0 (+https://downradar.info; status aggregator)"
)

// SAP records an event as X (Disruption, users may lose access) or I (Service
// Degradation, slower responses). An event that affects fewer than 90 percent
// of the tenants in a data center is shown as a partial disruption or a
// partial degradation; a degradation stays degraded whether it is partial or
// not.
var eventImpact = map[string]string{
	"X": "major",
	"I": "degraded",
}

type SAP struct {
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

func NewSAP(client *http.Client) *SAP {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newSAP(client, defaultCacheTTL, time.Now)
}

func newSAP(client *http.Client, ttl time.Duration, now func() time.Time) *SAP {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &SAP{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (s *SAP) Kind() string { return KindSAP }

type document struct {
	Solutions   []solution   `json:"solutions"`
	DataCenters []dataCenter `json:"dataCenters"`
	LastUpdated string       `json:"lastUpdated"`
}

type solution struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	PortfolioCategory string    `json:"portfolioCategory"`
	Products          []product `json:"products"`
}

type product struct {
	Name        string              `json:"name"`
	DataCenters []productDataCenter `json:"dataCenters"`
}

type productDataCenter struct {
	ID            string  `json:"id"`
	Events        []event `json:"events"`
	IsProspective bool    `json:"isProspective"`
}

type event struct {
	AffectedTenants flexibleString `json:"affectedTenants"`
	Begin           string         `json:"begin"`
	End             string         `json:"end"`
	Status          string         `json:"status"`
	Type            string         `json:"type"`
}

type dataCenter struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	CountryCode string `json:"countryCode"`
}

// flexibleString accepts the numbers and strings SAP sends for a field.
type flexibleString string

func (f *flexibleString) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" {
		*f = ""
		return nil
	}
	if raw[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*f = flexibleString(value)
		return nil
	}
	*f = flexibleString(strings.Trim(raw, `"`))
	return nil
}

func (s *SAP) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	code, err := dataCenterFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	target, err := productsURL(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	outcome, err := s.getCached(ctx, target, "application/json", 16<<20)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}, err
		}
		return adapters.Report{}, err
	}

	var doc document
	if err := json.Unmarshal(outcome.body, &doc); err != nil {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("sap: decode %s: %w", target, err)
	}
	if len(doc.Solutions) == 0 {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("sap: %s lists no solutions", target)
	}

	name := dataCenterName(doc.DataCenters, code)
	components, incidents, ok := dataCenterReport(doc, code)
	if !ok {
		if name == "" {
			return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
				fmt.Errorf("sap: data center %q is not in the status document", code)
		}
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("sap: data center %q lists no products", code)
	}

	rep := adapters.Report{
		PageID:            "sap.com/" + strings.ToLower(code),
		FetchedAt:         s.now().UTC(),
		SourceUpdatedAt:   parseTime(doc.LastUpdated),
		HTTPStatus:        outcome.status,
		Raw:               outcome.body,
		ReplaceComponents: true,
		Incidents:         incidents,
	}

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	for _, component := range components {
		statuses = append(statuses, component.Status)
		if len(include) > 0 && !include[strings.ToLower(component.Name)] {
			continue
		}
		rep.Components = append(rep.Components, component)
	}
	rep.Global = adapters.Worst(statuses...)

	return rep, nil
}

// dataCenterReport builds the components and incidents for one data center.
// The bool is false when no product is deployed there.
func dataCenterReport(doc document, code string) ([]adapters.ComponentStatus, []adapters.Incident, bool) {
	solutions := append([]solution(nil), doc.Solutions...)
	sort.SliceStable(solutions, func(i, j int) bool {
		return strings.ToLower(solutions[i].Name) < strings.ToLower(solutions[j].Name)
	})

	var components []adapters.ComponentStatus
	var incidents []adapters.Incident
	seenIncidents := map[string]bool{}
	position := 0
	found := false

	for _, sol := range solutions {
		products := append([]product(nil), sol.Products...)
		sort.SliceStable(products, func(i, j int) bool {
			return strings.ToLower(products[i].Name) < strings.ToLower(products[j].Name)
		})

		occurrences := map[string]int{}
		for _, prod := range products {
			dc, ok := findDataCenter(prod.DataCenters, code)
			if !ok {
				continue
			}
			found = true

			key := strings.ToLower(strings.TrimSpace(prod.Name))
			occurrences[key]++
			display := strings.TrimSpace(prod.Name)
			sourceID := strings.TrimSpace(sol.ID) + ":" + display
			if occurrences[key] > 1 {
				display = fmt.Sprintf("%s (%d)", display, occurrences[key])
				sourceID = fmt.Sprintf("%s#%d", sourceID, occurrences[key])
			}
			if display == "" {
				display = code
			}

			health := activeHealth(dc.Events)
			position++
			components = append(components, adapters.ComponentStatus{
				SourceID: sourceID,
				Name:     display,
				Group:    strings.TrimSpace(sol.Name),
				Position: position,
				Status:   health,
			})

			for _, ev := range dc.Events {
				incident, ok := eventIncident(ev, display, sourceID, sol.ID, code)
				if !ok || seenIncidents[incident.SourceID] {
					continue
				}
				seenIncidents[incident.SourceID] = true
				incidents = append(incidents, incident)
			}
		}
	}

	sort.SliceStable(incidents, func(i, j int) bool {
		left, right := incidents[i], incidents[j]
		leftOpen := left.ResolvedAt == nil
		rightOpen := right.ResolvedAt == nil
		if leftOpen != rightOpen {
			return leftOpen
		}
		return left.StartedAt.After(right.StartedAt)
	})

	return components, incidents, found
}

func findDataCenter(list []productDataCenter, code string) (productDataCenter, bool) {
	for _, dc := range list {
		if strings.EqualFold(strings.TrimSpace(dc.ID), code) {
			return dc, true
		}
	}
	return productDataCenter{}, false
}

func dataCenterName(list []dataCenter, code string) string {
	for _, dc := range list {
		if strings.EqualFold(strings.TrimSpace(dc.ID), code) {
			return strings.TrimSpace(dc.Name)
		}
	}
	return ""
}

func dataCenterFor(target adapters.Target) (string, error) {
	if code := strings.TrimSpace(target.Endpoint); code != "" {
		return code, nil
	}
	parsed, err := url.Parse(strings.TrimSpace(target.URL))
	if err == nil {
		for _, key := range []string{"datacenter", "data_center", "location", "region"} {
			if code := strings.TrimSpace(parsed.Query().Get(key)); code != "" {
				return code, nil
			}
		}
		if fragment := strings.TrimSpace(parsed.Fragment); fragment != "" {
			if i := strings.IndexByte(fragment, '?'); i >= 0 {
				fragment = fragment[:i]
			}
			if fragment != "" {
				return fragment, nil
			}
		}
	}
	return "", fmt.Errorf("sap: target %q names no data center; set endpoint to a data center id", target.URL)
}

func productsURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("sap: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("sap: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host + productsPath, nil
}

// activeHealth is the data center entry's current state: only an ongoing event
// counts, and a resolved event stays in the incident list but not here.
func activeHealth(events []event) adapters.Health {
	var healths []adapters.Health
	for _, ev := range events {
		if !strings.EqualFold(strings.TrimSpace(ev.Status), "Ongoing") {
			continue
		}
		healths = append(healths, healthOf(ev))
	}
	if len(healths) == 0 {
		return adapters.HealthOK
	}
	return adapters.Worst(healths...)
}

func healthOf(ev event) adapters.Health {
	typ := strings.ToUpper(strings.TrimSpace(ev.Type))
	affected := affectedTenants(ev.AffectedTenants)
	switch typ {
	case "X":
		if affected >= 90 {
			return adapters.HealthMajor
		}
		return adapters.HealthPartial
	case "I":
		return adapters.HealthDegraded
	default:
		return adapters.HealthUnknown
	}
}

func affectedTenants(value flexibleString) int {
	raw := strings.TrimSpace(string(value))
	// SAP sends a percentage and sometimes includes a decimal part.
	if n, err := strconv.ParseFloat(raw, 64); err == nil {
		return int(n)
	}
	return 0
}

func eventIncident(ev event, display, sourceID, solutionID, code string) (adapters.Incident, bool) {
	typ := strings.ToUpper(strings.TrimSpace(ev.Type))
	label := eventLabel(typ, affectedTenants(ev.AffectedTenants))

	resolved := strings.EqualFold(strings.TrimSpace(ev.Status), "Resolved")
	status := "investigating"
	var resolvedAt *time.Time
	if resolved {
		status = "resolved"
		if at := parseTime(ev.End); !at.IsZero() {
			resolvedAt = &at
		}
	}

	id := sourceID + "@" + strings.TrimSpace(ev.Begin) + "/" + typ
	if id == sourceID+"@/" {
		return adapters.Incident{}, false
	}

	return adapters.Incident{
		SourceID:   id,
		Name:       display + ": " + label,
		Status:     status,
		Impact:     impactOf(typ, affectedTenants(ev.AffectedTenants)),
		StartedAt:  parseTime(ev.Begin),
		ResolvedAt: resolvedAt,
		URL:        incidentURL(solutionID, code),
	}, true
}

func impactOf(typ string, affected int) string {
	if typ == "X" && affected < 90 {
		return "partial"
	}
	if impact, ok := eventImpact[typ]; ok {
		return impact
	}
	return "unknown"
}

func eventLabel(typ string, affected int) string {
	label := "Incident"
	switch typ {
	case "X":
		label = "Disruption"
	case "I":
		label = "Service Degradation"
	}
	if affected > 0 && affected < 90 {
		return "Partial " + label
	}
	return label
}

func incidentURL(solutionID, code string) string {
	query := url.Values{}
	if strings.TrimSpace(solutionID) != "" {
		query.Set("overlaySolutionId", strings.TrimSpace(solutionID))
	}
	query.Set("overlayDataCenterId", strings.TrimSpace(code))
	return incidentPage + "?" + query.Encode()
}

var timeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
}

func parseTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range timeLayouts {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

// getCached fetches the shared products document once per TTL. A cycle that
// starts many data centers at once waits on the same request instead of
// downloading the document for every service.
func (s *SAP) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := s.cached(target); ok {
		return result, nil
	}

	value, err, _ := s.group.Do(target, func() (any, error) {
		if result, ok := s.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := s.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		s.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (s *SAP) cached(target string) (fetchResult, bool) {
	if s.ttl <= 0 {
		return fetchResult{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if s.now().Sub(entry.fetched) >= s.ttl {
		delete(s.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (s *SAP) store(target string, body []byte, status int) {
	if s.ttl <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for key, entry := range s.cache {
		if now.Sub(entry.fetched) >= s.ttl {
			delete(s.cache, key)
		}
	}
	s.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (s *SAP) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("sap: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", userAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("sap: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("sap: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("sap: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewSAP(nil))
}
