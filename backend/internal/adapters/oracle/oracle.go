// Package oracle reads Oracle Cloud Infrastructure's regional status page. One
// service is one region: its components are that region's service health
// reports and its incidents are the entries in the shared RSS feed that name
// the region.
package oracle

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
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

const KindOracle = "oracle"

const (
	defaultCacheTTL = 90 * time.Second
	componentsPath  = "/api/v2/components_v2.json"
	incidentsPath   = "/api/v2/incident-summary.rss"
	incidentPage    = "https://ocistatus.oraclecloud.com/#/incidents/"
)

// The page legend names normal, informational, service disruption, service
// down and service not available. NormalPerformance is the value the JSON API
// uses for normal today. A disruption maps to partial and a down service to
// major; service not available maps to unknown because the page does not say
// whether it is planned, and maintenance keeps its own state.
var oracleHealth = map[string]adapters.Health{
	"normalperformance":   adapters.HealthOK,
	"normal":              adapters.HealthOK,
	"informational":       adapters.HealthDegraded,
	"servicedisruption":   adapters.HealthPartial,
	"degraded":            adapters.HealthPartial,
	"servicedown":         adapters.HealthMajor,
	"down":                adapters.HealthMajor,
	"servicenotavailable": adapters.HealthUnknown,
	"maintenance":         adapters.HealthMaintenance,
	"undermaintenance":    adapters.HealthMaintenance,
}

type Oracle struct {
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

func NewOracle(client *http.Client) *Oracle {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newOracle(client, defaultCacheTTL, time.Now)
}

func newOracle(client *http.Client, ttl time.Duration, now func() time.Time) *Oracle {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Oracle{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (o *Oracle) Kind() string { return KindOracle }

type componentsDocument struct {
	Realm               string               `json:"realm"`
	RegionHealthReports []regionHealthReport `json:"regionHealthReports"`
}

type regionHealthReport struct {
	RegionID             string                `json:"regionId"`
	RegionName           string                `json:"regionName"`
	RegionCanonicalName  string                `json:"regionCanonicalName"`
	GeographicAreaName   string                `json:"geographicAreaName"`
	ServiceHealthReports []serviceHealthReport `json:"serviceHealthReports"`
}

type serviceHealthReport struct {
	ServiceID            string `json:"serviceId"`
	ServiceName          string `json:"serviceName"`
	ServiceCanonicalName string `json:"serviceCanonicalName"`
	ServiceCategoryName  string `json:"serviceCategoryName"`
	ServiceStatus        string `json:"serviceStatus"`
}

func (o *Oracle) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	region, err := regionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := apiBase(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	componentsURL := base + componentsPath
	outcome, err := o.getCached(ctx, componentsURL, "application/json", 16<<20)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}, err
		}
		return adapters.Report{}, err
	}

	var doc componentsDocument
	if err := json.Unmarshal(outcome.body, &doc); err != nil {
		return adapters.Report{HTTPStatus: outcome.status},
			fmt.Errorf("oracle: decode %s: %w", componentsURL, err)
	}

	report, ok := findRegion(doc, region)
	if !ok {
		return adapters.Report{HTTPStatus: outcome.status},
			fmt.Errorf("oracle: region %q is not in the status document", region)
	}
	if len(report.ServiceHealthReports) == 0 {
		return adapters.Report{HTTPStatus: outcome.status},
			fmt.Errorf("oracle: region %q lists no services", region)
	}

	pageID := "ocistatus.oraclecloud.com/" + strings.TrimSpace(report.RegionCanonicalName)
	if strings.TrimSpace(report.RegionCanonicalName) == "" {
		pageID = "ocistatus.oraclecloud.com/" + region
	}

	rep := adapters.Report{
		PageID:            pageID,
		FetchedAt:         o.now().UTC(),
		HTTPStatus:        outcome.status,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	for i, service := range report.ServiceHealthReports {
		name := strings.TrimSpace(service.ServiceName)
		sourceID := strings.TrimSpace(service.ServiceCanonicalName)
		if sourceID == "" {
			sourceID = strings.TrimSpace(service.ServiceID)
		}
		if name == "" {
			name = sourceID
		}
		if sourceID == "" {
			sourceID = name
		}
		if name == "" {
			continue
		}

		health := healthOf(service.ServiceStatus)
		statuses = append(statuses, health)
		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: sourceID,
			Name:     name,
			Group:    strings.TrimSpace(service.ServiceCategoryName),
			Position: i + 1,
			Status:   health,
		})
	}
	rep.Global = adapters.Worst(statuses...)

	// The feed is small and shared by every region. A feed that cannot be read
	// does not take the component report down with it.
	feedURL := base + incidentsPath
	if feed, feedErr := o.getCached(ctx, feedURL, "application/rss+xml", 4<<20); feedErr == nil {
		var parsed rssFeed
		if err := xml.Unmarshal(feed.body, &parsed); err == nil {
			rep.Incidents = parsed.incidents(report)
		}
	}

	return rep, nil
}

func findRegion(doc componentsDocument, region string) (regionHealthReport, bool) {
	want := strings.TrimSpace(region)
	for _, report := range doc.RegionHealthReports {
		switch {
		case strings.EqualFold(strings.TrimSpace(report.RegionCanonicalName), want):
			return report, true
		case strings.EqualFold(strings.TrimSpace(report.RegionID), want):
			return report, true
		case strings.EqualFold(strings.TrimSpace(report.RegionName), want):
			return report, true
		}
	}
	return regionHealthReport{}, false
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
	return "", fmt.Errorf("oracle: target %q names no region; set endpoint or a region query parameter", target.URL)
}

func apiBase(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("oracle: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("oracle: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func healthOf(raw string) adapters.Health {
	key := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return -1
	}, strings.TrimSpace(raw))
	if health, ok := oracleHealth[key]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// getCached fetches a URL once per TTL. Concurrent misses wait on the same
// request, so a cycle that starts all regions at once downloads the shared
// document once instead of dozens of times.
func (o *Oracle) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := o.cached(target); ok {
		return result, nil
	}

	value, err, _ := o.group.Do(target, func() (any, error) {
		if result, ok := o.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := o.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		o.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (o *Oracle) cached(target string) (fetchResult, bool) {
	if o.ttl <= 0 {
		return fetchResult{}, false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	entry, ok := o.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if o.now().Sub(entry.fetched) >= o.ttl {
		delete(o.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (o *Oracle) store(target string, body []byte, status int) {
	if o.ttl <= 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.now()
	for key, entry := range o.cache {
		if now.Sub(entry.fetched) >= o.ttl {
			delete(o.cache, key)
		}
	}
	o.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (o *Oracle) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("oracle: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := o.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("oracle: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("oracle: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("oracle: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

type rssFeed struct {
	Channel struct {
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	PubDate     string `xml:"pubDate"`
	GUID        string `xml:"guid"`
}

var (
	paragraphPattern = regexp.MustCompile(`(?is)<p[^>]*>(.*?)</p>`)
	strongPattern    = regexp.MustCompile(`(?is)<strong[^>]*>(.*?)</strong>`)
	tagPattern       = regexp.MustCompile(`(?s)<[^>]+>`)
	startTimePattern = regexp.MustCompile(`(?i)Start Time\s*:?\s*([A-Za-z]+ \d{1,2}, \d{4} \d{1,2}:\d{2})(?:\s*UTC)?`)
	endTimePattern   = regexp.MustCompile(`(?i)End Time\s*:?\s*([A-Za-z]+ \d{1,2}, \d{4} \d{1,2}:\d{2})(?:\s*UTC)?`)
	smallDatePattern = regexp.MustCompile(`(?i)([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{1,2}):(\d{2})\s*UTC`)
	fullTimePattern  = regexp.MustCompile(`^([A-Za-z]+)\s+(\d{1,2}),\s+(\d{4})\s+(\d{1,2}):(\d{2})(?:\s*UTC)?$`)
	referencePattern = regexp.MustCompile(`(?i)Reference Number\s*:?\s*([A-Za-z0-9-]+)`)
	globalPattern    = regexp.MustCompile(`(?i)\bmultiple regions\b|\bglobally\b|\bworldwide\b|\ball (?:oci |oracle cloud infrastructure )?regions\b`)
)

func (f rssFeed) incidents(region regionHealthReport) []adapters.Incident {
	out := make([]adapters.Incident, 0, len(f.Channel.Items))
	seen := make(map[string]bool)
	for _, item := range f.Channel.Items {
		if !incidentMatches(item, region) {
			continue
		}
		incident, ok := parseIncident(item)
		if !ok || seen[incident.SourceID] {
			continue
		}
		seen[incident.SourceID] = true
		out = append(out, incident)
	}
	return out
}

func incidentMatches(item rssItem, region regionHealthReport) bool {
	title := cleanText(item.Title)
	description := cleanText(item.Description)

	titleParts := strings.Split(title, "|")
	if len(titleParts) >= 3 {
		field := normalizeRegion(titleParts[1])
		if field != "" {
			for _, candidate := range []string{region.RegionName, region.RegionCanonicalName, region.RegionID} {
				if normalizeRegion(candidate) == field {
					return true
				}
			}
		}
	}

	if globalPattern.MatchString(title) || globalPattern.MatchString(description) {
		return true
	}

	lowerTitle := strings.ToLower(title)
	lowerDescription := strings.ToLower(description)
	if canonical := strings.ToLower(strings.TrimSpace(region.RegionCanonicalName)); canonical != "" &&
		(strings.Contains(lowerTitle, canonical) || strings.Contains(lowerDescription, canonical)) {
		return true
	}
	if name := normalizeRegion(region.RegionName); name != "" && strings.Contains(normalizeRegion(description), name) {
		return true
	}
	return false
}

// normalizeRegion keeps only letters and digits so display-name spacing like
// "US East (Ashburn)" and "US East(Ashburn)" compare equal.
func normalizeRegion(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func cleanText(raw string) string {
	text := tagPattern.ReplaceAllString(raw, " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

func parseIncident(item rssItem) (adapters.Incident, bool) {
	title := cleanText(item.Title)
	description := item.Description
	pub := parsePubDate(item.PubDate)
	year := pub.Year()
	if year == 0 {
		year = time.Now().UTC().Year()
	}

	topHTML := description
	if paragraphs := paragraphPattern.FindAllStringSubmatch(description, -1); len(paragraphs) > 0 {
		topHTML = paragraphs[0][1]
	}
	topText := cleanText(topHTML)

	state := ""
	if m := strongPattern.FindStringSubmatch(topHTML); m != nil {
		state = strings.ToLower(cleanText(m[1]))
	}

	startAt := parseLabeledTime(description, topText, startTimePattern)
	endAt := parseLabeledTime(description, topText, endTimePattern)
	if startAt.IsZero() {
		startAt = earliestPost(description, year)
	}
	if startAt.IsZero() {
		startAt = pub
	}

	resolved := state == "resolved" || !endAt.IsZero()
	status := "investigating"
	var resolvedAt *time.Time
	if resolved {
		status = "resolved"
		at := endAt
		if at.IsZero() {
			at = parseSmallDate(topText, year)
		}
		if at.IsZero() {
			at = pub
		}
		if !at.IsZero() {
			resolvedAt = &at
		}
	} else if strings.Contains(state, "monitor") {
		status = "monitoring"
	}

	link := strings.TrimSpace(item.Link)
	reference := referenceNumber(title, cleanText(description))
	sourceID := strings.TrimSpace(item.GUID)
	if sourceID == "" {
		sourceID = link
	}
	if sourceID == "" && reference != "" {
		sourceID = "oracle:" + reference
	}
	if sourceID == "" {
		return adapters.Incident{}, false
	}
	if link == "" && reference != "" {
		link = incidentPage + reference
	}
	if title == "" {
		title = "Oracle Cloud incident"
	}

	return adapters.Incident{
		SourceID:   sourceID,
		Name:       title,
		Status:     status,
		StartedAt:  startAt,
		ResolvedAt: resolvedAt,
		URL:        link,
	}, true
}

func parseLabeledTime(description, topText string, pattern *regexp.Regexp) time.Time {
	if m := pattern.FindStringSubmatch(topText); len(m) == 2 {
		if at := parseFullTime(m[1]); !at.IsZero() {
			return at
		}
	}
	if m := pattern.FindStringSubmatch(cleanText(description)); len(m) == 2 {
		if at := parseFullTime(m[1]); !at.IsZero() {
			return at
		}
	}
	return time.Time{}
}

func parseFullTime(raw string) time.Time {
	m := fullTimePattern.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return time.Time{}
	}
	month, err := time.Parse("January", m[1])
	if err != nil {
		return time.Time{}
	}
	var day, year, hour, minute int
	if _, err := fmt.Sscanf(m[2]+" "+m[3]+" "+m[4]+" "+m[5], "%d %d %d %d", &day, &year, &hour, &minute); err != nil {
		return time.Time{}
	}
	return time.Date(year, month.Month(), day, hour, minute, 0, 0, time.UTC)
}

func earliestPost(description string, year int) time.Time {
	var earliest time.Time
	for _, paragraph := range paragraphPattern.FindAllStringSubmatch(description, -1) {
		at := parseSmallDate(cleanText(paragraph[1]), year)
		if at.IsZero() {
			continue
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	return earliest
}

func parseSmallDate(text string, year int) time.Time {
	m := smallDatePattern.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}
	}
	month, err := time.Parse("Jan", m[1])
	if err != nil {
		return time.Time{}
	}
	var day, hour, minute int
	if _, err := fmt.Sscanf(m[2]+" "+m[3]+" "+m[4], "%d %d %d", &day, &hour, &minute); err != nil {
		return time.Time{}
	}
	return time.Date(year, month.Month(), day, hour, minute, 0, 0, time.UTC)
}

func parsePubDate(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, "Mon, 02 Jan 2006 15:04:05 Z"} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func referenceNumber(title, description string) string {
	if m := referencePattern.FindStringSubmatch(description); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	parts := strings.Split(title, "|")
	if len(parts) >= 2 {
		last := strings.TrimSpace(parts[len(parts)-1])
		if idx := strings.Index(last, " "); idx > 0 {
			last = last[:idx]
		}
		if idx := strings.Index(last, "("); idx > 0 {
			last = strings.TrimSpace(last[:idx])
		}
		return last
	}
	return ""
}

func init() {
	adapters.Register(NewOracle(nil))
}
