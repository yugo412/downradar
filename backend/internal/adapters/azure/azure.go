// Package azure reads Microsoft Azure's status page. The page is a large
// server-rendered matrix of services against regions, split into zone tables,
// and the current incidents are in an RSS feed. There is no JSON API, so both
// are read as they are published.
package azure

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindAzure = "azure"

const defaultFeed = "https://rssfeed.azure.status.microsoft/en-us/status/feed/"

// The page draws one of these labels on a status cell. A service that is not
// offered in a region says "Not available", which is not a fault; a service is
// only as good as its worst region.
var azureHealth = map[string]adapters.Health{
	"good":          adapters.HealthOK,
	"information":   adapters.HealthOK,
	"informational": adapters.HealthOK,
	"maintenance":   adapters.HealthMaintenance,
	"warning":       adapters.HealthDegraded,
	"critical":      adapters.HealthMajor,
	"unknown":       adapters.HealthUnknown,
}

var (
	tablePattern = regexp.MustCompile(`(?s)<table([^>]*)>(.*?)</table>`)
	rowPattern   = regexp.MustCompile(`(?s)<tr([^>]*)>(.*?)</tr>`)
	cellPattern  = regexp.MustCompile(`(?s)<td([^>]*)>(.*?)</td>`)
	labelPattern = regexp.MustCompile(`data-label="([^"]+)"`)
	tagPattern   = regexp.MustCompile(`<[^>]+>`)
)

type Azure struct {
	client *http.Client
}

func NewAzure(client *http.Client) *Azure {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Azure{client: client}
}

func (a *Azure) Kind() string { return KindAzure }

func (a *Azure) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	body, status, retryAfter, err := a.get(ctx, t.URL, "text/html", 32<<20)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter}, err
	}
	if !strings.Contains(string(body), "region-status-table") {
		return adapters.Report{HTTPStatus: status},
			fmt.Errorf("azure: %s is not the Azure status page", t.URL)
	}

	type service struct {
		component adapters.ComponentStatus
		position  int
	}
	seen := make(map[string]*service)
	var order []*service
	var statuses []adapters.Health

	for _, table := range tablePattern.FindAllSubmatch(body, -1) {
		attrs, rows := string(table[1]), table[2]
		if !strings.Contains(attrs, "region-status-table") || strings.Contains(attrs, "current-impact") {
			continue
		}

		group := ""
		for _, row := range rowPattern.FindAllSubmatch(rows, -1) {
			rowAttrs, cells := string(row[1]), cellPattern.FindAllSubmatch(row[2], -1)
			if len(cells) == 0 {
				continue
			}
			name := cleanCell(cells[0][2])
			if strings.Contains(rowAttrs, "status-category") {
				if name != "" {
					group = name
				}
				continue
			}
			if name == "" {
				continue
			}

			var healths []adapters.Health
			found := false
			for _, label := range labelPattern.FindAllSubmatch(row[2], -1) {
				state := strings.ToLower(strings.TrimSpace(string(label[1])))
				if state == "not available" {
					continue
				}
				found = true
				if mapped, ok := azureHealth[state]; ok {
					healths = append(healths, mapped)
				} else {
					healths = append(healths, adapters.HealthUnknown)
				}
			}
			if !found {
				continue
			}
			health := adapters.Worst(healths...)

			key := strings.ToLower(name)
			if item, ok := seen[key]; ok {
				item.component.Status = adapters.Worst(item.component.Status, health)
				continue
			}
			item := &service{
				component: adapters.ComponentStatus{
					SourceID: name,
					Name:     name,
					Group:    group,
					Status:   health,
				},
				position: len(order) + 1,
			}
			item.component.Position = item.position
			seen[key] = item
			order = append(order, item)
		}
	}

	if len(order) == 0 {
		return adapters.Report{HTTPStatus: status},
			fmt.Errorf("azure: %s lists no services", t.URL)
	}

	include := adapters.LowerSet(t.Include)
	rep := adapters.Report{
		PageID:     "azure.status.microsoft",
		FetchedAt:  time.Now().UTC(),
		HTTPStatus: status,
	}
	for _, item := range order {
		statuses = append(statuses, item.component.Status)
		if len(include) > 0 && !include[strings.ToLower(item.component.Name)] {
			continue
		}
		rep.Components = append(rep.Components, item.component)
	}
	rep.Global = adapters.Worst(statuses...)

	// The feed is cheap and carries only the current incidents; a feed that
	// cannot be read does not take the matrix down with it.
	if feed, _, _, feedErr := a.get(ctx, feedFor(t), "application/rss+xml", 1<<20); feedErr == nil {
		var parsed azureFeed
		if err := xml.Unmarshal(feed, &parsed); err == nil {
			rep.Incidents = parsed.incidents()
		}
	}

	return rep, nil
}

// cleanCell is the text of a table cell with its markup taken off.
func cleanCell(raw []byte) string {
	text := tagPattern.ReplaceAllString(string(raw), " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

// feedFor is the incident feed, which is on a different host from the page.
// A target may name another one in its spec, which is how a test hands over a
// local feed.
func feedFor(t adapters.Target) string {
	if feed, ok := t.Spec["feed"].(string); ok && strings.TrimSpace(feed) != "" {
		return feed
	}
	return defaultFeed
}

type azureFeed struct {
	Channel struct {
		Items []azureItem `xml:"item"`
	} `xml:"channel"`
}

type azureItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	PubDate     string `xml:"pubDate"`
	GUID        string `xml:"guid"`
}

func (f azureFeed) incidents() []adapters.Incident {
	out := make([]adapters.Incident, 0, len(f.Channel.Items))
	seen := make(map[string]bool)
	for _, item := range f.Channel.Items {
		id := strings.TrimSpace(item.GUID)
		if id == "" {
			id = strings.TrimSpace(item.Link)
		}
		if id == "" {
			id = strings.TrimSpace(item.Title)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(item.Title)
		if name == "" {
			name = "Azure incident"
		}
		out = append(out, adapters.Incident{
			SourceID:  id,
			Name:      name,
			Status:    "investigating",
			StartedAt: azureTime(item.PubDate),
			URL:       strings.TrimSpace(item.Link),
		})
	}
	return out
}

func azureTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC1123Z,
		time.RFC1123,
		"Mon, 02 Jan 2006 15:04:05 Z",
		time.RFC822Z,
		time.RFC822,
	} {
		if at, err := time.Parse(layout, value); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

func (a *Azure) get(ctx context.Context, target, accept string, limit int64) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("azure: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("azure: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("azure: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("azure: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewAzure(nil))
}
