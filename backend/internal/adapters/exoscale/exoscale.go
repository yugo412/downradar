// Package exoscale reads Exoscale's status page, which runs on StatusPal
// (StatusHQ) at status.exoscale.com, canonical exoscalestatus.com. One service
// is one zone: its components are the zone's services from the rendered page
// and its incidents are the entries in the page's embedded incident list that
// name the zone or one of its services.
package exoscale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindExoscale = "exoscale"

const (
	defaultCacheTTL = 90 * time.Second
	canonicalRoot   = "https://exoscalestatus.com"
)

// StatusPal names a component's state in its class. A scheduled maintenance
// counts as maintenance, minor trouble as degraded and a major fault as major.
var exoscaleClass = map[string]adapters.Health{
	"none":      adapters.HealthOK,
	"minor":     adapters.HealthDegraded,
	"major":     adapters.HealthMajor,
	"scheduled": adapters.HealthMaintenance,
}

// The label is only a fallback for a class this adapter does not know.
var exoscaleLabel = map[string]adapters.Health{
	"operational":             adapters.HealthOK,
	"all systems operational": adapters.HealthOK,
	"degraded performance":    adapters.HealthDegraded,
	"minor service outage":    adapters.HealthDegraded,
	"minor incident":          adapters.HealthDegraded,
	"partial outage":          adapters.HealthPartial,
	"major outage":            adapters.HealthMajor,
	"major service outage":    adapters.HealthMajor,
	"major incident":          adapters.HealthMajor,
	"under maintenance":       adapters.HealthMaintenance,
	"maintenance":             adapters.HealthMaintenance,
	"planned maintenance":     adapters.HealthMaintenance,
}

var exoscaleImpact = map[string]string{
	"major":                 "major",
	"minor":                 "degraded",
	"degraded":              "degraded",
	"partial":               "partial",
	"maintenance":           "maintenance",
	"scheduled":             "maintenance",
	"emergency-maintenance": "maintenance",
}

var (
	divToken       = regexp.MustCompile(`<div\b[^>]*>|</div>`)
	serviceIDAttr  = regexp.MustCompile(`\bid=["']service-(\d+)["']`)
	serviceClass   = regexp.MustCompile(`\bclass=["'][^"']*\bservice-status\b[^"']*["']`)
	statusType     = regexp.MustCompile(`\bstatus-type-([a-z-]+)\b`)
	serviceName    = regexp.MustCompile(`(?s)<span[^>]*class=["'][^"']*\bservice-status--name\b[^"']*["'][^>]*>(.*?)</span>`)
	serviceStatus  = regexp.MustCompile(`(?s)<span[^>]*class=["'][^"']*\bservice-status--status\b[^"']*["'][^>]*>(.*?)</span>`)
	statusRoot     = regexp.MustCompile(`window\.statusPageRoot\s*=\s*['"]([^'"]+)['"]`)
	activityStart  = regexp.MustCompile(`<div\s+class=["']activity["']\s*>`)
	activityType   = regexp.MustCompile(`(?s)<a[^>]*class=["'][^"']*\bactivity--type\b[^"']*["'][^>]*>.*?<span[^>]*>(.*?)</span>`)
	activityDate   = regexp.MustCompile(`(?s)<span[^>]*class=["'][^"']*\bactivity--date\b[^"']*["'][^>]*data-js-date=["']([^"']+)["']`)
	tagPattern     = regexp.MustCompile(`(?s)<[^>]+>`)
	statusPalClass = regexp.MustCompile(`\bstatus-type-(?:none|minor|major|scheduled)\b`)
)

type Exoscale struct {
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

func NewExoscale(client *http.Client) *Exoscale {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newExoscale(client, defaultCacheTTL, time.Now)
}

func newExoscale(client *http.Client, ttl time.Duration, now func() time.Time) *Exoscale {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Exoscale{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (e *Exoscale) Kind() string { return KindExoscale }

type serviceNode struct {
	id       string
	name     string
	label    string
	class    string
	parent   *serviceNode
	children []*serviceNode
	start    int
	end      int
}

type incidentType struct {
	Key           string `json:"key"`
	Title         string `json:"title"`
	IsMaintenance bool   `json:"is_maintenance"`
	AffectsUptime bool   `json:"affects_uptime"`
}

type statusPalIncident struct {
	ID       int64   `json:"id"`
	Title    string  `json:"title"`
	Services []int64 `json:"services"`
	StartsAt string  `json:"starts_at"`
	EndsAt   *string `json:"ends_at"`
	IType    struct {
		Key           string `json:"key"`
		Title         string `json:"title"`
		IsMaintenance bool   `json:"is_maintenance"`
		AffectsUptime bool   `json:"affects_uptime"`
	} `json:"i_type"`
}

func (e *Exoscale) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	region, err := regionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	pageURL, err := pageURLFor(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	outcome, err := e.getCached(ctx, pageURL, "text/html", 8<<20)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}, err
		}
		return adapters.Report{}, err
	}

	roots, err := parseServices(outcome.body)
	if err != nil {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body}, err
	}

	selected := findRoot(roots, region)
	if selected == nil {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body},
			fmt.Errorf("exoscale: zone %q is not on the status page", region)
	}

	root := canonicalRoot
	if match := statusRoot.FindSubmatch(outcome.body); match != nil {
		if value := strings.TrimRight(strings.TrimSpace(string(match[1])), "/"); value != "" {
			root = value
		}
	}

	pageID := "exoscalestatus.com/" + strings.ToUpper(strings.TrimSpace(selected.name))
	if strings.EqualFold(selected.name, "global") {
		pageID = "exoscalestatus.com/global"
	}
	rep := adapters.Report{
		PageID:            pageID,
		FetchedAt:         e.now().UTC(),
		HTTPStatus:        outcome.status,
		Raw:               outcome.body,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	position := 0
	var statuses []adapters.Health

	var walk func(node *serviceNode, group string)
	walk = func(node *serviceNode, group string) {
		for _, child := range node.children {
			position++
			health := healthOf(child.class, child.label)
			statuses = append(statuses, health)
			if len(include) == 0 || include[strings.ToLower(child.name)] {
				rep.Components = append(rep.Components, adapters.ComponentStatus{
					SourceID: child.id,
					Name:     child.name,
					Group:    group,
					Position: position,
					Status:   health,
				})
			}
			if len(child.children) > 0 {
				walk(child, child.name)
			}
		}
	}
	walk(selected, "")

	rootHealth := healthOf(selected.class, selected.label)
	if len(statuses) == 0 {
		rep.Global = rootHealth
	} else {
		rep.Global = adapters.Worst(append([]adapters.Health{rootHealth}, statuses...)...)
	}

	ids := subtreeIDs(selected)
	now := e.now().UTC()
	for _, inc := range parseIncidents(outcome.body) {
		if !incidentMatches(inc, ids) {
			continue
		}
		item, ok := incidentOf(inc, root, now)
		if !ok {
			continue
		}
		// A maintenance canceled on StatusPal keeps ends_at null in the
		// embedded list, so an unresolved incident's detail page is read for
		// its latest activity. A failed detail read leaves the time-derived
		// state in place and does not take the component report down.
		if inc.EndsAt == nil {
			if detail, detailErr := e.getCached(ctx, item.URL, "text/html", 2<<20); detailErr == nil {
				applyIncidentDetail(&item, detail.body)
			}
		}
		rep.Incidents = append(rep.Incidents, item)
	}

	return rep, nil
}

func applyIncidentDetail(item *adapters.Incident, body []byte) {
	start := activityStart.FindIndex(body)
	if start == nil {
		return
	}
	block := body[start[0]:]
	typeMatch := activityType.FindSubmatch(block)
	if typeMatch == nil {
		return
	}
	word := strings.ToLower(cleanText(string(typeMatch[1])))
	var at time.Time
	if dateMatch := activityDate.FindSubmatch(block); dateMatch != nil {
		at = parseIncidentTime(string(dateMatch[1]))
	}
	switch word {
	case "resolved", "completed":
		item.Status = "resolved"
		if !at.IsZero() {
			end := at
			item.ResolvedAt = &end
		}
	case "canceled", "cancelled":
		item.Status = "canceled"
		if !at.IsZero() {
			end := at
			item.ResolvedAt = &end
		}
	case "monitoring":
		item.Status = "monitoring"
	case "identified":
		item.Status = "identified"
	case "investigating":
		item.Status = "investigating"
	case "started":
		if item.Impact == "maintenance" {
			item.Status = "in_progress"
		} else {
			item.Status = "investigating"
		}
	case "scheduled":
		item.Status = "scheduled"
	}
}

func parseServices(body []byte) ([]*serviceNode, error) {
	var roots []*serviceNode
	type openNode struct {
		node  *serviceNode
		depth int
	}
	var stack []openNode
	depth := 0

	for _, loc := range divToken.FindAllIndex(body, -1) {
		token := body[loc[0]:loc[1]]
		if len(token) > 1 && token[1] == '/' {
			if len(stack) > 0 && stack[len(stack)-1].depth == depth {
				top := stack[len(stack)-1]
				top.node.end = loc[1]
				stack = stack[:len(stack)-1]
			}
			depth--
			continue
		}

		depth++
		attrs := string(token)
		idMatch := serviceIDAttr.FindStringSubmatch(attrs)
		if idMatch == nil || !serviceClass.MatchString(attrs) {
			continue
		}
		node := &serviceNode{id: idMatch[1], start: loc[0], end: len(body)}
		if match := statusType.FindStringSubmatch(attrs); match != nil {
			node.class = match[1]
		}
		if len(stack) > 0 {
			node.parent = stack[len(stack)-1].node
			node.parent.children = append(node.parent.children, node)
		} else {
			roots = append(roots, node)
		}
		stack = append(stack, openNode{node: node, depth: depth})
	}

	if len(roots) == 0 {
		return nil, fmt.Errorf("exoscale: page has no StatusPal service list")
	}
	if !statusPalClass.Match(body) {
		return nil, fmt.Errorf("exoscale: page has no StatusPal status markers")
	}

	for _, root := range roots {
		fillService(root, body)
	}
	return roots, nil
}

func fillService(node *serviceNode, body []byte) {
	if node.end > node.start && node.end <= len(body) {
		block := body[node.start:node.end]
		if match := serviceName.FindSubmatch(block); match != nil {
			node.name = cleanText(string(match[1]))
		}
		if match := serviceStatus.FindSubmatch(block); match != nil {
			node.label = cleanText(string(match[1]))
		}
	}
	for _, child := range node.children {
		fillService(child, body)
	}
}

func findRoot(roots []*serviceNode, region string) *serviceNode {
	want := strings.TrimSpace(region)
	for _, root := range roots {
		if strings.EqualFold(root.name, want) {
			return root
		}
	}
	return nil
}

func subtreeIDs(root *serviceNode) map[int64]bool {
	ids := map[int64]bool{}
	var walk func(node *serviceNode)
	walk = func(node *serviceNode) {
		if id, err := strconv.ParseInt(node.id, 10, 64); err == nil {
			ids[id] = true
		}
		for _, child := range node.children {
			walk(child)
		}
	}
	walk(root)
	return ids
}

func parseIncidents(body []byte) []statusPalIncident {
	const marker = "window.incidents"
	idx := strings.Index(string(body), marker)
	if idx < 0 {
		return nil
	}
	rest := body[idx+len(marker):]
	eq := strings.IndexByte(string(rest), '=')
	if eq < 0 {
		return nil
	}
	rest = rest[eq+1:]
	var incidents []statusPalIncident
	if err := json.NewDecoder(strings.NewReader(string(rest))).Decode(&incidents); err != nil {
		return nil
	}
	return incidents
}

func incidentMatches(inc statusPalIncident, ids map[int64]bool) bool {
	for _, id := range inc.Services {
		if ids[id] {
			return true
		}
	}
	return false
}

func incidentOf(inc statusPalIncident, root string, now time.Time) (adapters.Incident, bool) {
	if inc.ID == 0 {
		return adapters.Incident{}, false
	}
	name := strings.TrimSpace(inc.Title)
	if name == "" {
		name = "Exoscale incident " + strconv.FormatInt(inc.ID, 10)
	}

	started := parseIncidentTime(inc.StartsAt)
	var ended time.Time
	if inc.EndsAt != nil {
		ended = parseIncidentTime(*inc.EndsAt)
	}

	status := "investigating"
	var resolvedAt *time.Time
	if !ended.IsZero() {
		status = "resolved"
		end := ended
		resolvedAt = &end
	} else if inc.IType.IsMaintenance {
		if !started.IsZero() && started.After(now) {
			status = "scheduled"
		} else {
			status = "in_progress"
		}
	}

	impact := ""
	key := strings.ToLower(strings.TrimSpace(inc.IType.Key))
	if mapped, ok := exoscaleImpact[key]; ok {
		impact = mapped
	} else if inc.IType.IsMaintenance {
		impact = "maintenance"
	} else if inc.IType.AffectsUptime {
		impact = "major"
	}

	return adapters.Incident{
		SourceID:   strconv.FormatInt(inc.ID, 10),
		Name:       name,
		Status:     status,
		Impact:     impact,
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        strings.TrimRight(root, "/") + "/incidents/" + strconv.FormatInt(inc.ID, 10),
	}, true
}

func parseIncidentTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05"} {
		if at, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func healthOf(class, label string) adapters.Health {
	if class != "" {
		if health, ok := exoscaleClass[strings.ToLower(strings.TrimSpace(class))]; ok {
			return health
		}
	}
	if label != "" {
		if health, ok := exoscaleLabel[strings.ToLower(cleanText(label))]; ok {
			return health
		}
	}
	return adapters.HealthUnknown
}

func regionFor(t adapters.Target) (string, error) {
	if region := strings.TrimSpace(t.Endpoint); region != "" {
		return region, nil
	}
	parsed, err := url.Parse(strings.TrimSpace(t.URL))
	if err == nil {
		if region := strings.TrimSpace(parsed.Query().Get("region")); region != "" {
			return region, nil
		}
	}
	return "", fmt.Errorf("exoscale: target %q names no zone; set endpoint or a region query parameter", t.URL)
}

func pageURLFor(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("exoscale: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("exoscale: target url %q has no scheme or host", raw)
	}
	return parsed.String(), nil
}

func cleanText(raw string) string {
	text := tagPattern.ReplaceAllString(raw, " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

// getCached fetches a page once per TTL. Concurrent misses wait on the same
// request, so a cycle that starts all zones at once downloads the shared page
// once instead of once per zone.
func (e *Exoscale) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := e.cached(target); ok {
		return result, nil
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
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (e *Exoscale) cached(target string) (fetchResult, bool) {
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

func (e *Exoscale) store(target string, body []byte, status int) {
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

func (e *Exoscale) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("exoscale: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("exoscale: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("exoscale: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("exoscale: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewExoscale(nil))
}
