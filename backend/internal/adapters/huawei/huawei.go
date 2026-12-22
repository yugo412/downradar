// Package huawei reads Huawei Cloud's international status page. Each service
// is one region: its components are the region's service catalog grouped by
// category, and its incidents are the active and recent resolved events that
// name the region or are global.
package huawei

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindHuawei = "huawei"

const (
	defaultEventTTL   = 90 * time.Second
	defaultCatalogTTL = 15 * time.Minute
	servicesPath      = "/v1/shd/services"
	currentPath       = "/v1/shd/current-events"
	pastPath          = "/v1/shd/past-events"
	incidentPage      = "https://status.service.huaweicloud.com/intl/"
)

// Event levels are 1 for a warning and 2 for a failure. A warning degrades the
// affected service and a failure makes it major.
var eventHealth = map[int]adapters.Health{
	1: adapters.HealthDegraded,
	2: adapters.HealthMajor,
}

var eventImpact = map[int]string{
	1: "degraded",
	2: "major",
}

// serviceGroups keeps Huawei's service abbreviations in a small, stable set of
// component groups. Unknown future abbreviations fall back to Other.
var serviceGroups = map[string]string{
	"AAD": "Networking", "AOM": "Management", "AOS": "Compute", "APIExplorer": "Developer Tools",
	"APIG": "Integration", "APM": "Management", "AS": "Compute", "Anti-DDoS": "Networking",
	"BCS": "Compute", "BMS": "Compute", "CAE": "Compute", "CBH": "Security",
	"CBR": "Storage", "CBS": "AI/ML", "CC": "Networking", "CCE": "Compute",
	"CCI": "Compute", "CCM": "Security", "CDM": "Storage", "CDN": "Networking",
	"CEC": "AI/ML", "CES": "Management", "CFW": "Networking", "CGS": "Security",
	"CNAD": "Networking", "COC": "Management", "CPH": "Compute", "CSBS": "Storage",
	"CSE": "Compute", "CSS": "Analytics", "CTS": "Management", "CloudTable": "Database",
	"CodeArts": "Developer Tools", "CodeArtsArtifact": "Developer Tools", "CodeArtsBuild": "Developer Tools",
	"CodeArtsCheck": "Developer Tools", "CodeArtsDeploy": "Developer Tools", "CodeArtsPerfTest": "Developer Tools",
	"CodeArtsPipeline": "Developer Tools", "CodeArtsRepo": "Developer Tools", "CodeArtsReq": "Developer Tools",
	"CodeArtsTestPlan": "Developer Tools", "Compass": "Management", "Config": "Management",
	"DAS": "Database", "DBSS": "Security", "DC": "Networking", "DCAAS": "Networking",
	"DCC": "Compute", "DCFacility": "Compute", "DCS": "Database", "DDM": "Database",
	"DDS": "Database", "DEC": "Compute", "DES": "Storage", "DEW": "Security",
	"DIS": "Analytics", "DLI": "Analytics", "DLV": "Analytics", "DMS": "Integration",
	"DNS": "Networking", "DRS": "Database", "DSC": "Security", "DSS": "Storage",
	"DWS": "Database", "DataArtsStudio": "Analytics", "DeH": "Compute", "ECS": "Compute",
	"EG": "Integration", "EIP": "Networking", "ELB": "Networking", "EPS": "Management",
	"ER": "Networking", "ESW": "Networking", "EVS": "Storage", "EdgeSec": "Security",
	"FACS": "Compute", "FRS": "AI/ML", "FunctionGraph": "Compute", "GA": "Networking",
	"GACS": "Compute", "GES": "AI/ML", "GaussDB": "Database", "GaussDBforInflux": "Database",
	"GaussDBforMongo": "Database", "GaussDBforRedis": "Database", "GeminiDB": "Database",
	"HSS": "Security", "HiLens": "AI/ML", "IAM": "Security", "IEF": "IoT",
	"IMS": "Compute", "IVM": "AI/ML", "Image": "AI/ML", "ImageSearch": "AI/ML",
	"InnoStageWorkbench": "AI/ML", "IoTDA": "IoT", "IoTDM": "IoT", "KooCLI": "Developer Tools",
	"KooDrive": "Compute", "LTS": "Management", "LakeFormation": "Analytics", "Live": "Media",
	"MAS": "Management", "MPC": "Media", "MRS": "Analytics", "MSGSMS": "Management",
	"MTD": "Security", "Meeting": "Media", "MgC": "Management", "ModelArts": "AI/ML",
	"Moderation": "AI/ML", "NAT": "Networking", "NLP": "AI/ML", "Network": "Networking",
	"OA": "Management", "OBS": "Storage", "OCR": "AI/ML", "OMS": "Storage",
	"Organizations": "Management", "RAM": "Management", "RDS": "Database", "RDSforMariaDB": "Database",
	"RDSforMySQL": "Database", "RDSforPostgreSQL": "Database", "RGC": "Management",
	"ROMAConnect": "Integration", "ROMAExchange": "Integration", "SCM": "Security",
	"SDRS": "Storage", "SFS": "Storage", "SFSTurbo": "Storage", "SIS": "AI/ML",
	"SMN": "Integration", "SMS": "Compute", "SWR": "Developer Tools", "SecMaster": "Security",
	"ServiceStage": "Compute", "TMS": "Management", "TaurusDB": "Database", "UCS": "Compute",
	"UGO": "Management", "VBS": "Storage", "VIAS": "Media", "VOD": "Media",
	"VPC": "Networking", "VPCEP": "Networking", "VPN": "Networking", "WAF": "Security",
	"WSA": "Networking", "Workspace": "Compute", "eiHealth": "AI/ML",
}

type Huawei struct {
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

func NewHuawei(client *http.Client) *Huawei {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return newHuawei(client, defaultEventTTL, defaultCatalogTTL, time.Now)
}

func newHuawei(client *http.Client, eventTTL, catalogTTL time.Duration, now func() time.Time) *Huawei {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &Huawei{
		client:     client,
		eventTTL:   eventTTL,
		catalogTTL: catalogTTL,
		now:        now,
		cache:      map[string]cachedResponse{},
	}
}

func (h *Huawei) Kind() string { return KindHuawei }

type serviceRow struct {
	RegionCode   string `json:"region_code"`
	RegionEnName string `json:"region_en_name"`
	LocaleEn     string `json:"locale_en"`
	ServiceCode  string `json:"service_code"`
	ServiceID    string `json:"service_id"`
	ServiceEn    string `json:"service_en_name"`
	ServiceAbbr  string `json:"service_abbr"`
	OnlineTime   string `json:"online_time"`
	OfflineTime  string `json:"offline_time"`
}

type event struct {
	EventID        flexString `json:"event_id"`
	EventLevel     int        `json:"event_level"`
	EventType      int        `json:"event_type"`
	DescZh         string     `json:"desc_zh"`
	DescEn         string     `json:"desc_en"`
	EventOccurTime string     `json:"event_occur_time"`
	LastUpdateTime string     `json:"last_update_time"`
	HasReport      bool       `json:"has_report"`
	EventProgress  []progress `json:"event_progress"`
	ExtInfos       []extInfo  `json:"event_ext_infos"`
}

type progress struct {
	ProgressZh      string `json:"progress_zh"`
	ProgressEn      string `json:"progress_en"`
	ProgressOccurAt string `json:"progress_occur_time"`
}

type extInfo struct {
	RegionID         string            `json:"region_id"`
	RegionCode       string            `json:"region_code"`
	RegionEnName     string            `json:"region_en_name"`
	ImpactedServices []impactedService `json:"impacted_services"`
}

type impactedService struct {
	ServiceID   string `json:"service_id"`
	ServiceEn   string `json:"service_en_name"`
	ServiceAbbr string `json:"service_abbr"`
}

type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	*f = flexString(trimmed)
	return nil
}

func (h *Huawei) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	region, err := regionFor(t)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := apiBase(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	servicesURL := base + servicesPath + "?offset=0&limit=10000"
	catalog, err := h.getCached(ctx, servicesURL, "application/json", h.catalogTTL, 8<<20)
	if err != nil {
		return reportError(err), err
	}
	var rows []serviceRow
	if err := json.Unmarshal(catalog.body, &rows); err != nil {
		return adapters.Report{HTTPStatus: catalog.status, Raw: catalog.body},
			fmt.Errorf("huawei: decode services catalog: %w", err)
	}

	components, found, regionExists := catalogComponents(rows, region)
	if !found {
		if regionExists {
			return adapters.Report{HTTPStatus: catalog.status, Raw: catalog.body},
				fmt.Errorf("huawei: region %q lists no services", region)
		}
		return adapters.Report{HTTPStatus: catalog.status, Raw: catalog.body},
			fmt.Errorf("huawei: region %q is not in the status catalog", region)
	}

	currentURL := base + currentPath
	current, err := h.getCached(ctx, currentURL, "application/json", h.eventTTL, 8<<20)
	if err != nil {
		return reportError(err), err
	}
	var currentEvents []event
	if err := json.Unmarshal(current.body, &currentEvents); err != nil {
		return adapters.Report{HTTPStatus: current.status, Raw: current.body},
			fmt.Errorf("huawei: decode current events: %w", err)
	}

	var pastEvents []event
	pastURL := base + pastPath
	if past, pastErr := h.getCached(ctx, pastURL, "application/json", h.eventTTL, 8<<20); pastErr == nil {
		if jsonErr := json.Unmarshal(past.body, &pastEvents); jsonErr != nil {
			pastEvents = nil
		}
	}

	rep := adapters.Report{
		PageID:            "status.service.huaweicloud.com/" + region,
		FetchedAt:         h.now().UTC(),
		HTTPStatus:        current.status,
		Raw:               current.body,
		ReplaceComponents: true,
	}

	healthByID, healthByName := activeServiceHealth(currentEvents, region)
	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	for i := range components {
		component := components[i]
		component.Status = componentHealth(component, healthByID, healthByName)
		statuses = append(statuses, component.Status)
		if len(include) > 0 && !include[strings.ToLower(component.Name)] {
			continue
		}
		rep.Components = append(rep.Components, component)
	}
	rep.Global = adapters.Worst(statuses...)

	seen := make(map[string]bool)
	for _, ev := range currentEvents {
		if !eventMatchesRegion(ev, region) {
			continue
		}
		incident, ok := incidentOf(ev, region, "active")
		if !ok || seen[incident.SourceID] {
			continue
		}
		seen[incident.SourceID] = true
		rep.Incidents = append(rep.Incidents, incident)
	}
	for _, ev := range pastEvents {
		if !eventMatchesRegion(ev, region) {
			continue
		}
		incident, ok := incidentOf(ev, region, "resolved")
		if !ok || seen[incident.SourceID] {
			continue
		}
		seen[incident.SourceID] = true
		rep.Incidents = append(rep.Incidents, incident)
	}

	return rep, nil
}

func catalogComponents(rows []serviceRow, region string) ([]adapters.ComponentStatus, bool, bool) {
	regionExists := false
	active := 0
	for _, row := range rows {
		if !strings.EqualFold(strings.TrimSpace(row.RegionCode), region) {
			continue
		}
		regionExists = true
		if strings.TrimSpace(row.OfflineTime) != "" {
			continue
		}
		active++
	}
	if active == 0 {
		return nil, false, regionExists
	}

	components := make([]adapters.ComponentStatus, 0, active)
	for _, row := range rows {
		if !strings.EqualFold(strings.TrimSpace(row.RegionCode), region) {
			continue
		}
		if strings.TrimSpace(row.OfflineTime) != "" {
			continue
		}
		abbr := strings.TrimSpace(row.ServiceAbbr)
		name := strings.TrimSpace(row.ServiceEn)
		if name == "" {
			name = abbr
		}
		sourceID := strings.TrimSpace(row.ServiceID)
		if sourceID == "" {
			sourceID = strings.TrimSpace(row.ServiceCode)
		}
		if sourceID == "" {
			sourceID = abbr
		}
		if name == "" {
			continue
		}
		components = append(components, adapters.ComponentStatus{
			SourceID: sourceID,
			Name:     name,
			Group:    serviceGroup(abbr),
			Position: len(components) + 1,
		})
	}
	return components, len(components) > 0, true
}

func serviceGroup(abbr string) string {
	if group, ok := serviceGroups[strings.TrimSpace(abbr)]; ok {
		return group
	}
	return "Other"
}

func activeServiceHealth(events []event, region string) (map[string]adapters.Health, map[string]adapters.Health) {
	byID := map[string]adapters.Health{}
	byName := map[string]adapters.Health{}
	for _, ev := range events {
		health := healthForLevel(ev.EventLevel)
		for _, info := range ev.ExtInfos {
			if code := strings.TrimSpace(info.RegionCode); code != "" && !strings.EqualFold(code, region) {
				continue
			}
			for _, service := range info.ImpactedServices {
				if id := strings.TrimSpace(service.ServiceID); id != "" {
					mergeHealth(byID, id, health)
				}
				if name := strings.ToLower(strings.TrimSpace(service.ServiceEn)); name != "" {
					mergeHealth(byName, name, health)
				}
				if abbr := strings.ToLower(strings.TrimSpace(service.ServiceAbbr)); abbr != "" {
					mergeHealth(byName, abbr, health)
				}
			}
		}
	}
	return byID, byName
}

func mergeHealth(out map[string]adapters.Health, key string, health adapters.Health) {
	if current, ok := out[key]; ok && current.Severity() >= health.Severity() {
		return
	}
	out[key] = health
}

func componentHealth(component adapters.ComponentStatus, byID, byName map[string]adapters.Health) adapters.Health {
	health := adapters.HealthOK
	if h, ok := byID[component.SourceID]; ok {
		health = adapters.Worst(health, h)
	}
	if h, ok := byName[strings.ToLower(component.Name)]; ok {
		health = adapters.Worst(health, h)
	}
	return health
}

func healthForLevel(level int) adapters.Health {
	if health, ok := eventHealth[level]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func impactForLevel(level int) string {
	return eventImpact[level]
}

func eventMatchesRegion(ev event, region string) bool {
	if len(ev.ExtInfos) == 0 {
		return true
	}
	for _, info := range ev.ExtInfos {
		code := strings.TrimSpace(info.RegionCode)
		if code == "" || strings.EqualFold(code, region) {
			return true
		}
	}
	return false
}

func incidentOf(ev event, region, kind string) (adapters.Incident, bool) {
	id := strings.TrimSpace(string(ev.EventID))
	if id == "" {
		return adapters.Incident{}, false
	}
	name := strings.TrimSpace(ev.DescEn)
	if name == "" {
		name = strings.TrimSpace(ev.DescZh)
	}
	if name == "" {
		name = "Huawei Cloud event " + id
	}
	started := parseTime(ev.EventOccurTime)
	if started.IsZero() && len(ev.EventProgress) > 0 {
		started = parseTime(ev.EventProgress[0].ProgressOccurAt)
	}
	status := "investigating"
	var resolvedAt *time.Time
	if kind == "resolved" {
		status = "resolved"
		at := parseTime(ev.LastUpdateTime)
		if at.IsZero() {
			for i := len(ev.EventProgress) - 1; i >= 0; i-- {
				if t := parseTime(ev.EventProgress[i].ProgressOccurAt); !t.IsZero() {
					at = t
					break
				}
			}
		}
		if !at.IsZero() {
			resolvedAt = &at
		}
	} else if ev.EventLevel == 1 {
		status = "monitoring"
	}
	incidentURL := incidentPage
	if ev.HasReport {
		incidentURL += "#/event-reporting/" + id
	}
	return adapters.Incident{
		SourceID:   "huawei:" + id,
		Name:       name,
		Status:     status,
		Impact:     impactForLevel(ev.EventLevel),
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        incidentURL,
	}, true
}

func parseTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if at, err := time.Parse(layout, value); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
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
	return "", fmt.Errorf("huawei: target %q names no region; set endpoint or a region query parameter", target.URL)
}

func apiBase(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("huawei: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("huawei: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host + "/intl", nil
}

func reportError(err error) adapters.Report {
	var fe *fetchError
	if errors.As(err, &fe) {
		return adapters.Report{HTTPStatus: fe.status, RetryAfter: fe.retryAfter}
	}
	return adapters.Report{}
}

// getCached fetches a URL once per TTL. Concurrent misses wait on the same
// request, so every region service shares one catalog and event download
// instead of fetching them dozens of times.
func (h *Huawei) getCached(ctx context.Context, target, accept string, ttl time.Duration, limit int64) (fetchResult, error) {
	if result, ok := h.cached(target, ttl); ok {
		return result, nil
	}
	value, err, _ := h.group.Do(target, func() (any, error) {
		if result, ok := h.cached(target, ttl); ok {
			return result, nil
		}
		body, status, retryAfter, err := h.get(ctx, target, accept, limit)
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		h.store(target, ttl, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return fetchResult{}, err
	}
	return value.(fetchResult), nil
}

func (h *Huawei) cached(target string, ttl time.Duration) (fetchResult, bool) {
	if ttl <= 0 {
		return fetchResult{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.cache[target]
	if !ok {
		return fetchResult{}, false
	}
	if !h.now().Before(entry.expiresAt) {
		delete(h.cache, target)
		return fetchResult{}, false
	}
	return fetchResult{body: entry.body, status: entry.status}, true
}

func (h *Huawei) store(target string, ttl time.Duration, body []byte, status int) {
	if ttl <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for key, entry := range h.cache {
		if !now.Before(entry.expiresAt) {
			delete(h.cache, key)
		}
	}
	h.cache[target] = cachedResponse{body: body, status: status, expiresAt: now.Add(ttl)}
}

func (h *Huawei) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("huawei: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("huawei: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("huawei: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("huawei: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewHuawei(nil))
}
