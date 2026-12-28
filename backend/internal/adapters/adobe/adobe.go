// Package adobe reads Adobe's public status page. The page is one SPA over two
// JSON documents: SnowServiceRegistry lists the clouds and the products inside
// each, and StatusEvents lists the incidents and maintenances with the message
// tokens the page renders. One service is one cloud: its products are the
// components under the cloud's component group, and its incidents are the
// events that name one of those products.
package adobe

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

const KindAdobe = "adobe"

const (
	defaultRegistryURL = "https://data.status.adobe.com/adobestatus/SnowServiceRegistry"
	defaultEventsURL   = "https://data.status.adobe.com/adobestatus/StatusEvents"
	incidentPage       = "https://status.adobe.com/cloud/"
	defaultEventTTL    = 90 * time.Second
	registryCacheTTL   = 15 * time.Minute
	registryLimit      = 8 << 20
	eventsLimit        = 32 << 20
)

// Adobe's event severities. Major is a full service disruption, Minor is a
// partial disruption, Potential is an issue still under investigation, and
// Trivial is a downgraded issue that the page treats as closed.
var severityHealth = map[string]adapters.Health{
	"major":     adapters.HealthMajor,
	"minor":     adapters.HealthPartial,
	"potential": adapters.HealthDegraded,
	"trivial":   adapters.HealthOK,
}

var severityImpact = map[string]string{
	"major":     "major",
	"minor":     "minor",
	"potential": "potential",
	"trivial":   "trivial",
}

// The cloud names and slugs come from the page's CLOUD_CONFIG. The slug is the
// address a reader sees, while the registry only carries the numeric id.
var knownClouds = []cloudRef{
	{ID: "503459", Slug: "creative_cloud", Name: "Creative Cloud"},
	{ID: "503457", Slug: "document_cloud", Name: "Document Cloud"},
	{ID: "503461", Slug: "cx_enterprise", Name: "CX Enterprise"},
	{ID: "503458", Slug: "cloud_services", Name: "Adobe Services"},
	{ID: "503460", Slug: "experience_platform", Name: "Adobe Experience Platform"},
}

var cloudAliases = map[string]string{
	"experience_cloud": "cx_enterprise",
	"adobe_services":   "cloud_services",
}

type cloudRef struct {
	ID   string
	Slug string
	Name string
}

type Adobe struct {
	client *http.Client

	registryURL string
	eventsURL   string
	eventTTL    time.Duration
	registryTTL time.Duration
	now         func() time.Time

	mu    sync.Mutex
	cache map[string]cachedResponse
	group singleflight.Group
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

func NewAdobe(client *http.Client) *Adobe {
	return newAdobe(client, defaultEventTTL, registryCacheTTL, time.Now)
}

func newAdobe(client *http.Client, eventTTL, registryTTL time.Duration, now func() time.Time) *Adobe {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Adobe{
		client:      client,
		registryURL: defaultRegistryURL,
		eventsURL:   defaultEventsURL,
		eventTTL:    eventTTL,
		registryTTL: registryTTL,
		now:         now,
		cache:       map[string]cachedResponse{},
	}
}

func (a *Adobe) Kind() string { return KindAdobe }

type registryDocument struct {
	Clouds   map[string]registryCloud   `json:"clouds"`
	Products map[string]registryProduct `json:"products"`
}

type registryCloud struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	CloudProducts []string `json:"cloudProducts"`
}

type registryProduct struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type eventsDocument struct {
	IncidentEvent struct {
		Incidents map[string]incidentEvent           `json:"incidents"`
		Messages  map[string]map[string]eventMessage `json:"messages"`
	} `json:"incidentEvent"`
	MaintenanceEvent struct {
		Maintenance map[string]maintenanceEvent        `json:"maintenance"`
		Messages    map[string]map[string]eventMessage `json:"messages"`
	} `json:"maintenanceEvent"`
}

type eventMessage struct {
	Token       string `json:"token"`
	TextMessage string `json:"textMessage"`
	HTMLMessage string `json:"htmlMessage"`
}

type incidentEvent struct {
	ID       string                  `json:"id"`
	Products map[string]eventProduct `json:"products"`
}

type maintenanceEvent struct {
	ID            string                  `json:"id"`
	Status        string                  `json:"status"`
	CMRStatus     string                  `json:"cmrStatus"`
	ScheduledDate int64                   `json:"scheduledDate"`
	StartedOn     int64                   `json:"startedOn"`
	CompletedOn   int64                   `json:"completedOn"`
	Type          string                  `json:"type"`
	Products      map[string]eventProduct `json:"products"`
}

type eventProduct struct {
	ID        string                  `json:"id"`
	Name      string                  `json:"name"`
	StartedOn int64                   `json:"startedOn"`
	EndedOn   int64                   `json:"endedOn"`
	History   map[string]historyEntry `json:"history"`
}

type historyEntry struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	Severity      string `json:"severity"`
	CMRStatus     string `json:"cmrStatus"`
	CSOStatus     string `json:"csoStatus"`
	MessageType   string `json:"messageType"`
	MessageToken  string `json:"messageToken"`
	TitleToken    string `json:"titleToken"`
	MessageTime   int64  `json:"messageTime"`
	StatusTime    int64  `json:"statusTime"`
	StartedOn     int64  `json:"startedOn"`
	CompletedOn   int64  `json:"completedOn"`
	ScheduledDate int64  `json:"scheduledDate"`
}

func (a *Adobe) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	ref, err := cloudFor(t)
	if err != nil {
		return adapters.Report{}, err
	}

	registryURL := a.registryURL
	if registryURL == "" {
		registryURL = defaultRegistryURL
	}
	registryOutcome, err := a.getCached(ctx, registryURL, a.registryTTL, registryLimit)
	if err != nil {
		return reportError(err), err
	}
	var registry registryDocument
	if err := json.Unmarshal(registryOutcome.body, &registry); err != nil {
		return adapters.Report{HTTPStatus: registryOutcome.status, Raw: registryOutcome.body},
			fmt.Errorf("adobe: decode the service registry: %w", err)
	}
	cloud, ok := registry.Clouds[ref.ID]
	if !ok {
		return adapters.Report{HTTPStatus: registryOutcome.status},
			fmt.Errorf("adobe: cloud %q is not in the service registry", ref.Slug)
	}
	products, productIDs, err := cloudProducts(cloud, registry.Products)
	if err != nil {
		return adapters.Report{HTTPStatus: registryOutcome.status}, err
	}

	eventsURL := a.eventsURL
	if eventsURL == "" {
		eventsURL = defaultEventsURL
	}
	eventsOutcome, err := a.getCached(ctx, eventsURL, a.eventTTL, eventsLimit)
	if err != nil {
		return reportError(err), err
	}
	var events eventsDocument
	if err := json.Unmarshal(eventsOutcome.body, &events); err != nil {
		return adapters.Report{HTTPStatus: eventsOutcome.status, Raw: eventsOutcome.body},
			fmt.Errorf("adobe: decode the status events: %w", err)
	}

	cloudName := strings.TrimSpace(cloud.Name)
	if cloudName == "" {
		cloudName = ref.Name
	}

	rep := adapters.Report{
		PageID:            "status.adobe.com/cloud/" + ref.Slug,
		FetchedAt:         a.now().UTC(),
		HTTPStatus:        eventsOutcome.status,
		SourceUpdatedAt:   latestUpdate(events, productIDs),
		ReplaceComponents: true,
		// Raw stays empty: the shared documents are several megabytes, and the
		// site already keeps each cloud's parsed state and incident rows.
	}

	health := activeProductHealth(events, productIDs)
	include := adapters.LowerSet(t.Include)
	statuses := make([]adapters.Health, 0, len(products))
	for index, product := range products {
		status := adapters.HealthOK
		if current, ok := health[product.ID]; ok {
			status = current
		}
		statuses = append(statuses, status)
		if len(include) > 0 && !include[strings.ToLower(product.Name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: product.ID,
			Name:     product.Name,
			Group:    cloudName,
			Position: index + 1,
			Status:   status,
		})
	}
	rep.Global = adapters.Worst(statuses...)

	rep.Incidents = incidentsForCloud(events, ref, productIDs)
	return rep, nil
}

func cloudFor(t adapters.Target) (cloudRef, error) {
	raw := strings.TrimSpace(t.Endpoint)
	if raw == "" {
		raw = cloudFromURL(t.URL)
	}
	if raw == "" {
		return cloudRef{}, fmt.Errorf("adobe: target %q names no cloud; set endpoint to a cloud slug such as creative_cloud", t.URL)
	}
	key := strings.ToLower(raw)
	key = strings.ReplaceAll(key, "-", "_")
	if alias, ok := cloudAliases[key]; ok {
		key = alias
	}
	for _, cloud := range knownClouds {
		if key == cloud.ID || key == cloud.Slug {
			return cloud, nil
		}
	}
	return cloudRef{}, fmt.Errorf("adobe: cloud %q is not one of creative_cloud, document_cloud, cx_enterprise, cloud_services or experience_platform", raw)
}

func cloudFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	for index := 0; index+1 < len(parts); index++ {
		if strings.EqualFold(parts[index], "cloud") {
			return parts[index+1]
		}
	}
	return ""
}

func cloudProducts(cloud registryCloud, catalog map[string]registryProduct) ([]registryProduct, map[string]bool, error) {
	seen := make(map[string]bool, len(cloud.CloudProducts))
	products := make([]registryProduct, 0, len(cloud.CloudProducts))
	for _, id := range cloud.CloudProducts {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		product, ok := catalog[id]
		if !ok {
			continue
		}
		name := strings.TrimSpace(product.Name)
		if name == "" {
			continue
		}
		products = append(products, registryProduct{ID: id, Name: name})
	}
	if len(products) == 0 {
		return nil, nil, fmt.Errorf("adobe: cloud %q lists no products", cloud.Name)
	}
	sort.Slice(products, func(i, j int) bool {
		left := strings.ToLower(products[i].Name)
		right := strings.ToLower(products[j].Name)
		if left == right {
			return products[i].ID < products[j].ID
		}
		return left < right
	})
	return products, seen, nil
}

func activeProductHealth(events eventsDocument, products map[string]bool) map[string]adapters.Health {
	health := map[string]adapters.Health{}
	merge := func(id string, status adapters.Health) {
		current, ok := health[id]
		if !ok {
			health[id] = status
			return
		}
		health[id] = adapters.Worst(current, status)
	}

	for _, event := range events.IncidentEvent.Incidents {
		for id, product := range event.Products {
			if !products[id] {
				continue
			}
			latest, ok := latestHistory(product.History)
			if !ok || !incidentOngoing(latest) {
				continue
			}
			status := adapters.HealthUnknown
			if mapped, ok := severityHealth[strings.ToLower(strings.TrimSpace(latest.Severity))]; ok {
				status = mapped
			}
			merge(id, status)
		}
	}
	for _, event := range events.MaintenanceEvent.Maintenance {
		for id, product := range event.Products {
			if !products[id] {
				continue
			}
			latest, ok := latestHistory(product.History)
			if !ok || !maintenanceOngoing(maintenanceStatus(latest)) {
				continue
			}
			merge(id, adapters.HealthMaintenance)
		}
	}
	return health
}

func latestHistory(history map[string]historyEntry) (historyEntry, bool) {
	var latest historyEntry
	var latestAt int64
	found := false
	for key, entry := range history {
		at, err := strconv.ParseInt(strings.TrimSpace(key), 10, 64)
		if err != nil {
			at = entry.MessageTime
		}
		if !found || at > latestAt || (at == latestAt && entry.MessageTime > latest.MessageTime) {
			latest = entry
			latestAt = at
			found = true
		}
	}
	return latest, found
}

func incidentOngoing(entry historyEntry) bool {
	if strings.EqualFold(strings.TrimSpace(entry.Severity), "trivial") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(entry.Status)) {
	case "opened", "discovery", "updated", "reopened":
		return true
	}
	return false
}

func maintenanceStatus(entry historyEntry) string {
	status := strings.TrimSpace(entry.CMRStatus)
	if status == "" {
		status = strings.TrimSpace(entry.Status)
	}
	status = strings.ToLower(status)
	if status == "reminder" {
		return "scheduled"
	}
	return status
}

func maintenanceOngoing(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "started", "updated":
		return true
	}
	return false
}

func incidentsForCloud(events eventsDocument, ref cloudRef, products map[string]bool) []adapters.Incident {
	var out []adapters.Incident

	incidentMessages := englishMessages(events.IncidentEvent.Messages)
	for id, event := range events.IncidentEvent.Incidents {
		affected := affectedProducts(event.Products, products)
		if len(affected) == 0 {
			continue
		}
		active := false
		var started, ended time.Time
		var severity string
		var title, activeTitle string
		for _, product := range affected {
			latest, ok := latestHistory(product.Product.History)
			if !ok {
				continue
			}
			ongoing := incidentOngoing(latest)
			if ongoing {
				active = true
			}
			if severity == "" || severityRank(latest.Severity) > severityRank(severity) {
				severity = strings.TrimSpace(latest.Severity)
			}
			text := titleText(incidentMessages, latest)
			if title == "" {
				title = text
			}
			if ongoing && activeTitle == "" {
				activeTitle = text
			}
			started = earliest(started, seconds(product.Product.StartedOn), seconds(latest.MessageTime), seconds(latest.StatusTime))
			ended = latestTime(ended, seconds(product.Product.EndedOn))
		}
		if active && activeTitle != "" {
			title = activeTitle
		}
		if severity == "" && title == "" {
			continue
		}
		status := "resolved"
		if active {
			status = "investigating"
		}
		if !active && ended.IsZero() {
			for _, product := range affected {
				latest, ok := latestHistory(product.Product.History)
				if ok {
					ended = latestTime(ended, seconds(latest.MessageTime), seconds(latest.StatusTime))
				}
			}
		}
		item := adapters.Incident{
			SourceID:  "adobe:" + strings.TrimSpace(id),
			Name:      incidentName(affected, title),
			Status:    status,
			Impact:    severityImpact[strings.ToLower(severity)],
			StartedAt: started,
			URL:       incidentPage + ref.Slug + "/" + strings.TrimSpace(id),
		}
		if !active && !ended.IsZero() {
			item.ResolvedAt = &ended
		}
		out = append(out, item)
	}

	maintenanceMessages := englishMessages(events.MaintenanceEvent.Messages)
	for id, event := range events.MaintenanceEvent.Maintenance {
		affected := affectedProducts(event.Products, products)
		if len(affected) == 0 {
			continue
		}
		active := false
		scheduled := false
		canceled := false
		completed := false
		var started, ended time.Time
		var title string
		for _, product := range affected {
			latest, ok := latestHistory(product.Product.History)
			if !ok {
				continue
			}
			status := maintenanceStatus(latest)
			if maintenanceOngoing(status) {
				active = true
			}
			switch status {
			case "scheduled":
				scheduled = true
			case "canceled":
				canceled = true
			case "completed":
				completed = true
			}
			if title == "" {
				title = titleText(maintenanceMessages, latest)
			}
			started = earliest(started, seconds(event.StartedOn), seconds(latest.StartedOn), seconds(latest.MessageTime))
			ended = latestTime(ended, seconds(event.CompletedOn), seconds(latest.CompletedOn))
		}
		if title == "" && event.Status == "" {
			continue
		}
		if scheduled && started.IsZero() {
			started = seconds(event.ScheduledDate)
		}
		if scheduled && event.ScheduledDate > 0 {
			started = seconds(event.ScheduledDate)
		}
		if !scheduled && event.StartedOn > 0 {
			started = seconds(event.StartedOn)
		}
		status := "resolved"
		switch {
		case active:
			status = "in_progress"
		case scheduled:
			status = "scheduled"
		case canceled && !completed:
			status = "canceled"
		}
		item := adapters.Incident{
			SourceID:  "adobe:" + strings.TrimSpace(id),
			Name:      incidentName(affected, title),
			Status:    status,
			Impact:    "maintenance",
			StartedAt: started,
			URL:       incidentPage + ref.Slug + "/" + strings.TrimSpace(id),
		}
		if !active && !scheduled && !ended.IsZero() {
			item.ResolvedAt = &ended
		}
		out = append(out, item)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].SourceID < out[j].SourceID
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

type affectedProduct struct {
	ID      string
	Name    string
	Product eventProduct
}

func affectedProducts(products map[string]eventProduct, cloud map[string]bool) []affectedProduct {
	var out []affectedProduct
	for id, product := range products {
		if !cloud[id] {
			continue
		}
		name := strings.TrimSpace(product.Name)
		if name == "" {
			name = id
		}
		out = append(out, affectedProduct{ID: id, Name: name, Product: product})
	}
	sort.Slice(out, func(i, j int) bool {
		left := strings.ToLower(out[i].Name)
		right := strings.ToLower(out[j].Name)
		if left == right {
			return out[i].ID < out[j].ID
		}
		return left < right
	})
	return out
}

func incidentName(products []affectedProduct, title string) string {
	names := make([]string, 0, len(products))
	for _, product := range products {
		names = append(names, product.Name)
	}
	label := joinNames(names)
	if title == "" {
		title = "Adobe status event"
	}
	return label + ": " + title
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return names[0] + " and " + strconv.Itoa(len(names)-1) + " more"
	}
}

func titleText(messages map[string]eventMessage, entry historyEntry) string {
	for _, token := range []string{entry.TitleToken, entry.MessageToken} {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if message, ok := messages[token]; ok {
			if text := strings.TrimSpace(message.TextMessage); text != "" {
				return text
			}
		}
	}
	return ""
}

func englishMessages(messages map[string]map[string]eventMessage) map[string]eventMessage {
	if english, ok := messages["en"]; ok {
		return english
	}
	return nil
}

func severityRank(severity string) int {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "major":
		return 4
	case "minor":
		return 3
	case "potential":
		return 2
	case "trivial":
		return 1
	}
	return 0
}

func latestUpdate(events eventsDocument, products map[string]bool) time.Time {
	var latest time.Time
	for _, event := range events.IncidentEvent.Incidents {
		for id, product := range event.Products {
			if !products[id] {
				continue
			}
			if entry, ok := latestHistory(product.History); ok {
				latest = latestTime(latest, seconds(entry.MessageTime), seconds(entry.StatusTime))
			}
		}
	}
	for _, event := range events.MaintenanceEvent.Maintenance {
		for id, product := range event.Products {
			if !products[id] {
				continue
			}
			if entry, ok := latestHistory(product.History); ok {
				latest = latestTime(latest, seconds(entry.MessageTime), seconds(entry.StatusTime))
			}
		}
	}
	return latest
}

func seconds(value int64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	return time.Unix(value, 0).UTC()
}

func earliest(current time.Time, times ...time.Time) time.Time {
	for _, at := range times {
		if at.IsZero() {
			continue
		}
		if current.IsZero() || at.Before(current) {
			current = at
		}
	}
	return current
}

func latestTime(current time.Time, times ...time.Time) time.Time {
	for _, at := range times {
		if at.IsZero() {
			continue
		}
		if current.IsZero() || at.After(current) {
			current = at
		}
	}
	return current
}

func reportError(err error) adapters.Report {
	var fe *fetchError
	if errors.As(err, &fe) {
		return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}
	}
	return adapters.Report{}
}

func (a *Adobe) getCached(ctx context.Context, target string, ttl time.Duration, limit int64) (fetchResult, error) {
	if result, ok := a.cached(target, ttl); ok {
		return result, nil
	}
	value, err, _ := a.group.Do(target, func() (any, error) {
		if result, ok := a.cached(target, ttl); ok {
			return result, nil
		}
		body, status, retryAfter, err := a.get(ctx, target, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		a.store(target, ttl, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return fetchResult{}, fe
		}
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (a *Adobe) cached(target string, ttl time.Duration) (fetchResult, bool) {
	if ttl <= 0 {
		return fetchResult{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if !a.now().Before(entry.expiresAt) {
		delete(a.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (a *Adobe) store(target string, ttl time.Duration, body []byte, status int) {
	if ttl <= 0 {
		return
	}
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, entry := range a.cache {
		if !now.Before(entry.expiresAt) {
			delete(a.cache, key)
		}
	}
	a.cache[target] = cachedResponse{body: body, status: status, expiresAt: now.Add(ttl)}
}

func (a *Adobe) get(ctx context.Context, target string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("adobe: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("adobe: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("adobe: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("adobe: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewAdobe(nil))
}
