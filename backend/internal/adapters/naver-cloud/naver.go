// Package navercloud reads Naver Cloud Platform's service status dashboard.
// One service is one region: its components are the dashboard's services
// available in that region, grouped by category, and its incidents are the
// region's troubles from the dashboard's trouble list.
package navercloud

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

const KindNaverCloud = "naver-cloud"

const (
	statusProductsPath = "/api-health/service-health-dashboard/external/service-product/list"
	troublePath        = "/api-health/service-health-dashboard/external/trouble/list"
	catalogPath        = "/api-admin/service-product"
	defaultBase        = "https://www.ncloud.com/serviceStatus"

	defaultEventTTL   = 90 * time.Second
	defaultCatalogTTL = 15 * time.Minute

	limit = 8 << 20
)

// Naver's status dashboard has region-scoped troubles, but the product list
// carries no region of its own: the admin catalog tags each service with the
// region codes it runs in. An empty list means the service is offered
// everywhere. Services missing from the catalog are the legacy Korean-only
// ones that the dashboard still lists, so they stay in Korea.
var regions = map[string]region{
	"KR":   {Code: "KR", Number: 1, Name: "Korea"},
	"JP":   {Code: "JP", Number: 5, Name: "Japan"},
	"SGN":  {Code: "SGN", Number: 7, Name: "Singapore"},
	"USWN": {Code: "USWN", Number: 9, Name: "US West"},
	"HK":   {Code: "HK", Number: 3, Name: "Hong Kong"},
	"DEN":  {Code: "DEN", Number: 10, Name: "Germany"},
}

var regionAliases = map[string]string{
	"SG": "SGN",
	"US": "USWN",
	"DE": "DEN",
}

// The dashboard paints a serious (FATAL) trouble red and a partial trouble
// yellow. A resolved trouble leaves the service healthy.
var troubleHealth = map[string]adapters.Health{
	"FATAL":   adapters.HealthMajor,
	"PARTIAL": adapters.HealthPartial,
}

var troubleImpact = map[string]string{
	"FATAL":   "major",
	"PARTIAL": "partial",
}

type region struct {
	Code   string
	Number int
	Name   string
}

type NaverCloud struct {
	client *http.Client

	eventTTL   time.Duration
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

func NewNaverCloud(client *http.Client) *NaverCloud {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newNaverCloud(client, defaultEventTTL, defaultCatalogTTL, time.Now)
}

func newNaverCloud(client *http.Client, eventTTL, catalogTTL time.Duration, now func() time.Time) *NaverCloud {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &NaverCloud{
		client:     client,
		eventTTL:   eventTTL,
		catalogTTL: catalogTTL,
		now:        now,
		cache:      map[string]cachedResponse{},
	}
}

func (n *NaverCloud) Kind() string { return KindNaverCloud }

type envelope[T any] struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Content []T    `json:"content"`
	Success bool   `json:"success"`
}

type category struct {
	CategoryNo   int    `json:"categoryNo"`
	CategoryCode string `json:"categoryCode"`
	CategoryName string `json:"categoryName"`
	SortOrder    int    `json:"sortOrder"`
}

type product struct {
	ServiceNo   int      `json:"serviceNo"`
	ServiceCode string   `json:"serviceCode"`
	ServiceName string   `json:"serviceName"`
	SortOrder   int      `json:"sortOrder"`
	Category    category `json:"category"`
}

type catalogProduct struct {
	ServiceCode      string   `json:"serviceCode"`
	ServiceName      string   `json:"serviceName"`
	UpperServiceCode string   `json:"upperServiceCode"`
	UpperServiceName string   `json:"upperServiceName"`
	RegionCodes      []string `json:"regionCodes"`
	SortOrder        int      `json:"sortOrder"`
}

type timeline struct {
	TimelineNo        int    `json:"timelineNo"`
	TreatmentTypeCode string `json:"treatmentTypeCode"`
	TreatmentDateTime string `json:"treatmentDateTime"`
	Content           string `json:"content"`
	TreatmentTypeName string `json:"treatmentTypeName"`
}

type trouble struct {
	TroubleNo            int        `json:"troubleNo"`
	TroubleTypeCode      string     `json:"troubleTypeCode"`
	CategoryNo           int        `json:"categoryNo"`
	ServiceNo            int        `json:"serviceNo"`
	Title                string     `json:"title"`
	Timelines            []timeline `json:"timelines"`
	TroubleEndDateTime   string     `json:"troubleEndDateTime"`
	TroubleStartDateTime string     `json:"troubleStartDateTime"`
	TroubleTypeName      string     `json:"troubleTypeName"`
}

func (n *NaverCloud) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	region, err := regionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := apiBase(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	products, err := n.products(ctx, base)
	if err != nil {
		return reportError(err), err
	}
	catalog, err := n.catalog(ctx, base)
	if err != nil {
		return reportError(err), err
	}

	activeURL := troubleURL(base, region.Number, true)
	active, activeStatus, err := n.troubles(ctx, activeURL)
	if err != nil {
		return reportError(err), err
	}

	components, serviceByNo, ok := regionComponents(products, catalog, region.Code)
	if !ok {
		return adapters.Report{HTTPStatus: activeStatus}, fmt.Errorf("naver-cloud: region %q lists no services", region.Code)
	}

	rep := adapters.Report{
		PageID:            "www.ncloud.com/serviceStatus/" + region.Code,
		FetchedAt:         n.now().UTC(),
		HTTPStatus:        activeStatus,
		ReplaceComponents: true,
	}

	activeHealth := make(map[int]adapters.Health)
	for _, item := range active {
		health, live := troubleState(item)
		if !live {
			continue
		}
		if current, ok := activeHealth[item.ServiceNo]; ok {
			activeHealth[item.ServiceNo] = adapters.Worst(current, health)
		} else {
			activeHealth[item.ServiceNo] = health
		}
	}
	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	for _, component := range components {
		status := adapters.HealthOK
		if health, live := activeHealth[component.serviceNo]; live {
			status = health
		}
		statuses = append(statuses, status)
		if len(include) > 0 && !include[strings.ToLower(component.name)] && !include[strings.ToLower(component.sourceID)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: component.sourceID,
			Name:     component.name,
			Group:    component.group,
			Position: component.position,
			Status:   status,
		})
	}
	rep.Global = adapters.Worst(statuses...)

	seen := make(map[int]bool, len(active))
	for _, item := range active {
		if seen[item.TroubleNo] {
			continue
		}
		seen[item.TroubleNo] = true
		if incident, ok := incidentOf(item, serviceByNo, base, "active"); ok {
			rep.Incidents = append(rep.Incidents, incident)
		}
	}

	resolvedURL := troubleURL(base, region.Number, false)
	if resolved, _, resolvedErr := n.troubles(ctx, resolvedURL); resolvedErr == nil {
		for _, item := range resolved {
			if seen[item.TroubleNo] {
				continue
			}
			seen[item.TroubleNo] = true
			if incident, ok := incidentOf(item, serviceByNo, base, "resolved"); ok {
				rep.Incidents = append(rep.Incidents, incident)
			}
		}
	}

	return rep, nil
}

type regionComponent struct {
	serviceNo int
	sourceID  string
	name      string
	group     string
	position  int
}

func regionComponents(products []product, catalog map[string]catalogProduct, code string) ([]regionComponent, map[int]string, bool) {
	byNo := make(map[int]string, len(products))
	for _, item := range products {
		name := strings.TrimSpace(item.ServiceName)
		if name == "" {
			name = strings.TrimSpace(item.ServiceCode)
		}
		if name != "" {
			byNo[item.ServiceNo] = name
		}
	}

	filtered := make([]product, 0, len(products))
	for _, item := range products {
		if strings.TrimSpace(item.ServiceName) == "" {
			continue
		}
		if !availableIn(item, catalog, code) {
			continue
		}
		filtered = append(filtered, item)
	}
	if len(filtered) == 0 {
		return nil, byNo, false
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		left, right := filtered[i], filtered[j]
		if left.Category.SortOrder != right.Category.SortOrder {
			return left.Category.SortOrder < right.Category.SortOrder
		}
		if left.SortOrder != right.SortOrder {
			return left.SortOrder < right.SortOrder
		}
		return left.ServiceNo < right.ServiceNo
	})

	components := make([]regionComponent, 0, len(filtered))
	for i, item := range filtered {
		name := strings.TrimSpace(item.ServiceName)
		group := strings.TrimSpace(item.Category.CategoryName)
		if group == "" {
			group = "Other"
		}
		sourceID := strings.TrimSpace(item.ServiceCode)
		if sourceID == "" {
			sourceID = fmt.Sprintf("service-%d", item.ServiceNo)
		}
		components = append(components, regionComponent{
			serviceNo: item.ServiceNo,
			sourceID:  sourceID,
			name:      name,
			group:     group,
			position:  i + 1,
		})
	}
	return components, byNo, true
}

func availableIn(item product, catalog map[string]catalogProduct, code string) bool {
	if strings.EqualFold(code, "KR") {
		// The dashboard's default view is Korea and includes the legacy
		// services the sales catalog no longer carries.
		return true
	}
	entry, ok := catalog[strings.TrimSpace(item.ServiceCode)]
	if !ok {
		return false
	}
	if len(entry.RegionCodes) == 0 {
		return true
	}
	for _, regionCode := range entry.RegionCodes {
		if strings.EqualFold(strings.TrimSpace(regionCode), code) {
			return true
		}
	}
	return false
}

func troubleState(item trouble) (adapters.Health, bool) {
	if strings.EqualFold(strings.TrimSpace(item.TreatmentType()), "RESOLVED") {
		return adapters.HealthOK, false
	}
	health, ok := troubleHealth[strings.ToUpper(strings.TrimSpace(item.TroubleTypeCode))]
	if !ok {
		return adapters.HealthUnknown, true
	}
	return health, true
}

func (t trouble) TreatmentType() string {
	latest := t.LatestTimeline()
	if latest == nil {
		return ""
	}
	return latest.TreatmentTypeCode
}

func (t trouble) LatestTimeline() *timeline {
	var latest *timeline
	for i := range t.Timelines {
		item := &t.Timelines[i]
		if latest == nil {
			latest = item
			continue
		}
		if parseTime(item.TreatmentDateTime).After(parseTime(latest.TreatmentDateTime)) {
			latest = item
		}
	}
	return latest
}

func incidentOf(item trouble, serviceByNo map[int]string, base, kind string) (adapters.Incident, bool) {
	if item.TroubleNo == 0 {
		return adapters.Incident{}, false
	}
	name := strings.TrimSpace(item.Title)
	if name == "" {
		if serviceName := strings.TrimSpace(serviceByNo[item.ServiceNo]); serviceName != "" {
			name = serviceName + " status"
		}
	}
	if name == "" {
		name = fmt.Sprintf("Naver Cloud Platform incident %d", item.TroubleNo)
	}

	status := "investigating"
	if kind == "resolved" {
		status = "resolved"
	} else if latest := item.LatestTimeline(); latest != nil && strings.EqualFold(strings.TrimSpace(latest.TreatmentTypeCode), "IN_RECOVERY") {
		status = "monitoring"
	}

	started := parseTime(item.TroubleStartDateTime)
	if started.IsZero() {
		for i := len(item.Timelines) - 1; i >= 0; i-- {
			if at := parseTime(item.Timelines[i].TreatmentDateTime); !at.IsZero() {
				started = at
				break
			}
		}
	}
	if started.IsZero() {
		return adapters.Incident{}, false
	}

	var resolvedAt *time.Time
	if kind == "resolved" {
		at := parseTime(item.TroubleEndDateTime)
		if at.IsZero() {
			if latest := item.LatestTimeline(); latest != nil {
				at = parseTime(latest.TreatmentDateTime)
			}
		}
		if !at.IsZero() {
			resolvedAt = &at
		}
	}

	impact := troubleImpact[strings.ToUpper(strings.TrimSpace(item.TroubleTypeCode))]
	if impact == "" {
		impact = "unknown"
	}

	return adapters.Incident{
		SourceID:   fmt.Sprintf("naver-cloud:%d", item.TroubleNo),
		Name:       name,
		Status:     status,
		Impact:     impact,
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        base,
	}, true
}

func regionFor(t adapters.Target) (region, error) {
	raw := strings.TrimSpace(t.Endpoint)
	if raw == "" {
		parsed, err := url.Parse(strings.TrimSpace(t.URL))
		if err == nil {
			raw = strings.TrimSpace(parsed.Query().Get("region"))
			if raw == "" {
				raw = strings.TrimSpace(parsed.Fragment)
			}
		}
	}
	if raw == "" {
		return region{}, fmt.Errorf("naver-cloud: target %q names no region; set endpoint to one of KR, JP, SGN, USWN, HK or DEN", t.URL)
	}
	code := strings.ToUpper(strings.TrimSpace(raw))
	if alias, ok := regionAliases[code]; ok {
		code = alias
	}
	value, ok := regions[code]
	if !ok {
		return region{}, fmt.Errorf("naver-cloud: unknown region %q; use one of KR, JP, SGN, USWN, HK or DEN", raw)
	}
	return value, nil
}

func apiBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultBase, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("naver-cloud: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("naver-cloud: target url %q has no scheme or host", raw)
	}
	path := strings.TrimRight(parsed.Path, "/")
	if path == "" {
		path = "/serviceStatus"
	}
	return parsed.Scheme + "://" + parsed.Host + path, nil
}

func (n *NaverCloud) products(ctx context.Context, base string) ([]product, error) {
	result, err := n.getCached(ctx, base+statusProductsPath, "application/json", n.catalogTTL)
	if err != nil {
		return nil, err
	}
	var page envelope[product]
	if err := json.Unmarshal(result.body, &page); err != nil {
		return nil, fmt.Errorf("naver-cloud: decode service products: %w", err)
	}
	if err := responseCode(page.Code, page.Success); err != nil {
		return nil, fmt.Errorf("naver-cloud: service products: %w", err)
	}
	if len(page.Content) == 0 {
		return nil, fmt.Errorf("naver-cloud: service products list is empty")
	}
	return page.Content, nil
}

func (n *NaverCloud) catalog(ctx context.Context, base string) (map[string]catalogProduct, error) {
	result, err := n.getCached(ctx, base+catalogPath, "application/json", n.catalogTTL)
	if err != nil {
		return nil, err
	}
	var rows []catalogProduct
	if err := json.Unmarshal(result.body, &rows); err != nil {
		return nil, fmt.Errorf("naver-cloud: decode service catalog: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("naver-cloud: service catalog is empty")
	}
	out := make(map[string]catalogProduct, len(rows))
	for _, row := range rows {
		code := strings.TrimSpace(row.ServiceCode)
		if code == "" {
			continue
		}
		out[code] = row
	}
	return out, nil
}

func (n *NaverCloud) troubles(ctx context.Context, target string) ([]trouble, int, error) {
	result, err := n.getCached(ctx, target, "application/json", n.eventTTL)
	if err != nil {
		return nil, 0, err
	}
	var page envelope[trouble]
	if err := json.Unmarshal(result.body, &page); err != nil {
		return nil, result.status, fmt.Errorf("naver-cloud: decode troubles: %w", err)
	}
	if err := responseCode(page.Code, page.Success); err != nil {
		return nil, result.status, fmt.Errorf("naver-cloud: troubles: %w", err)
	}
	return page.Content, result.status, nil
}

func troubleURL(base string, regionNo int, active bool) string {
	values := url.Values{}
	values.Set("regionNo", fmt.Sprintf("%d", regionNo))
	values.Add("troubleTypeCodeList", "FATAL")
	values.Add("troubleTypeCodeList", "PARTIAL")
	if active {
		values.Add("treatmentTypeCodeList", "DETECTED")
		values.Add("treatmentTypeCodeList", "IN_RECOVERY")
	} else {
		values.Add("treatmentTypeCodeList", "RESOLVED")
	}
	return base + troublePath + "?" + values.Encode()
}

func responseCode(code string, success bool) error {
	if !strings.EqualFold(strings.TrimSpace(code), "SUCCESS") || !success {
		return fmt.Errorf("API answered %q (success %t)", strings.TrimSpace(code), success)
	}
	return nil
}

func parseTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if at, err := time.Parse(layout, value); err == nil {
			return at.UTC()
		}
	}
	// Naver publishes its dashboard times in Korea Standard Time without a
	// zone, so a naked timestamp is a KST wall clock.
	kst := time.FixedZone("KST", 9*60*60)
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04"} {
		if at, err := time.ParseInLocation(layout, value, kst); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func reportError(err error) adapters.Report {
	var fe *fetchError
	if errors.As(err, &fe) {
		return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}
	}
	return adapters.Report{}
}

// getCached fetches a URL once per TTL. Concurrent misses wait on the same
// request, so every region service shares one product and catalog download and
// only asks for its own trouble lists.
func (n *NaverCloud) getCached(ctx context.Context, target, accept string, ttl time.Duration) (fetchResult, error) {
	if result, ok := n.cached(target, ttl); ok {
		return result, nil
	}
	value, err, _ := n.group.Do(target, func() (any, error) {
		if result, ok := n.cached(target, ttl); ok {
			return result, nil
		}
		body, status, retryAfter, err := n.get(ctx, target, accept)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		n.store(target, ttl, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (n *NaverCloud) cached(target string, ttl time.Duration) (fetchResult, bool) {
	if ttl <= 0 {
		return fetchResult{}, false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	entry, ok := n.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if !n.now().Before(entry.expiresAt) {
		delete(n.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (n *NaverCloud) store(target string, ttl time.Duration, body []byte, status int) {
	if ttl <= 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	for key, entry := range n.cache {
		if !now.Before(entry.expiresAt) {
			delete(n.cache, key)
		}
	}
	n.cache[target] = cachedResponse{body: body, status: status, expiresAt: now.Add(ttl)}
}

func (n *NaverCloud) get(ctx context.Context, target, accept string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("naver-cloud: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := n.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("naver-cloud: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("naver-cloud: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("naver-cloud: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewNaverCloud(nil))
}
