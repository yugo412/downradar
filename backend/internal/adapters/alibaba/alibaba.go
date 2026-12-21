// Package alibaba reads Alibaba Cloud's regional health status API. Each
// service is one region, whose products are grouped by Alibaba's own
// categories and whose active events are the region's incidents.
package alibaba

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindAlibaba = "alibaba"

var alibabaImpact = map[string]string{
	"NOTIFICATION": "degraded",
	"ALARM":        "major",
}

type Alibaba struct {
	client *http.Client
}

func NewAlibaba(client *http.Client) *Alibaba {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Alibaba{client: client}
}

func (a *Alibaba) Kind() string { return KindAlibaba }

type alibabaEnvelope[T any] struct {
	Code    int    `json:"code"`
	Success bool   `json:"success"`
	Info    string `json:"info"`
	Data    T      `json:"data"`
}

type alibabaCategory struct {
	Type struct {
		TypeID   string `json:"typeId"`
		TypeName string `json:"typeName"`
	} `json:"type"`
	ProductList []alibabaProduct `json:"productList"`
}

type alibabaProduct struct {
	ProductID   string `json:"productId"`
	ProductName string `json:"productName"`
}

type alibabaProductStatus struct {
	EventID     flexString `json:"eventId"`
	ImpactLevel string     `json:"impactLevel"`
}

type alibabaStatusEntry struct {
	EventDetails  map[string]alibabaEvent           `json:"eventDetails"`
	ProductStatus map[string][]alibabaProductStatus `json:"productStatus"`
}

type alibabaEvent struct {
	ID             flexString            `json:"id"`
	Title          string                `json:"title"`
	EventType      string                `json:"eventType"`
	StartTime      int64                 `json:"startTime"`
	EndTime        int64                 `json:"endTime"`
	LastUpdateTime int64                 `json:"lastUpdateTime"`
	EventUpdates   []alibabaEventUpdate  `json:"eventUpdates"`
	Products       []alibabaEventProduct `json:"products"`
	Regions        []alibabaEventRegion  `json:"regions"`
}

type alibabaEventUpdate struct {
	ID          flexString `json:"id"`
	DisplayType string     `json:"displayType"`
	Content     string     `json:"content"`
	PublishTime int64      `json:"publishTime"`
}

type alibabaEventProduct struct {
	ProductID   string `json:"productId"`
	ProductName string `json:"productName"`
}

type alibabaEventRegion struct {
	RegionID   string `json:"regionId"`
	RegionName string `json:"regionName"`
}

type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*f = ""
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	*f = flexString(n.String())
	return nil
}

func (a *Alibaba) Fetch(ctx context.Context, target adapters.Target) (adapters.Report, error) {
	region, err := regionFor(target)
	if err != nil {
		return adapters.Report{}, err
	}
	base, err := apiBase(target.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	productsURL := base + "/api/status/listProductForAllTypeInRegion?regionId=" + url.QueryEscape(region)
	productsBody, status, retryAfter, err := a.get(ctx, productsURL)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: productsBody}, err
	}
	var productsEnvelope alibabaEnvelope[[]alibabaCategory]
	if err := json.Unmarshal(productsBody, &productsEnvelope); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: productsBody},
			fmt.Errorf("alibaba: decode %s: %w", productsURL, err)
	}
	if err := checkEnvelope(productsEnvelope.Code, productsEnvelope.Success, productsEnvelope.Info, productsURL); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: productsBody}, err
	}

	statusURL := base + "/api/status/listCurrentProductStatus?regionId=" + url.QueryEscape(region)
	statusBody, statusCode, retryAfter, err := a.get(ctx, statusURL)
	if err != nil {
		return adapters.Report{HTTPStatus: statusCode, RetryAfter: retryAfter, Raw: productsBody}, err
	}
	var statusEnvelope alibabaEnvelope[[]alibabaStatusEntry]
	if err := json.Unmarshal(statusBody, &statusEnvelope); err != nil {
		return adapters.Report{HTTPStatus: statusCode, Raw: productsBody},
			fmt.Errorf("alibaba: decode %s: %w", statusURL, err)
	}
	if err := checkEnvelope(statusEnvelope.Code, statusEnvelope.Success, statusEnvelope.Info, statusURL); err != nil {
		return adapters.Report{HTTPStatus: statusCode, Raw: productsBody}, err
	}

	var current alibabaStatusEntry
	if len(statusEnvelope.Data) > 0 {
		current = statusEnvelope.Data[0]
	}
	productHealth := alibabaProductHealth(current.ProductStatus)

	rep := adapters.Report{
		PageID:            "status.alibabacloud.com/" + region,
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        statusCode,
		Raw:               productsBody,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(target.Include)
	position := 0
	var statuses []adapters.Health

	for _, category := range productsEnvelope.Data {
		group := strings.TrimSpace(category.Type.TypeName)
		if group == "" {
			group = strings.TrimSpace(category.Type.TypeID)
		}
		for _, product := range category.ProductList {
			position++
			name := strings.TrimSpace(product.ProductName)
			sourceID := strings.TrimSpace(product.ProductID)
			if name == "" {
				name = sourceID
			}
			if sourceID == "" {
				sourceID = name
			}
			health := productHealth[sourceID]
			if health == "" {
				health = adapters.HealthOK
			}
			statuses = append(statuses, health)

			if len(include) == 0 || include[strings.ToLower(name)] {
				rep.Components = append(rep.Components, adapters.ComponentStatus{
					SourceID: sourceID,
					Name:     name,
					Group:    group,
					Position: position,
					Status:   health,
				})
			}
		}
	}

	if position == 0 {
		return adapters.Report{HTTPStatus: statusCode, Raw: productsBody},
			fmt.Errorf("alibaba: region %q lists no products", region)
	}
	rep.Global = adapters.Worst(statuses...)
	rep.Incidents = a.incidents(ctx, base, region, current.EventDetails)

	return rep, nil
}

func checkEnvelope(code int, success bool, info, target string) error {
	if code != 200 || !success {
		if strings.TrimSpace(info) == "" {
			info = "request was not successful"
		}
		return fmt.Errorf("alibaba: %s answered %d: %s", target, code, info)
	}
	return nil
}

func alibabaProductHealth(productStatus map[string][]alibabaProductStatus) map[string]adapters.Health {
	health := make(map[string]adapters.Health, len(productStatus))
	for productID, entries := range productStatus {
		state := adapters.HealthOK
		for _, entry := range entries {
			switch strings.ToUpper(strings.TrimSpace(entry.ImpactLevel)) {
			case "ALARM":
				state = adapters.HealthMajor
			case "NOTIFICATION":
				if state != adapters.HealthMajor {
					state = adapters.HealthDegraded
				}
			}
		}
		if strings.TrimSpace(productID) != "" {
			health[productID] = state
		}
	}
	return health
}

func (a *Alibaba) incidents(ctx context.Context, base, region string, eventDetails map[string]alibabaEvent) []adapters.Incident {
	events := make(map[string]alibabaEvent)
	order := []string{}

	addEvent := func(key string, event alibabaEvent, scoped bool) {
		id := strings.TrimSpace(string(event.ID))
		if id == "" {
			id = strings.TrimSpace(key)
		}
		if id == "" {
			return
		}
		if !scoped && !eventMatchesRegion(event, region) {
			return
		}
		if _, exists := events[id]; exists {
			return
		}
		event.ID = flexString(id)
		events[id] = event
		order = append(order, id)
	}

	detailKeys := make([]string, 0, len(eventDetails))
	for key := range eventDetails {
		detailKeys = append(detailKeys, key)
	}
	sort.Strings(detailKeys)
	for _, key := range detailKeys {
		addEvent(key, eventDetails[key], true)
	}

	if inProgress, err := a.inProgress(ctx, base, region); err == nil {
		for key, event := range inProgress {
			addEvent(key, event, false)
		}
	}

	out := make([]adapters.Incident, 0, len(order))
	for _, id := range order {
		if incident, ok := incidentOf(events[id], id, region); ok {
			out = append(out, incident)
		}
	}
	return out
}

func (a *Alibaba) inProgress(ctx context.Context, base, region string) (map[string]alibabaEvent, error) {
	apiURL := base + "/api/status/listEventInProgress"
	body, _, _, err := a.get(ctx, apiURL)
	if err != nil {
		return nil, err
	}
	var envelope alibabaEnvelope[[]json.RawMessage]
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("alibaba: decode %s: %w", apiURL, err)
	}
	if err := checkEnvelope(envelope.Code, envelope.Success, envelope.Info, apiURL); err != nil {
		return nil, err
	}

	events := make(map[string]alibabaEvent)
	var ids []string
	for _, raw := range envelope.Data {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		if trimmed[0] == '{' {
			var event alibabaEvent
			if err := json.Unmarshal(trimmed, &event); err != nil {
				continue
			}
			id := strings.TrimSpace(string(event.ID))
			if id == "" {
				continue
			}
			events[id] = event
			continue
		}
		var id flexString
		if err := json.Unmarshal(trimmed, &id); err != nil {
			continue
		}
		if strings.TrimSpace(string(id)) != "" {
			ids = append(ids, string(id))
		}
	}

	for _, id := range ids {
		detailURL := base + "/api/status/getEventDetail?eventId=" + url.QueryEscape(id)
		body, _, _, err := a.get(ctx, detailURL)
		if err != nil {
			continue
		}
		var detail alibabaEnvelope[[]alibabaEvent]
		if err := json.Unmarshal(body, &detail); err != nil {
			continue
		}
		if checkEnvelope(detail.Code, detail.Success, detail.Info, detailURL) != nil || len(detail.Data) == 0 {
			continue
		}
		event := detail.Data[0]
		if strings.TrimSpace(string(event.ID)) == "" {
			event.ID = flexString(id)
		}
		events[strings.TrimSpace(string(event.ID))] = event
	}

	return events, nil
}

func eventMatchesRegion(event alibabaEvent, region string) bool {
	if len(event.Regions) == 0 {
		return true
	}
	for _, r := range event.Regions {
		if strings.EqualFold(strings.TrimSpace(r.RegionID), strings.TrimSpace(region)) {
			return true
		}
	}
	return false
}

func incidentOf(event alibabaEvent, id, region string) (adapters.Incident, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		id = strings.TrimSpace(string(event.ID))
	}
	if id == "" {
		return adapters.Incident{}, false
	}

	regionLabel := region
	for _, r := range event.Regions {
		if strings.EqualFold(strings.TrimSpace(r.RegionID), strings.TrimSpace(region)) && strings.TrimSpace(r.RegionName) != "" {
			regionLabel = strings.TrimSpace(r.RegionName)
			break
		}
	}

	eventType := strings.ToUpper(strings.TrimSpace(event.EventType))
	name := strings.TrimSpace(event.Title)
	if name == "" {
		var products []string
		for _, p := range event.Products {
			if n := strings.TrimSpace(p.ProductName); n != "" {
				products = append(products, n)
			}
		}
		if len(products) > 0 {
			name = strings.Join(products, ", ") + " in " + regionLabel
		} else {
			name = "Alibaba Cloud incident " + id + " in " + regionLabel
		}
	}

	started := alibabaTime(event.StartTime)
	if started.IsZero() {
		started = alibabaTime(event.LastUpdateTime)
	}
	if started.IsZero() {
		started = time.Now().UTC()
	}

	resolvedAt := alibabaTime(event.EndTime)
	resolved := !resolvedAt.IsZero()
	statusText := "investigating"
	if resolved {
		statusText = "resolved"
	} else if eventType == "NOTIFICATION" {
		statusText = "monitoring"
	}

	var resolvedPtr *time.Time
	if resolved {
		end := resolvedAt
		resolvedPtr = &end
	}

	return adapters.Incident{
		SourceID:   "alibaba:" + strings.TrimSpace(region) + ":" + id,
		Name:       name,
		Status:     statusText,
		Impact:     alibabaImpact[eventType],
		StartedAt:  started,
		ResolvedAt: resolvedPtr,
		URL:        "https://status.alibabacloud.com/#/eventDetail?eventId=" + id,
	}, true
}

func alibabaTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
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
	return "", fmt.Errorf("alibaba: target %q names no region; set endpoint or a region query parameter", target.URL)
}

func apiBase(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("alibaba: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("alibaba: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func (a *Alibaba) get(ctx context.Context, target string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("alibaba: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US")
	req.Header.Set("Referer", "https://status.alibabacloud.com/")
	req.Header.Set("Origin", "https://status.alibabacloud.com")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("alibaba: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("alibaba: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("alibaba: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewAlibaba(nil))
}
