// Package tencent reads Tencent Cloud's regional health dashboard. Each
// service is one region, whose products are grouped by Tencent's own categories
// and whose incidents are the events Tencent recorded for that region.
package tencent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindTencent = "tencent"

// Tencent publishes three states per product. NOTIFY is a warning short of an
// outage so it reads as degraded, while ABNORMAL is a confirmed fault and reads
// as major.
var tencentHealth = map[string]adapters.Health{
	"NORMAL":   adapters.HealthOK,
	"NOTIFY":   adapters.HealthDegraded,
	"ABNORMAL": adapters.HealthMajor,
}

var tencentImpact = map[string]string{
	"NOTIFY":   "degraded",
	"ABNORMAL": "major",
}

var (
	shanghai           = time.FixedZone("Asia/Shanghai", 8*60*60)
	tencentTimeLayouts = []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04:05.999",
		time.RFC3339Nano,
	}
)

type Tencent struct {
	client *http.Client
}

func NewTencent(client *http.Client) *Tencent {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Tencent{client: client}
}

func (t *Tencent) Kind() string { return KindTencent }

type tencentEnvelope struct {
	Response struct {
		RequestID string `json:"RequestId"`
		Error     *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error"`
		Data *tencentData `json:"Data"`
	} `json:"Response"`
}

type tencentData struct {
	Summary      tencentSummary    `json:"Summary"`
	CategoryList []tencentCategory `json:"CategoryList"`
}

type tencentSummary struct {
	NormalCount   int `json:"NormalCount"`
	NotifyCount   int `json:"NotifyCount"`
	AbnormalCount int `json:"AbnormalCount"`
}

type tencentCategory struct {
	CategoryName string           `json:"CategoryName"`
	ProductList  []tencentProduct `json:"ProductList"`
}

type tencentProduct struct {
	ProductID                   string            `json:"ProductId"`
	ProductName                 string            `json:"ProductName"`
	EventListGroupByZoneAndDate []tencentEventDay `json:"EventListGroupByZoneAndDate"`
	ProductEventTitle           string            `json:"ProductEventTitle"`
	CurrentStatus               string            `json:"CurrentStatus"`
	CurrentEvent                *tencentEventDay  `json:"CurrentEvent"`
	Rss                         string            `json:"Rss"`
	TimeRegion                  string            `json:"TimeRegion"`
}

type tencentEventDay struct {
	EventDate     string             `json:"EventDate"`
	RecordStatus  string             `json:"RecordStatus"`
	EventItemList []tencentZoneEvent `json:"EventItemList"`
	StartTime     string             `json:"StartTime"`
	EndTime       string             `json:"EndTime"`
}

type tencentZoneEvent struct {
	ZoneName      string             `json:"ZoneName"`
	Status        string             `json:"Status"`
	Title         string             `json:"Title"`
	ZoneEventList []tencentEventItem `json:"ZoneEventList"`
	StartTime     string             `json:"StartTime"`
	EndTime       string             `json:"EndTime"`
}

type tencentEventItem struct {
	EventTime string `json:"EventTime"`
	EventID   string `json:"EventId"`
	Content   string `json:"Content"`
	Status    string `json:"Status"`
}

func (t *Tencent) Fetch(ctx context.Context, target adapters.Target) (adapters.Report, error) {
	region, err := regionFor(target)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := apiBase(target.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	query := url.Values{}
	query.Set("BelongSite", "1")
	query.Set("RegionId", region)
	query.Set("EndDate", todayInShanghai(time.Now()))
	query.Set("NumOfDay", "7")
	apiURL := base + "/v1/api/status/DescribeProductEventForRegionInPeriod?" + query.Encode()

	body, status, retryAfter, err := t.get(ctx, apiURL)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var envelope tencentEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("tencent: decode %s: %w", apiURL, err)
	}
	if apiErr := envelope.Response.Error; apiErr != nil && (apiErr.Code != "" || apiErr.Message != "") {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("tencent: %s answered %s: %s", apiURL, apiErr.Code, apiErr.Message)
	}
	if envelope.Response.Data == nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("tencent: %s returned no data", apiURL)
	}

	rep := adapters.Report{
		PageID:            "status.tencentcloud.com/" + region,
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(target.Include)
	position := 0
	var statuses []adapters.Health
	seenIncidents := make(map[string]int)

	for _, category := range envelope.Response.Data.CategoryList {
		group := strings.TrimSpace(category.CategoryName)
		for _, product := range category.ProductList {
			position++
			name := strings.TrimSpace(product.ProductName)
			if name == "" {
				name = strings.TrimSpace(product.ProductID)
			}
			health := tencentHealthOf(product.CurrentStatus)
			statuses = append(statuses, health)

			if len(include) == 0 || include[strings.ToLower(name)] {
				sourceID := strings.TrimSpace(product.ProductID)
				if sourceID == "" {
					sourceID = name
				}
				rep.Components = append(rep.Components, adapters.ComponentStatus{
					SourceID: sourceID,
					Name:     name,
					Group:    group,
					Position: position,
					Status:   health,
				})
			}

			addProductIncidents(&rep, seenIncidents, product, region, target.URL)
		}
	}

	if position == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("tencent: region %q lists no products", region)
	}
	rep.Global = adapters.Worst(statuses...)

	return rep, nil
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
	return "", fmt.Errorf("tencent: target %q names no region; set endpoint or a region query parameter", target.URL)
}

func apiBase(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("tencent: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("tencent: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func todayInShanghai(now time.Time) string {
	return now.In(shanghai).Format("2006-01-02")
}

func tencentHealthOf(state string) adapters.Health {
	if health, ok := tencentHealth[strings.ToUpper(strings.TrimSpace(state))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func addProductIncidents(rep *adapters.Report, seen map[string]int, product tencentProduct, region, pageURL string) {
	productName := strings.TrimSpace(product.ProductName)
	if productName == "" {
		productName = strings.TrimSpace(product.ProductID)
	}
	incidentURL := strings.TrimSpace(product.Rss)
	if incidentURL == "" {
		incidentURL = pageURL
	}

	addDay := func(day tencentEventDay) {
		if len(day.EventItemList) == 0 {
			return
		}
		for _, zone := range day.EventItemList {
			item, ok := incidentOf(day, zone, product, productName, region, incidentURL)
			if !ok {
				continue
			}
			if index, exists := seen[item.SourceID]; exists {
				existing := rep.Incidents[index]
				if existing.Status == "resolved" && item.Status != "resolved" {
					rep.Incidents[index] = item
				}
				continue
			}
			seen[item.SourceID] = len(rep.Incidents)
			rep.Incidents = append(rep.Incidents, item)
		}
	}

	for _, day := range product.EventListGroupByZoneAndDate {
		addDay(day)
	}
	if product.CurrentEvent != nil {
		addDay(*product.CurrentEvent)
	}
}

func incidentOf(day tencentEventDay, zone tencentZoneEvent, product tencentProduct, productName, region, incidentURL string) (adapters.Incident, bool) {
	latest := time.Time{}
	started := time.Time{}
	status := strings.ToUpper(strings.TrimSpace(zone.Status))
	if status == "" {
		status = strings.ToUpper(strings.TrimSpace(day.RecordStatus))
	}
	worstStatus := status
	if dayStatus := strings.ToUpper(strings.TrimSpace(day.RecordStatus)); severity(dayStatus) > severity(worstStatus) {
		worstStatus = dayStatus
	}
	latestStatus := status
	if len(zone.ZoneEventList) == 0 && latestStatus != "NOTIFY" && latestStatus != "ABNORMAL" {
		return adapters.Incident{}, false
	}

	for _, item := range zone.ZoneEventList {
		at := tencentTime(item.EventTime)
		itemStatus := strings.ToUpper(strings.TrimSpace(item.Status))
		if itemStatus != "" {
			if severity(itemStatus) > severity(worstStatus) {
				worstStatus = itemStatus
			}
		}
		if at.IsZero() {
			continue
		}
		if started.IsZero() || at.Before(started) {
			started = at
		}
		if latest.IsZero() || at.After(latest) {
			latest = at
			if itemStatus != "" {
				latestStatus = itemStatus
			}
		}
	}

	if started.IsZero() {
		started = tencentTime(zone.StartTime)
	}
	if started.IsZero() {
		started = tencentTime(day.StartTime)
	}
	resolvedAt := tencentTime(day.EndTime)
	if resolvedAt.IsZero() {
		resolvedAt = tencentTime(zone.EndTime)
	}

	resolved := false
	if latestStatus == "NORMAL" && !latest.IsZero() {
		resolved = true
		resolvedAt = latest
	}
	if !resolved && (latestStatus == "" || strings.HasPrefix(latestStatus, "NORMAL")) && !resolvedAt.IsZero() && resolvedAt.Before(time.Now().UTC()) {
		resolved = true
	}
	if !resolved {
		resolvedAt = time.Time{}
	}

	statusText := "investigating"
	switch {
	case resolved:
		statusText = "resolved"
	case latestStatus == "NOTIFY":
		statusText = "monitoring"
	}

	impact := tencentImpact[worstStatus]

	eventDate := strings.TrimSpace(day.EventDate)
	if eventDate == "" && !started.IsZero() {
		eventDate = started.UTC().Format("2006-01-02")
	}

	idParts := []string{"tencent", strings.TrimSpace(region), strings.TrimSpace(product.ProductID)}
	if idParts[2] == "" {
		idParts[2] = productName
	}
	idParts = append(idParts, eventDate, started.UTC().Format(time.RFC3339))
	zoneName := strings.TrimSpace(zone.ZoneName)
	if zoneName != "" {
		idParts = append(idParts, zoneName)
	}
	sourceID := strings.Join(idParts, ":")

	name := strings.TrimSpace(zone.Title)
	if name == "" {
		name = productName
		if region != "" {
			name += " in " + region
		}
	}
	if zoneName != "" {
		if !containsFold(name, zoneName) {
			name += " (" + zoneName + ")"
		}
	} else if region != "" && !containsFold(name, region) {
		name += " (" + region + ")"
	}

	var resolvedPtr *time.Time
	if resolved && !resolvedAt.IsZero() {
		end := resolvedAt
		resolvedPtr = &end
	}

	return adapters.Incident{
		SourceID:   sourceID,
		Name:       name,
		Status:     statusText,
		Impact:     impact,
		StartedAt:  started,
		ResolvedAt: resolvedPtr,
		URL:        incidentURL,
	}, true
}

func severity(state string) int {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "ABNORMAL":
		return 2
	case "NOTIFY":
		return 1
	default:
		return 0
	}
}

func containsFold(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

func tencentTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" || strings.Contains(value, "1970") {
		return time.Time{}
	}
	for _, layout := range tencentTimeLayouts {
		if at, err := time.Parse(layout, value); err == nil {
			if at.Year() <= 1970 {
				return time.Time{}
			}
			return at.UTC()
		}
	}
	return time.Time{}
}

func (t *Tencent) get(ctx context.Context, target string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("tencent: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("tencent: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("tencent: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("tencent: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewTencent(nil))
}
