// Package meta reads Meta's business product status pages on metastatus.com.
// The site is a React app over static JSON: one file lists every product and
// the services under it, and each product has its own outage files. The adapter
// serves one product page at a time and reads that product's part of the data.
package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindMeta = "meta"

const defaultAPIBase = "https://metastatus.com/data/"

// The page names its states in its own words. Low and medium disruptions are
// the less severe stops on the way to a high disruption.
var metaHealth = map[string]adapters.Health{
	"no known issues":             adapters.HealthOK,
	"low disruptions":             adapters.HealthDegraded,
	"medium disruptions":          adapters.HealthPartial,
	"some disruptions":            adapters.HealthPartial,
	"high disruptions":            adapters.HealthMajor,
	"major disruptions":           adapters.HealthMajor,
	"recovering from disruptions": adapters.HealthDegraded,
	"resolved":                    adapters.HealthOK,
}

// The same words carry an incident's impact, minus the states that are not a
// fault. A resolved outage keeps the impact of the update that opened it.
var metaImpact = map[string]string{
	"low disruptions":             "degraded",
	"medium disruptions":          "partial",
	"some disruptions":            "partial",
	"high disruptions":            "major",
	"major disruptions":           "major",
	"recovering from disruptions": "degraded",
}

type Meta struct {
	client *http.Client
}

func NewMeta(client *http.Client) *Meta {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Meta{client: client}
}

func (m *Meta) Kind() string { return KindMeta }

type metaOrg struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Section  int           `json:"section"`
	Services []metaService `json:"services"`
}

type metaService struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Time   string `json:"time"`
}

type metaOutage struct {
	ID        int64      `json:"id"`
	OrgID     string     `json:"org_id"`
	ServiceID int64      `json:"service_id"`
	Status    string     `json:"status"`
	Time      string     `json:"time"`
	Posts     []metaPost `json:"posts"`
}

type metaPost struct {
	ID          int64  `json:"id"`
	Status      string `json:"status"`
	Time        string `json:"time"`
	Description string `json:"description"`
}

func (m *Meta) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	orgID := orgFromURL(t.URL)
	if orgID == "" {
		return adapters.Report{}, fmt.Errorf("meta: %s names no product", t.URL)
	}
	base := apiBase(t)

	body, status, retryAfter, err := m.get(ctx, base+"orgs.json")
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var orgs []metaOrg
	if err := json.Unmarshal(body, &orgs); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("meta: decode orgs: %w", err)
	}
	var org *metaOrg
	for i := range orgs {
		if orgs[i].ID == orgID {
			org = &orgs[i]
			break
		}
	}
	if org == nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("meta: %s has no product %q", t.URL, orgID)
	}
	if len(org.Services) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("meta: %s lists no services", orgID)
	}

	rep := adapters.Report{
		PageID:     "metastatus.com/" + org.ID,
		FetchedAt:  time.Now().UTC(),
		HTTPStatus: status,
		Raw:        body,
	}

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	var updated time.Time
	for i, service := range org.Services {
		name := strings.TrimSpace(service.Name)
		if name == "" {
			continue
		}
		health := metaHealthOf(service.Status)
		statuses = append(statuses, health)
		if at := metaTime(service.Time); at.After(updated) {
			updated = at
		}
		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		id := strconv.FormatInt(service.ID, 10)
		if service.ID == 0 {
			id = name
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID:  id,
			Name:      name,
			Position:  i + 1,
			Status:    health,
			ChangedAt: metaTime(service.Time),
		})
	}
	if len(statuses) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("meta: %s lists no services", orgID)
	}
	rep.Global = adapters.Worst(statuses...)
	rep.SourceUpdatedAt = updated

	// The outage files are the history; a page whose incidents cannot be read
	// still has a state and its components, so neither failure fails the poll.
	seen := make(map[string]bool)
	add := func(items []metaOutage) {
		for _, outage := range items {
			item := metaIncidentOf(outage, org)
			if item.SourceID == "" || seen[item.SourceID] {
				continue
			}
			seen[item.SourceID] = true
			rep.Incidents = append(rep.Incidents, item)
		}
	}
	if active, _, _, activeErr := m.get(ctx, base+"outages/"+org.ID+".json"); activeErr == nil {
		var items []metaOutage
		if err := json.Unmarshal(active, &items); err == nil {
			add(items)
		}
	}
	if history, _, _, historyErr := m.get(ctx, base+"outages/"+org.ID+".history.json"); historyErr == nil {
		var items []metaOutage
		if err := json.Unmarshal(history, &items); err == nil {
			add(items)
		}
	}

	return rep, nil
}

func metaIncidentOf(outage metaOutage, org *metaOrg) adapters.Incident {
	started := time.Time{}
	for i := len(outage.Posts) - 1; i >= 0; i-- {
		if at := metaTime(outage.Posts[i].Time); !at.IsZero() {
			started = at
			break
		}
	}
	if started.IsZero() {
		started = metaTime(outage.Time)
	}

	item := adapters.Incident{
		SourceID:  strconv.FormatInt(outage.ID, 10),
		Name:      metaServiceName(org, outage.ServiceID),
		Status:    "investigating",
		Impact:    metaImpactOf(outage.Status),
		StartedAt: started,
	}
	if item.Name == "" {
		item.Name = "Meta outage"
	}
	if item.Impact == "" && len(outage.Posts) > 0 {
		item.Impact = metaImpactOf(outage.Posts[len(outage.Posts)-1].Status)
	}

	if strings.EqualFold(strings.TrimSpace(outage.Status), "resolved") {
		item.Status = "resolved"
		// The opening update says how bad it was; the last one only says it
		// ended, so the impact comes from the start of the outage.
		if len(outage.Posts) > 0 {
			if impact := metaImpactOf(outage.Posts[len(outage.Posts)-1].Status); impact != "" {
				item.Impact = impact
			}
		}
		ended := metaTime(outage.Time)
		if ended.IsZero() && len(outage.Posts) > 0 {
			ended = metaTime(outage.Posts[0].Time)
		}
		if !ended.IsZero() {
			item.ResolvedAt = &ended
		}
	}
	return item
}

func metaServiceName(org *metaOrg, id int64) string {
	for _, service := range org.Services {
		if service.ID == id {
			return strings.TrimSpace(service.Name)
		}
	}
	return ""
}

// orgFromURL names the product the page belongs to. Two products have a page
// path that is not their id, so those are spelled out.
func orgFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	path := strings.Trim(u.Path, "/")
	if path == "" {
		return ""
	}
	first := strings.ToLower(strings.Split(path, "/")[0])
	switch first {
	case "adsmanager":
		return "ads-manager"
	case "work-accounts":
		return "admin-center"
	}
	return first
}

func metaHealthOf(state string) adapters.Health {
	if health, ok := metaHealth[strings.ToLower(strings.TrimSpace(state))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func metaImpactOf(state string) string {
	return metaImpact[strings.ToLower(strings.TrimSpace(state))]
}

func metaTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if at, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return at.UTC()
	}
	return time.Time{}
}

// apiBase is the JSON root. A relative endpoint is resolved against the vendor
// url, so a profile can name only the path.
func apiBase(t adapters.Target) string {
	base := strings.TrimSpace(t.Endpoint)
	if base == "" {
		base = defaultAPIBase
	}
	if strings.HasPrefix(base, "/") {
		if u, err := url.Parse(t.URL); err == nil {
			u.Path = base
			u.RawQuery = ""
			base = u.String()
		}
	}
	return strings.TrimRight(base, "/") + "/"
}

func (m *Meta) get(ctx context.Context, target string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("meta: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("meta: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("meta: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("meta: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewMeta(nil))
}
