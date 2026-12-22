// Package hetzner reads Hetzner's status page. The page is a Next.js app whose
// data is embedded in __NEXT_DATA__: it lists the published systems and the
// current and recent incidents. Each service targets one location or system
// from its endpoint, reports the systems under it as components, and carries
// the incidents that touch that selection. The English Atom feed is read beside
// the page for any notice the page's own data does not carry yet.
package hetzner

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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindHetzner = "hetzner"

const (
	defaultCacheTTL = 90 * time.Second
	incidentPage    = "https://status.hetzner.com/incident/"
	feedPath        = "/en.atom"
)

var nextDataPattern = regexp.MustCompile(`(?s)<script[^>]*id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
var startTimePattern = regexp.MustCompile(`(?i)Start:\s*([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:.]+(?:Z|[+-][0-9]{2}:[0-9]{2}))`)

// Hetzner's incident types describe how serious an open notice is. The page
// draws an outage in its warning colour ("Systems show degraded performance")
// and a warning in red ("Major outage"); maintenance and information keep their
// own states. A scheduled or planned notice is maintenance even when it is
// posted as information.
var hetznerHealth = map[string]adapters.Health{
	"outage":      adapters.HealthDegraded,
	"warning":     adapters.HealthMajor,
	"maintenance": adapters.HealthMaintenance,
	"other":       adapters.HealthOK,
}

var hetznerImpact = map[string]string{
	"outage":      "degraded",
	"warning":     "major",
	"maintenance": "maintenance",
	"other":       "informational",
}

type Hetzner struct {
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

func NewHetzner(client *http.Client) *Hetzner {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newHetzner(client, defaultCacheTTL, time.Now)
}

func newHetzner(client *http.Client, ttl time.Duration, now func() time.Time) *Hetzner {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Hetzner{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (h *Hetzner) Kind() string { return KindHetzner }

type nextData struct {
	Props struct {
		PageProps struct {
			Systems   []system  `json:"systems"`
			Incidents incidents `json:"incidents"`
		} `json:"pageProps"`
	} `json:"props"`
}

type system struct {
	ID          int64    `json:"id"`
	SystemState string   `json:"systemState"`
	TitleDe     string   `json:"titleDe"`
	TitleEn     string   `json:"titleEn"`
	Parent      *string  `json:"parent"`
	ChildIDs    []string `json:"childIds"`
}

type incidents struct {
	TopNotification []incident `json:"topNotification"`
	InformationList []incident `json:"informationList"`
	MaintenanceList []incident `json:"maintenanceList"`
	IncidentHistory []incident `json:"incidentHistory"`
}

type incident struct {
	ID              int64   `json:"id"`
	UUID            string  `json:"uuid"`
	System          string  `json:"system"`
	DescriptionEn   string  `json:"descriptionEn"`
	CreatedAt       string  `json:"createdAt"`
	IncidentState   string  `json:"incidentState"`
	UpdatedAt       string  `json:"updatedAt"`
	IncidentType    string  `json:"incidentType"`
	StartTime       string  `json:"startTime"`
	EndTime         *string `json:"endTime"`
	TitleEn         string  `json:"titleEn"`
	TitleDe         string  `json:"titleDe"`
	Title           string  `json:"-"`
	Link            string  `json:"-"`
	Category        string  `json:"-"`
	IncidentUpdates []struct {
		DescriptionEn string `json:"descriptionEn"`
		IncidentState string `json:"incidentState"`
		UpdatedAt     string `json:"updatedAt"`
	} `json:"incidentUpdates"`
}

type page struct {
	systems   map[int64]system
	children  map[int64][]int64
	parent    map[int64]int64
	published []int64
	incidents []incident
}

func (h *Hetzner) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	pageURL := strings.TrimRight(strings.TrimSpace(t.URL), "/")
	if pageURL == "" {
		return adapters.Report{}, fmt.Errorf("hetzner: target has no url")
	}

	outcome, err := h.getCached(ctx, pageURL, "text/html", 16<<20)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}, err
		}
		return adapters.Report{}, err
	}

	doc, err := parsePage(outcome.body)
	if err != nil {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body}, err
	}

	scopeID, scope, err := resolveScope(doc, scopeKey(t))
	if err != nil {
		return adapters.Report{HTTPStatus: outcome.status, Raw: outcome.body}, err
	}

	rep := adapters.Report{
		PageID:            "status.hetzner.com/" + scopeSlug(scope),
		FetchedAt:         h.now().UTC(),
		HTTPStatus:        outcome.status,
		Raw:               outcome.body,
		ReplaceComponents: true,
	}

	// The Atom feed carries the current notices in a compact form. It is read
	// beside the page and never takes the system list down when it fails.
	allIncidents := append([]incident(nil), doc.incidents...)
	feedURL := originOf(pageURL) + feedPath
	if feed, feedErr := h.getCached(ctx, feedURL, "application/atom+xml", 4<<20); feedErr == nil {
		extra, parseErr := feedIncidents(feed.body, doc)
		if parseErr == nil {
			seen := make(map[string]bool, len(allIncidents))
			for _, inc := range allIncidents {
				seen[incidentKey(inc)] = true
			}
			for _, inc := range extra {
				key := incidentKey(inc)
				if key == "" || seen[key] {
					continue
				}
				seen[key] = true
				allIncidents = append(allIncidents, inc)
			}
		}
	}

	active := make([]incident, 0, len(allIncidents))
	for _, inc := range allIncidents {
		if !isActive(inc) {
			continue
		}
		if doc.hiddenTarget(inc) {
			continue
		}
		active = append(active, inc)
	}

	include := adapters.LowerSet(t.Include)
	components := doc.componentsFor(scopeID)
	var statuses []adapters.Health
	for i, id := range components {
		node := doc.systems[id]
		name := node.title()
		health := doc.componentHealth(id, active)
		statuses = append(statuses, health)
		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		group := ""
		if pid, ok := doc.parent[id]; ok {
			group = doc.systems[pid].title()
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: systemSourceID(id),
			Name:     name,
			Group:    group,
			Position: i + 1,
			Status:   health,
		})
	}

	global := doc.scopeHealth(scopeID, active)
	if len(statuses) > 0 {
		global = adapters.Worst(append([]adapters.Health{global}, statuses...)...)
	}
	rep.Global = global

	for _, inc := range allIncidents {
		if doc.hiddenTarget(inc) {
			continue
		}
		if !doc.matchesScope(inc, scopeID) {
			continue
		}
		rep.Incidents = append(rep.Incidents, doc.toIncident(inc))
	}

	return rep, nil
}

func parsePage(body []byte) (page, error) {
	match := nextDataPattern.FindSubmatch(body)
	if match == nil {
		return page{}, fmt.Errorf("hetzner: page has no __NEXT_DATA__")
	}
	var data nextData
	if err := json.Unmarshal(match[1], &data); err != nil {
		return page{}, fmt.Errorf("hetzner: decode __NEXT_DATA__: %w", err)
	}
	raw := data.Props.PageProps.Systems
	if len(raw) == 0 {
		return page{}, fmt.Errorf("hetzner: page lists no systems")
	}

	doc := page{
		systems:  make(map[int64]system, len(raw)),
		children: make(map[int64][]int64),
		parent:   make(map[int64]int64),
	}
	for _, s := range raw {
		doc.systems[s.ID] = s
	}
	for _, s := range raw {
		if s.SystemState != "published" {
			continue
		}
		doc.published = append(doc.published, s.ID)
		for _, ref := range s.ChildIDs {
			if id, ok := systemIDFromRef(ref); ok {
				if child, exists := doc.systems[id]; exists && child.SystemState == "published" {
					doc.children[s.ID] = append(doc.children[s.ID], id)
				}
			}
		}
	}
	for _, s := range raw {
		if s.SystemState != "published" {
			continue
		}
		if s.Parent != nil {
			if id, ok := systemIDFromRef(*s.Parent); ok {
				doc.parent[s.ID] = id
			}
		}
	}
	sort.Slice(doc.published, func(i, j int) bool {
		return doc.systems[doc.published[i]].title() < doc.systems[doc.published[j]].title()
	})

	inc := data.Props.PageProps.Incidents
	seen := map[string]bool{}
	for _, list := range [][]incident{inc.TopNotification, inc.InformationList, inc.MaintenanceList, inc.IncidentHistory} {
		for _, item := range list {
			key := incidentKey(item)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			doc.incidents = append(doc.incidents, item)
		}
	}

	return doc, nil
}

func scopeKey(t adapters.Target) string {
	if key := strings.TrimSpace(t.Endpoint); key != "" {
		return key
	}
	parsed, err := url.Parse(strings.TrimSpace(t.URL))
	if err != nil {
		return ""
	}
	query := parsed.Query()
	for _, name := range []string{"region", "location", "system"} {
		if value := strings.TrimSpace(query.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func resolveScope(doc page, endpoint string) (int64, system, error) {
	key := strings.TrimSpace(endpoint)
	if key == "" || strings.EqualFold(key, "all") {
		return 0, system{}, nil
	}
	if id, err := strconv.ParseInt(key, 10, 64); err == nil {
		if s, ok := doc.systems[id]; ok && s.SystemState == "published" {
			return id, s, nil
		}
		return 0, system{}, fmt.Errorf("hetzner: endpoint %q is not a published system", endpoint)
	}
	want := normalizeKey(key)
	for _, id := range doc.published {
		s := doc.systems[id]
		if normalizeKey(s.TitleEn) == want || normalizeKey(s.TitleDe) == want {
			return id, s, nil
		}
	}
	return 0, system{}, fmt.Errorf("hetzner: endpoint %q is not a system on the page", endpoint)
}

func (p page) componentsFor(scopeID int64) []int64 {
	if scopeID == 0 {
		ids := append([]int64(nil), p.published...)
		sort.SliceStable(ids, func(i, j int) bool {
			return naturalLess(p.systems[ids[i]].title(), p.systems[ids[j]].title())
		})
		return ids
	}
	desc := p.descendants(scopeID)
	if len(desc) > 0 {
		sort.SliceStable(desc, func(i, j int) bool {
			return naturalLess(p.systems[desc[i]].title(), p.systems[desc[j]].title())
		})
		return desc
	}
	return []int64{scopeID}
}

func (p page) descendants(id int64) []int64 {
	var out []int64
	var walk func(int64)
	walk = func(parent int64) {
		for _, child := range p.children[parent] {
			out = append(out, child)
			walk(child)
		}
	}
	walk(id)
	return out
}

func (p page) componentHealth(id int64, active []incident) adapters.Health {
	var hs []adapters.Health
	for _, inc := range active {
		target, ok := p.incidentTarget(inc)
		if !ok {
			continue
		}
		if target == id || p.isAncestor(target, id) || p.isAncestor(id, target) {
			if h := incidentHealth(inc); h != adapters.HealthOK {
				hs = append(hs, h)
			}
		}
	}
	if len(hs) == 0 {
		return adapters.HealthOK
	}
	return adapters.Worst(hs...)
}

func (p page) scopeHealth(scopeID int64, active []incident) adapters.Health {
	var hs []adapters.Health
	for _, inc := range active {
		target, ok := p.incidentTarget(inc)
		if !ok {
			continue
		}
		if scopeID == 0 || target == scopeID || p.isAncestor(target, scopeID) || p.isAncestor(scopeID, target) {
			if h := incidentHealth(inc); h != adapters.HealthOK {
				hs = append(hs, h)
			}
		}
	}
	if len(hs) == 0 {
		return adapters.HealthOK
	}
	return adapters.Worst(hs...)
}

func (p page) isAncestor(ancestor, node int64) bool {
	for cur, ok := p.parent[node]; ok; cur, ok = p.parent[cur] {
		if cur == ancestor {
			return true
		}
		if cur == 0 {
			break
		}
	}
	return false
}

func (p page) matchesScope(inc incident, scopeID int64) bool {
	if scopeID == 0 {
		return true
	}
	target, ok := p.incidentTarget(inc)
	if !ok {
		return false
	}
	return target == scopeID || p.isAncestor(target, scopeID) || p.isAncestor(scopeID, target)
}

func (p page) publishedByTitle(raw string) (int64, bool) {
	want := normalizeKey(raw)
	if want == "" {
		return 0, false
	}
	for _, id := range p.published {
		s := p.systems[id]
		if normalizeKey(s.title()) == want || normalizeKey(s.TitleDe) == want {
			return id, true
		}
	}
	return 0, false
}

func (p page) incidentTarget(inc incident) (int64, bool) {
	if inc.System != "" {
		if id, ok := systemIDFromRef(inc.System); ok {
			if s, exists := p.systems[id]; exists {
				if s.SystemState != "published" {
					return 0, false
				}
				return id, true
			}
		}
		return 0, false
	}
	if inc.Category != "" {
		want := normalizeKey(inc.Category)
		for _, id := range p.published {
			if normalizeKey(p.systems[id].title()) == want {
				return id, true
			}
		}
		return 0, false
	}
	return 0, false
}

func (p page) hiddenTarget(inc incident) bool {
	if inc.System == "" {
		return false
	}
	id, ok := systemIDFromRef(inc.System)
	if !ok {
		return false
	}
	s, exists := p.systems[id]
	return exists && s.SystemState != "published"
}

func (p page) toIncident(inc incident) adapters.Incident {
	item := adapters.Incident{
		SourceID:  incidentKey(inc),
		Name:      incidentName(inc),
		Status:    incidentStatus(inc),
		Impact:    hetznerImpact[strings.ToLower(strings.TrimSpace(inc.IncidentType))],
		StartedAt: incidentStart(inc),
		URL:       incidentURL(inc),
	}
	if inc.IncidentType == "" {
		item.Impact = ""
	}
	if item.Status == "resolved" {
		if end := parseTime(inc.EndTime); !end.IsZero() {
			item.ResolvedAt = &end
		} else if end := parseTime(ptr(inc.UpdatedAt)); !end.IsZero() {
			item.ResolvedAt = &end
		}
	}
	return item
}

func incidentHealth(inc incident) adapters.Health {
	kind := strings.ToLower(strings.TrimSpace(inc.IncidentType))
	if health, ok := hetznerHealth[kind]; ok {
		return health
	}
	if isScheduled(inc) {
		return adapters.HealthMaintenance
	}
	return adapters.HealthDegraded
}

func isActive(inc incident) bool {
	state := strings.ToLower(strings.TrimSpace(inc.IncidentState))
	if state == "resolved" || state == "post_mortem" || state == "postmortem" {
		return false
	}
	return true
}

func isScheduled(inc incident) bool {
	state := strings.ToLower(strings.TrimSpace(inc.IncidentState))
	return state == "scheduled" || state == "planned"
}

func incidentKey(inc incident) string {
	if uuid := strings.TrimSpace(inc.UUID); uuid != "" {
		return uuid
	}
	if inc.ID != 0 {
		return strconv.FormatInt(inc.ID, 10)
	}
	return strings.TrimSpace(inc.Link)
}

func incidentName(inc incident) string {
	for _, name := range []string{inc.TitleEn, inc.TitleDe, inc.Title} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return "Hetzner incident"
}

func incidentStatus(inc incident) string {
	state := strings.ToLower(strings.TrimSpace(inc.IncidentState))
	if state == "" {
		state = "investigating"
	}
	return strings.ReplaceAll(state, "_", " ")
}

func incidentURL(inc incident) string {
	if link := strings.TrimSpace(inc.Link); link != "" {
		return link
	}
	if uuid := strings.TrimSpace(inc.UUID); uuid != "" {
		return incidentPage + uuid
	}
	return ""
}

func incidentStart(inc incident) time.Time {
	if at := parseTime(ptr(inc.StartTime)); !at.IsZero() {
		return at
	}
	return parseTime(ptr(inc.CreatedAt))
}

func (s system) title() string {
	if t := strings.TrimSpace(s.TitleEn); t != "" {
		return t
	}
	return strings.TrimSpace(s.TitleDe)
}

func scopeSlug(scope system) string {
	if scope.ID == 0 {
		return "all"
	}
	if key := normalizeKey(scope.title()); key != "" {
		return key
	}
	return strconv.FormatInt(scope.ID, 10)
}

func systemSourceID(id int64) string {
	return "system-" + strconv.FormatInt(id, 10)
}

func systemIDFromRef(ref string) (int64, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return 0, false
	}
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}

func normalizeKey(raw string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func naturalLess(a, b string) bool {
	pa, pb := naturalParts(a), naturalParts(b)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, errA := strconv.Atoi(pa[i])
		nb, errB := strconv.Atoi(pb[i])
		if errA == nil && errB == nil {
			if na != nb {
				return na < nb
			}
			continue
		}
		return strings.ToLower(pa[i]) < strings.ToLower(pb[i])
	}
	return len(pa) < len(pb)
}

func naturalParts(s string) []string {
	var parts []string
	var cur strings.Builder
	var digits bool
	have := false
	flush := func() {
		if cur.Len() > 0 {
			parts = append(parts, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		isDigit := r >= '0' && r <= '9'
		if have && isDigit != digits {
			flush()
		}
		cur.WriteRune(r)
		digits = isDigit
		have = true
	}
	flush()
	return parts
}

func originOf(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "https://status.hetzner.com"
	}
	return parsed.Scheme + "://" + parsed.Host
}

func parseTime(value *string) time.Time {
	if value == nil {
		return time.Time{}
	}
	raw := strings.TrimSpace(*value)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func ptr(s string) *string { return &s }

// Atom feed.

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	ID      string `xml:"id"`
	Updated string `xml:"updated"`
	Title   string `xml:"title"`
	Link    struct {
		Href string `xml:"href,attr"`
	} `xml:"link"`
	Category struct {
		Term string `xml:"term,attr"`
	} `xml:"category"`
	Content struct {
		Inner string `xml:",innerxml"`
	} `xml:"content"`
}

func feedIncidents(body []byte, doc page) ([]incident, error) {
	var feed atomFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("hetzner: decode atom feed: %w", err)
	}
	out := make([]incident, 0, len(feed.Entries))
	for _, entry := range feed.Entries {
		link := strings.TrimSpace(entry.Link.Href)
		uuid := uuidFromLink(link)
		if uuid == "" {
			uuid = uuidFromLink(entry.ID)
		}
		if uuid == "" {
			continue
		}
		text := html.UnescapeString(tagPattern.ReplaceAllString(entry.Content.Inner, " "))
		text = strings.Join(strings.Fields(text), " ")

		category := strings.TrimSpace(entry.Category.Term)
		targetID, ok := doc.publishedByTitle(category)
		if !ok {
			continue
		}
		inc := incident{
			UUID:          uuid,
			TitleEn:       strings.TrimSpace(entry.Title),
			Link:          link,
			Category:      category,
			System:        "/systems/" + strconv.FormatInt(targetID, 10),
			IncidentType:  "other",
			IncidentState: "identified",
		}
		if match := startTimePattern.FindStringSubmatch(text); match != nil {
			inc.StartTime = match[1]
		}
		if inc.StartTime == "" {
			inc.StartTime = strings.TrimSpace(entry.Updated)
		}
		if strings.TrimSpace(inc.Link) == "" {
			inc.Link = incidentPage + uuid
		}
		out = append(out, inc)
	}
	return out, nil
}

var tagPattern = regexp.MustCompile(`(?s)<[^>]+>`)

func uuidFromLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if parsed, err := url.Parse(raw); err == nil {
		raw = strings.TrimRight(parsed.Path, "/")
	}
	if i := strings.LastIndex(raw, "/incident/"); i >= 0 {
		rest := raw[i+len("/incident/"):]
		if rest != "" {
			return rest
		}
	}
	parts := strings.Split(strings.Trim(raw, "/"), "/")
	if len(parts) == 0 {
		return ""
	}
	last := parts[len(parts)-1]
	if len(parts) >= 2 && isUpdateIndex(last) {
		return parts[len(parts)-2]
	}
	if isUUID(last) {
		return last
	}
	return ""
}

func isUpdateIndex(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// Cache.

func (h *Hetzner) getCached(ctx context.Context, target, accept string, limit int64) (fetchResult, error) {
	if result, ok := h.cached(target); ok {
		return result, nil
	}

	value, err, _ := h.group.Do(target, func() (any, error) {
		if result, ok := h.cached(target); ok {
			return result, nil
		}
		body, status, retryAfter, err := h.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		h.store(target, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (h *Hetzner) cached(target string) (fetchResult, bool) {
	if h.ttl <= 0 {
		return fetchResult{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if h.now().Sub(entry.fetched) >= h.ttl {
		delete(h.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (h *Hetzner) store(target string, body []byte, status int) {
	if h.ttl <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for key, entry := range h.cache {
		if now.Sub(entry.fetched) >= h.ttl {
			delete(h.cache, key)
		}
	}
	h.cache[target] = cachedResponse{body: body, status: status, fetched: now}
}

func (h *Hetzner) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("hetzner: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("hetzner: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("hetzner: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("hetzner: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewHetzner(nil))
}
