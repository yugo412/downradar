// Package contabo reads Contabo's server status page and its Atom feed. One
// service is one Contabo region: its components are the products the status
// page reports on for that region, and its incidents are the notices that name
// the region or are global.
package contabo

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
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

const KindContabo = "contabo"

const (
	defaultPage     = "https://contabo-status.com/"
	feedPath        = "/rss"
	defaultCacheTTL = 90 * time.Second
)

type product struct {
	key   string
	name  string
	group string
}

// The status page names these products in its notices. A product that has no
// notice is operational, so every component exists for as long as the region
// offers it, which keeps a subscriber's component from disappearing between
// incidents.
var products = []product{
	{key: "cloud-vps", name: "Cloud VPS", group: "Compute"},
	{key: "vds", name: "VDS", group: "Compute"},
	{key: "object-storage", name: "Object Storage", group: "Storage"},
	{key: "auto-backup", name: "Auto Backup", group: "Storage"},
	{key: "web-hosting", name: "Web Hosting", group: "Hosting"},
	{key: "customer-control-panel", name: "Customer Control Panel", group: "Management"},
	{key: "network", name: "Network", group: "Network"},
}

type region struct {
	key      string
	label    string
	products []string
}

// The nine regions Contabo publishes in its API, plus the products the status
// page reports for each. Object Storage is sold in the EU, US Central and
// Singapore only, and web hosting is served from the EU.
var regions = []region{
	{key: "eu", label: "EU", products: []string{"cloud-vps", "vds", "object-storage", "auto-backup", "web-hosting", "customer-control-panel", "network"}},
	{key: "us-central", label: "US Central", products: []string{"cloud-vps", "vds", "object-storage", "auto-backup", "customer-control-panel", "network"}},
	{key: "us-east", label: "US East", products: []string{"cloud-vps", "vds", "auto-backup", "customer-control-panel", "network"}},
	{key: "us-west", label: "US West", products: []string{"cloud-vps", "vds", "auto-backup", "customer-control-panel", "network"}},
	{key: "sin", label: "Singapore", products: []string{"cloud-vps", "vds", "object-storage", "auto-backup", "customer-control-panel", "network"}},
	{key: "uk", label: "UK", products: []string{"cloud-vps", "vds", "auto-backup", "customer-control-panel", "network"}},
	{key: "aus", label: "Australia", products: []string{"cloud-vps", "vds", "auto-backup", "customer-control-panel", "network"}},
	{key: "jpn", label: "Japan", products: []string{"cloud-vps", "vds", "auto-backup", "customer-control-panel", "network"}},
	{key: "ind", label: "India", products: []string{"cloud-vps", "vds", "auto-backup", "customer-control-panel", "network"}},
}

var productByKey = func() map[string]product {
	out := make(map[string]product, len(products))
	for _, p := range products {
		out[p.key] = p
	}
	return out
}()

type Contabo struct {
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

func NewContabo(client *http.Client) *Contabo {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newContabo(client, defaultCacheTTL, time.Now)
}

func newContabo(client *http.Client, ttl time.Duration, now func() time.Time) *Contabo {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Contabo{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (c *Contabo) Kind() string { return KindContabo }

type entry struct {
	id        string
	sourceID  string
	title     string
	body      string
	section   string
	postedAt  time.Time
	updatedAt time.Time
	link      string
}

type entryScope struct {
	global       bool
	locations    map[string]bool
	regionHealth map[string]adapters.Health
	products     map[string]bool
}

func (c *Contabo) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	selected, ok := selectionFor(t)
	if !ok {
		return adapters.Report{},
			fmt.Errorf("contabo: target %q names no region; set endpoint to eu, us-central, us-east, us-west, sin, uk, aus, jpn or ind", t.URL)
	}
	selectedRegion, ok := findRegion(selected)
	if !ok {
		return adapters.Report{},
			fmt.Errorf("contabo: region %q is not a Contabo region; use eu, us-central, us-east, us-west, sin, uk, aus, jpn or ind", selected)
	}

	pageURL, base, err := pageURLFor(t)
	if err != nil {
		return adapters.Report{}, err
	}

	outcome, err := c.getCached(ctx, pageURL, "text/html", 4<<20)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}, err
		}
		return adapters.Report{}, err
	}
	if !isStatusPage(outcome.body) {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("contabo: %s is not the Contabo status page", pageURL)
	}

	entries := parsePage(outcome.body, base)
	rep := adapters.Report{
		PageID:            "contabo-status.com/" + selectedRegion.key,
		FetchedAt:         c.now().UTC(),
		HTTPStatus:        outcome.status,
		Raw:               outcome.body,
		ReplaceComponents: true,
	}

	// The feed carries the same notices and the finished maintenance history,
	// so a feed that cannot be read does not take the page down with it.
	// The feed is served through content negotiation, and a request that names
	// only text/html is refused with 406; */* asks for the feed's own variant.
	feedURL := strings.TrimRight(base, "/") + feedPath
	if feed, feedErr := c.getCached(ctx, feedURL, "*/*", 2<<20); feedErr == nil {
		if feedEntries, updated, parseErr := parseFeed(feed.body); parseErr == nil {
			entries = mergeEntries(entries, feedEntries)
			rep.SourceUpdatedAt = updated
		}
	}

	componentHealth := make(map[string]adapters.Health, len(selectedRegion.products))
	for _, key := range selectedRegion.products {
		componentHealth[key] = adapters.HealthOK
	}

	serviceHealth := adapters.HealthOK
	seen := make(map[string]bool, len(entries))
	for _, item := range entries {
		scope := scopeOf(item)
		if !scope.applies(selectedRegion) {
			continue
		}

		health := healthOf(item)
		if scope.regionHealth != nil {
			health = scope.regionHealth[selectedRegion.key]
		}
		if health != adapters.HealthOK {
			serviceHealth = adapters.Worst(serviceHealth, health)
			for key := range scope.products {
				if _, offered := componentHealth[key]; offered {
					componentHealth[key] = adapters.Worst(componentHealth[key], health)
				}
			}
		}

		incident, ok := incidentOf(item, selectedRegion, scope, base)
		if !ok || seen[incident.SourceID] {
			continue
		}
		seen[incident.SourceID] = true
		rep.Incidents = append(rep.Incidents, incident)
	}

	sort.SliceStable(rep.Incidents, func(i, j int) bool {
		left, right := rep.Incidents[i].StartedAt, rep.Incidents[j].StartedAt
		if left.Equal(right) {
			return rep.Incidents[i].SourceID < rep.Incidents[j].SourceID
		}
		if left.IsZero() {
			return false
		}
		if right.IsZero() {
			return true
		}
		return left.After(right)
	})

	statuses := make([]adapters.Health, 0, len(componentHealth))
	include := adapters.LowerSet(t.Include)
	for position, key := range selectedRegion.products {
		definition := productByKey[key]
		status := componentHealth[key]
		statuses = append(statuses, status)
		if len(include) > 0 && !include[strings.ToLower(definition.name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: definition.key,
			Name:     definition.name,
			Group:    definition.group,
			Position: position + 1,
			Status:   status,
		})
	}
	rep.Global = adapters.Worst(append([]adapters.Health{serviceHealth}, statuses...)...)

	return rep, nil
}

// selectionFor reads the region id from the target endpoint, or from a region
// query parameter or fragment on the status page url.
func selectionFor(t adapters.Target) (string, bool) {
	raw := strings.TrimSpace(t.Endpoint)
	if raw == "" {
		if parsed, err := url.Parse(strings.TrimSpace(t.URL)); err == nil {
			raw = strings.TrimSpace(parsed.Query().Get("region"))
			if raw == "" {
				raw = strings.TrimSpace(parsed.Query().Get("location"))
			}
			if raw == "" {
				fragment := strings.TrimSpace(parsed.Fragment)
				if i := strings.IndexByte(fragment, '?'); i >= 0 {
					fragment = fragment[:i]
				}
				raw = fragment
			}
		}
	}
	if raw == "" {
		return "", false
	}
	return canonicalRegion(raw), true
}

func canonicalRegion(raw string) string {
	key := strings.ToLower(strings.TrimSpace(raw))
	key = strings.NewReplacer("_", "-", " ", "-").Replace(key)
	key = strings.Trim(key, "-")
	switch key {
	case "eu", "europe", "european-union", "germany", "de":
		return "eu"
	case "us-central", "central", "st-louis", "stlouis", "us-central-1":
		return "us-central"
	case "us-east", "east", "new-york", "nyc":
		return "us-east"
	case "us-west", "west", "seattle":
		return "us-west"
	case "sin", "singapore", "sg", "sgp", "apac", "asia-pacific":
		return "sin"
	case "uk", "united-kingdom", "portsmouth", "london":
		return "uk"
	case "aus", "australia", "sydney", "melbourne":
		return "aus"
	case "jpn", "japan", "tokyo", "osaka":
		return "jpn"
	case "ind", "india", "mumbai", "bangalore", "bengaluru", "delhi":
		return "ind"
	default:
		return key
	}
}

func findRegion(key string) (region, bool) {
	for _, r := range regions {
		if r.key == key {
			return r, true
		}
	}
	return region{}, false
}

func pageURLFor(t adapters.Target) (string, string, error) {
	raw := strings.TrimSpace(t.URL)
	if raw == "" {
		raw = defaultPage
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("contabo: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", "", fmt.Errorf("contabo: target url %q has no scheme or host", raw)
	}
	base := parsed.Scheme + "://" + parsed.Host
	return parsed.String(), base, nil
}

// getCached fetches a URL once per TTL and shares one request between every
// region polling at the same moment.
func (c *Contabo) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := c.cached(target); ok {
		return result, nil
	}

	value, err, _ := c.group.Do(target, func() (any, error) {
		if result, ok := c.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := c.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		c.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (c *Contabo) cached(target string) (fetchResult, bool) {
	if c.ttl <= 0 {
		return fetchResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if c.now().Sub(item.fetched) >= c.ttl {
		delete(c.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: item.body, status: item.status}, true
}

func (c *Contabo) store(target string, body []byte, status int) {
	if c.ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for key, item := range c.cache {
		if now.Sub(item.fetched) >= c.ttl {
			delete(c.cache, key)
		}
	}
	c.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (c *Contabo) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("contabo: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("contabo: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("contabo: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("contabo: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

var (
	sectionPattern = regexp.MustCompile(`(?s)<div\s+id="tab_area_([a-z_]+)"[^>]*>`)
	headPattern    = regexp.MustCompile(`(?s)<div([^>]*\bclass="content_inner_head"[^>]*)>(.*?)</div>`)
	bodyPattern    = regexp.MustCompile(`(?s)<div[^>]*\bclass="content_inner_body"[^>]*>(.*?)</div>`)
	idAttrPattern  = regexp.MustCompile(`\bid="([^"]*)"`)
	headTime       = regexp.MustCompile(`(?i)^(\d{1,2}\.\d{1,2}\.\d{4})\s+(\d{1,2}:\d{2}\s*(?:am|pm))\s*\(UTC([+-]\d{1,2})\)`)
	brPattern      = regexp.MustCompile(`(?i)<br\s*/?>`)
	blockEnd       = regexp.MustCompile(`(?i)</(?:p|div|li|tr|h[1-6])>`)
	tagPattern     = regexp.MustCompile(`(?s)<[^>]+>`)
)

func isStatusPage(body []byte) bool {
	text := string(body)
	return strings.Contains(text, "Contabo Server Status") && sectionPattern.MatchString(text)
}

func parsePage(raw []byte, base string) []entry {
	text := string(raw)
	sections := sectionPattern.FindAllStringSubmatchIndex(text, -1)
	out := make([]entry, 0, 4)
	for i, section := range sections {
		kind := normalizeSection(text[section[2]:section[3]])
		if kind == "" {
			continue
		}
		start, end := section[1], len(text)
		if i+1 < len(sections) {
			end = sections[i+1][0]
		}
		block := text[start:end]
		heads := headPattern.FindAllStringSubmatchIndex(block, -1)
		for j, head := range heads {
			attrs := block[head[2]:head[3]]
			title, postedAt := parseHead(block[head[4]:head[5]])
			if title == "" || isPlaceholder(title) {
				continue
			}
			chunkEnd := len(block)
			if j+1 < len(heads) {
				chunkEnd = heads[j+1][0]
			}
			chunk := block[head[1]:chunkEnd]
			body := ""
			if match := bodyPattern.FindStringSubmatch(chunk); match != nil {
				body = plainText(match[1])
			}
			id := ""
			if match := idAttrPattern.FindStringSubmatch(attrs); match != nil {
				id = strings.TrimSpace(match[1])
			}
			item := entry{
				id:       id,
				title:    title,
				body:     body,
				section:  kind,
				postedAt: postedAt,
			}
			item.sourceID = pageSourceID(base, item)
			item.link = pageLink(base, item)
			out = append(out, item)
		}
	}
	return out
}

func parseHead(raw string) (string, time.Time) {
	text := plainText(raw)
	match := headTime.FindStringSubmatch(text)
	if match == nil {
		return strings.TrimSpace(text), time.Time{}
	}
	title := strings.TrimSpace(text[len(match[0]):])
	zone := time.UTC
	if offset, err := strconv.Atoi(match[3]); err == nil {
		zone = time.FixedZone("UTC"+match[3], offset*3600)
	}
	at, err := time.ParseInLocation("02.01.2006 03:04 pm", match[1]+" "+strings.ToLower(match[2]), zone)
	if err != nil {
		return title, time.Time{}
	}
	return title, at.UTC()
}

func pageSourceID(base string, item entry) string {
	base = strings.TrimRight(base, "/")
	if item.id != "" {
		return base + "/" + item.id
	}
	return base + "#" + compact(item.title)
}

func pageLink(base string, item entry) string {
	base = strings.TrimRight(base, "/")
	if item.id != "" {
		return base + "#" + item.id
	}
	return base + "/"
}

func isPlaceholder(title string) bool {
	lower := strings.ToLower(strings.TrimSpace(title))
	if !strings.HasPrefix(lower, "no ") {
		return false
	}
	return strings.Contains(lower, "interruption") || strings.Contains(lower, "maintenance")
}

func normalizeSection(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(lower, "interrupt"):
		return "interruptions"
	case strings.Contains(lower, "running"):
		return "running"
	case strings.Contains(lower, "scheduled"):
		return "scheduled"
	case strings.Contains(lower, "finished"):
		return "finished"
	}
	return ""
}

func plainText(raw string) string {
	text := brPattern.ReplaceAllString(raw, "\n")
	text = blockEnd.ReplaceAllString(text, "\n")
	text = tagPattern.ReplaceAllString(text, " ")
	text = html.UnescapeString(text)
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func compact(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

type atomFeed struct {
	Updated string      `xml:"updated"`
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	Title    string         `xml:"title"`
	Links    []atomLink     `xml:"link"`
	ID       string         `xml:"id"`
	Updated  string         `xml:"updated"`
	Category []atomCategory `xml:"category"`
	Summary  atomSummary    `xml:"summary"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

type atomCategory struct {
	Term string `xml:"term,attr"`
}

type atomSummary struct {
	Inner string `xml:",innerxml"`
}

var categoryPrefix = regexp.MustCompile(`(?i)^(?:interruptions?|running maintenances?|scheduled maintenances?|finished maintenances?)\s*:\s*`)

func parseFeed(raw []byte) ([]entry, time.Time, error) {
	var feed atomFeed
	if err := xml.Unmarshal(raw, &feed); err != nil {
		return nil, time.Time{}, fmt.Errorf("contabo: decode feed: %w", err)
	}
	updated := parseFeedTime(feed.Updated)
	out := make([]entry, 0, len(feed.Entries))
	for _, item := range feed.Entries {
		original := strings.TrimSpace(plainText(item.Title))
		title := stripCategory(original)
		if title == "" {
			continue
		}
		section := ""
		for _, category := range item.Category {
			if kind := normalizeSection(category.Term); kind != "" {
				section = kind
				break
			}
		}
		if section == "" {
			section = normalizeSection(original)
		}
		if section == "" {
			continue
		}

		link := ""
		for _, candidate := range item.Links {
			if strings.EqualFold(strings.TrimSpace(candidate.Rel), "alternate") && strings.TrimSpace(candidate.Href) != "" {
				link = strings.TrimSpace(candidate.Href)
				break
			}
		}
		if link == "" {
			for _, candidate := range item.Links {
				if strings.TrimSpace(candidate.Href) != "" {
					link = strings.TrimSpace(candidate.Href)
					break
				}
			}
		}

		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = link
		}
		shortID := id
		if trimmed := strings.TrimRight(id, "/"); trimmed != "" {
			if index := strings.LastIndex(trimmed, "/"); index >= 0 {
				shortID = trimmed[index+1:]
			}
		}
		itemUpdated := parseFeedTime(item.Updated)
		out = append(out, entry{
			id:        shortID,
			sourceID:  id,
			title:     title,
			body:      plainText(item.Summary.Inner),
			section:   section,
			updatedAt: itemUpdated,
			link:      link,
		})
	}
	return out, updated, nil
}

func stripCategory(title string) string {
	return strings.TrimSpace(categoryPrefix.ReplaceAllString(title, ""))
}

func parseFeedTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z0700"} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func mergeEntries(page, feed []entry) []entry {
	if len(feed) == 0 {
		return page
	}
	byID := make(map[string]int, len(page))
	byTitle := make(map[string]int, len(page))
	for i, item := range page {
		if key := entryKey(item); key != "" {
			if _, ok := byID[key]; !ok {
				byID[key] = i
			}
		}
		if key := compact(item.title); key != "" {
			if _, ok := byTitle[key]; !ok {
				byTitle[key] = i
			}
		}
	}

	used := make([]bool, len(page))
	out := make([]entry, 0, len(feed)+len(page))
	for _, item := range feed {
		index, ok := byID[entryKey(item)]
		if !ok || used[index] {
			index, ok = byTitle[compact(item.title)]
		}
		if ok && !used[index] {
			pageItem := page[index]
			used[index] = true
			item.title = firstNonEmpty(pageItem.title, item.title)
			item.body = firstNonEmpty(pageItem.body, item.body)
			if !pageItem.postedAt.IsZero() {
				item.postedAt = pageItem.postedAt
			}
			if item.section == "" {
				item.section = pageItem.section
			}
			if pageItem.id != "" {
				item.id = pageItem.id
			}
		}
		out = append(out, item)
	}
	for i, item := range page {
		if !used[i] {
			out = append(out, item)
		}
	}
	return out
}

func entryKey(item entry) string {
	if item.id != "" {
		return item.id
	}
	if item.sourceID != "" {
		parts := strings.Split(strings.TrimRight(item.sourceID, "/"), "/")
		last := parts[len(parts)-1]
		if last != "" && isDigits(last) {
			return last
		}
	}
	return compact(item.title)
}

func isDigits(raw string) bool {
	if raw == "" {
		return false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

var (
	advisoryPattern  = regexp.MustCompile(`(?i)\badvisory\b|\bmitigation recommended\b`)
	resolvedLine     = regexp.MustCompile(`(?im)^\s*status:\s*(?:resolved|solved|fixed|restored)\b`)
	updatePattern    = regexp.MustCompile(`(?i)\[update\b|(?m)^\s*update\b`)
	solvedPattern    = regexp.MustCompile(`(?i)\b(?:has been|have been|was|is|are)\s+(?:solved|resolved|restored)\b`)
	majorPattern     = regexp.MustCompile(`(?i)\boutage\b|\bservice disruption\b|\bunavailable\b|\bdown\b|\boffline\b|\bsuspended\b|\bnot reachable\b|\bnot accessible\b|\bfailure\b|\bfailed\b|\breboot(?:ed|ing|s)?\b`)
	partialPattern   = regexp.MustCompile(`(?i)\bpartial(?:ly)?\b`)
	degradedPattern  = regexp.MustCompile(`(?i)\bdegrad(?:ed|ation)\b|\bperformance\b|\bdelay(?:s|ed)?\b|\bslow(?:er)?\b|\btimeouts?\b|\bissues?\b|\binvestigat(?:ing|ion)\b|\bdisruption\b`)
	regionLine       = regexp.MustCompile(`(?im)^\s*Region status:\s*(.+)$`)
	globalPattern    = regexp.MustCompile(`(?i)\(global\)|\bglobally\b|\bworldwide\b|\ball regions\b|\ball data ?centers?\b|\bin every region\b|\bacross all regions\b|\bglobal\b`)
	normalText       = regexp.MustCompile(`(?i)\b(?:normally|unaffected|not affected|no longer|restored|resolved|solved|mark them as ok)\b`)
	euPattern        = regexp.MustCompile(`\bEU\b|(?i:\bEurope(?:an Union)?\b|\bGermany\b|\bGerman\b|\bMunich\b|\bNuremberg\b|\bD(?:ü|u)sseldorf\b|\bFrankfurt\b|\bFalkenstein\b|\bLauterbourg\b)`)
	usCentralPattern = regexp.MustCompile(`\bUS-central\b|(?i:\bUS[ -]?Central\b|\bSt\.?\s*Louis\b|\bMissouri\b|\bCentral DC\b)`)
	usEastPattern    = regexp.MustCompile(`\bUS-east\b|(?i:\bUS[ -]?East\b|\bNew York(?: City)?\b|\bNYC\b|\bEast DC\b)`)
	usWestPattern    = regexp.MustCompile(`\bUS-west\b|(?i:\bUS[ -]?West\b|\bSeattle\b|\bWest DC\b)`)
	usPattern        = regexp.MustCompile(`\bUS\b|\bUSA\b|(?i:\bUnited States\b|\bAmerica\b)`)
	sinPattern       = regexp.MustCompile(`\bSIN\b|(?i:\bSingapore\b|\bAPAC\b|\bAsia[ -]?Pacific\b)`)
	ukPattern        = regexp.MustCompile(`\bUK\b|(?i:\bUnited Kingdom\b|\bPortsmouth\b|\bLondon\b|\bEngland\b|\bBritain\b)`)
	ausPattern       = regexp.MustCompile(`\bAUS\b|(?i:\bAustralia\b|\bSydney\b|\bMelbourne\b)`)
	jpnPattern       = regexp.MustCompile(`\bJPN\b|(?i:\bJapan\b|\bTokyo\b|\bOsaka\b)`)
	indPattern       = regexp.MustCompile(`\bIND\b|(?i:\bIndia\b|\bMumbai\b|\bBangalore\b|\bBengaluru\b|\bDelhi\b)`)
	productPatterns  = []struct {
		key     string
		pattern *regexp.Regexp
	}{
		{"cloud-vps", regexp.MustCompile(`(?i)\b(?:cloud\s+)?vps\b|\bvirtual private server\b`)},
		{"vds", regexp.MustCompile(`(?i)\bvds\b|\bvirtual dedicated server\b`)},
		{"object-storage", regexp.MustCompile(`(?i)\bobject storage\b|\bceph\b|\bs3\b`)},
		{"auto-backup", regexp.MustCompile(`(?i)\bauto(?:matic)? backup\b|\bbackup\b`)},
		{"web-hosting", regexp.MustCompile(`(?i)\bwebspace\b|\bweb hosting\b|\bcpanel\b|\bshared hosting\b|\bweb space\b`)},
		{"customer-control-panel", regexp.MustCompile(`(?i)\bcustomer control panel\b|\bcontrol panel\b|\bccp\b`)},
		{"network", regexp.MustCompile(`(?i)\bnetwork(?: connectivity)?\b|\bconnectivity\b`)},
	}
)

func scopeOf(item entry) entryScope {
	itemProducts := productsIn(item)
	if healths := regionStatuses(item.body); len(healths) > 0 {
		return entryScope{regionHealth: healths, products: itemProducts}
	}
	if globalPattern.MatchString(item.title) {
		return entryScope{global: true, products: itemProducts}
	}
	locations := locationsIn(item.title)
	if len(locations) == 0 {
		locations = locationsIn(stripRegionLine(item.body))
	}
	if len(locations) == 0 {
		return entryScope{global: true, products: itemProducts}
	}
	return entryScope{locations: locations, products: itemProducts}
}

func (s entryScope) applies(r region) bool {
	if len(s.products) > 0 && !offersAny(r, s.products) {
		return false
	}
	if s.regionHealth != nil {
		health, ok := s.regionHealth[r.key]
		return ok && health != adapters.HealthOK
	}
	if s.global {
		return true
	}
	return s.locations[r.key]
}

func offersAny(r region, wanted map[string]bool) bool {
	for _, key := range r.products {
		if wanted[key] {
			return true
		}
	}
	return false
}

func healthOf(item entry) adapters.Health {
	if isResolved(item) {
		return adapters.HealthOK
	}
	switch item.section {
	case "running", "scheduled":
		return adapters.HealthMaintenance
	case "interruptions":
		text := item.title + "\n" + item.body
		if advisoryPattern.MatchString(item.title) && !majorPattern.MatchString(text) && !degradedPattern.MatchString(text) {
			return adapters.HealthOK
		}
		switch {
		case majorPattern.MatchString(text):
			return adapters.HealthMajor
		case partialPattern.MatchString(text):
			return adapters.HealthPartial
		case degradedPattern.MatchString(text):
			return adapters.HealthDegraded
		default:
			return adapters.HealthDegraded
		}
	}
	return adapters.HealthUnknown
}

func isResolved(item entry) bool {
	if item.section == "finished" {
		return true
	}
	if resolvedLine.MatchString(item.body) {
		return true
	}
	// An interruption is closed by an update note, not by any mention of a fix
	// in the advisory text.
	return updatePattern.MatchString(item.body) && solvedPattern.MatchString(item.body)
}

func incidentOf(item entry, selected region, scope entryScope, base string) (adapters.Incident, bool) {
	sourceID := strings.TrimSpace(item.sourceID)
	if sourceID == "" {
		sourceID = pageSourceID(base, item)
	}
	if sourceID == "" {
		return adapters.Incident{}, false
	}

	startedAt := item.postedAt
	if startedAt.IsZero() {
		startedAt = item.updatedAt
	}

	status := "investigating"
	impact := selected.label
	if scope.global {
		impact = "Global"
	}
	var resolvedAt *time.Time
	if isResolved(item) {
		status = "resolved"
		at := item.updatedAt
		if at.IsZero() {
			at = item.postedAt
		}
		if !at.IsZero() {
			value := at.UTC()
			resolvedAt = &value
		}
	} else {
		switch item.section {
		case "running":
			status = "in_progress"
		case "scheduled":
			status = "scheduled"
		}
	}

	link := strings.TrimSpace(item.link)
	if link == "" {
		link = pageLink(base, item)
	}
	return adapters.Incident{
		SourceID:   sourceID,
		Name:       item.title,
		Status:     status,
		Impact:     impact,
		StartedAt:  startedAt.UTC(),
		ResolvedAt: resolvedAt,
		URL:        link,
	}, true
}

func productsIn(item entry) map[string]bool {
	if found := matchProducts(item.title); len(found) > 0 {
		return found
	}
	return matchProducts(item.body)
}

func matchProducts(text string) map[string]bool {
	out := map[string]bool{}
	for _, candidate := range productPatterns {
		if candidate.pattern.MatchString(text) {
			out[candidate.key] = true
		}
	}
	return out
}

func stripRegionLine(text string) string {
	return regionLine.ReplaceAllString(text, " ")
}

func regionStatuses(text string) map[string]adapters.Health {
	out := map[string]adapters.Health{}
	for _, match := range regionLine.FindAllStringSubmatch(text, -1) {
		value := match[1]
		for _, part := range strings.FieldsFunc(value, func(r rune) bool {
			return r == '·' || r == '•' || r == ';' || r == '|'
		}) {
			token, state, ok := strings.Cut(part, ":")
			if !ok {
				continue
			}
			health, known := regionHealth(state)
			if !known {
				continue
			}
			for _, key := range regionKeys(token) {
				out[key] = health
			}
		}
	}
	return out
}

func regionHealth(raw string) (adapters.Health, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "ok", "operational", "normal", "available", "up", "restored", "fine":
		return adapters.HealthOK, true
	case "degraded", "degradation", "performance", "slow", "warning", "minor":
		return adapters.HealthDegraded, true
	case "partial", "partial outage":
		return adapters.HealthPartial, true
	case "disruption", "disrupted", "major", "outage", "down", "unavailable", "critical":
		return adapters.HealthMajor, true
	case "maintenance", "maintenance in progress":
		return adapters.HealthMaintenance, true
	case "unknown":
		return adapters.HealthUnknown, true
	}
	return adapters.HealthUnknown, false
}

func regionKeys(raw string) []string {
	value := strings.ToUpper(strings.TrimSpace(raw))
	value = strings.NewReplacer("-", " ", "_", " ").Replace(value)
	value = strings.Join(strings.Fields(value), " ")
	switch {
	case value == "":
		return nil
	case strings.Contains(value, "CENTRAL"), strings.Contains(value, "ST LOUIS"), strings.Contains(value, "ST. LOUIS"):
		return []string{"us-central"}
	case strings.Contains(value, "EAST"), strings.Contains(value, "NEW YORK"):
		return []string{"us-east"}
	case strings.Contains(value, "WEST"), strings.Contains(value, "SEATTLE"):
		return []string{"us-west"}
	case strings.HasPrefix(value, "EU"):
		return []string{"eu"}
	case strings.HasPrefix(value, "US"), strings.HasPrefix(value, "USA"), strings.HasPrefix(value, "AMERICA"):
		return []string{"us-central", "us-east", "us-west"}
	case strings.HasPrefix(value, "SIN"), strings.HasPrefix(value, "APAC"), strings.HasPrefix(value, "ASIA"):
		return []string{"sin"}
	case strings.HasPrefix(value, "UK"), strings.HasPrefix(value, "UNITED KINGDOM"):
		return []string{"uk"}
	case strings.HasPrefix(value, "AUS"):
		return []string{"aus"}
	case strings.HasPrefix(value, "JPN"):
		return []string{"jpn"}
	case strings.HasPrefix(value, "IND"):
		return []string{"ind"}
	case strings.HasPrefix(value, "GLOBAL"):
		keys := make([]string, 0, len(regions))
		for _, r := range regions {
			keys = append(keys, r.key)
		}
		return keys
	}
	return nil
}

func locationsIn(text string) map[string]bool {
	out := map[string]bool{}
	for _, clause := range splitClauses(text) {
		if normalText.MatchString(clause) {
			continue
		}
		specificUS := false
		if euPattern.MatchString(clause) {
			out["eu"] = true
		}
		if usCentralPattern.MatchString(clause) {
			out["us-central"] = true
			specificUS = true
		}
		if usEastPattern.MatchString(clause) {
			out["us-east"] = true
			specificUS = true
		}
		if usWestPattern.MatchString(clause) {
			out["us-west"] = true
			specificUS = true
		}
		if sinPattern.MatchString(clause) {
			out["sin"] = true
		}
		if ukPattern.MatchString(clause) {
			out["uk"] = true
		}
		if ausPattern.MatchString(clause) {
			out["aus"] = true
		}
		if jpnPattern.MatchString(clause) {
			out["jpn"] = true
		}
		if indPattern.MatchString(clause) {
			out["ind"] = true
		}
		if !specificUS && usPattern.MatchString(clause) {
			out["us-central"] = true
			out["us-east"] = true
			out["us-west"] = true
		}
	}
	return out
}

func splitClauses(text string) []string {
	text = strings.ReplaceAll(text, "St. Louis", "St Louis")
	text = strings.NewReplacer("\r", "\n", "•", "\n", "·", "\n", ";", "\n", ". ", "\n", ", ", "\n").Replace(text)
	parts := strings.Split(text, "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func init() {
	adapters.Register(NewContabo(nil))
}
