// Package uptimekuma reads status pages hosted by Uptime Kuma. A public page
// lives at <base>/status/<slug>, and the page itself draws from three published
// endpoints beside it: /api/status-page/<slug> holds the page's groups,
// monitors, active incidents and maintenance, /api/status-page/heartbeat/<slug>
// holds the latest heartbeat of every monitor, and
// /api/status-page/<slug>/incident-history holds the recent incident history.
// The slug is read from the page url, so one adapter serves every instance.
package uptimekuma

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindUptimeKuma = "uptimekuma"

// Uptime Kuma numbers a monitor's state: 0 down, 1 up, 2 pending and
// 3 maintenance. A pending check has already failed and is retrying, so it is
// a warning rather than an outage. An unknown number is left unknown.
var uptimeKumaHeartbeat = map[int]adapters.Health{
	0: adapters.HealthMajor,
	1: adapters.HealthOK,
	2: adapters.HealthDegraded,
	3: adapters.HealthMaintenance,
}

// An incident's style is the colour the page draws it in. The two that describe
// a severity are carried onto the incident; the others stay informational.
var uptimeKumaImpact = map[string]string{
	"danger":  "major",
	"warning": "degraded",
	"info":    "informational",
	"primary": "informational",
	"light":   "informational",
	"dark":    "informational",
}

type UptimeKuma struct {
	client *http.Client
}

func NewUptimeKuma(client *http.Client) *UptimeKuma {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &UptimeKuma{client: client}
}

func (u *UptimeKuma) Kind() string { return KindUptimeKuma }

type statusPage struct {
	Config struct {
		Slug      string `json:"slug"`
		Title     string `json:"title"`
		Published bool   `json:"published"`
	} `json:"config"`
	Incidents       []notice      `json:"incidents"`
	Incident        *notice       `json:"incident"`
	PublicGroupList []group       `json:"publicGroupList"`
	MaintenanceList []maintenance `json:"maintenanceList"`
}

type group struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Weight      int       `json:"weight"`
	MonitorList []monitor `json:"monitorList"`
}

type monitor struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type notice struct {
	ID              int64  `json:"id"`
	Style           string `json:"style"`
	Title           string `json:"title"`
	Content         string `json:"content"`
	Pin             bool   `json:"pin"`
	Active          bool   `json:"active"`
	CreatedDate     string `json:"createdDate"`
	LastUpdatedDate string `json:"lastUpdatedDate"`
}

type maintenance struct {
	ID           int64      `json:"id"`
	Title        string     `json:"title"`
	Description  string     `json:"description"`
	Status       string     `json:"status"`
	TimeslotList []timeslot `json:"timeslotList"`
}

type timeslot struct {
	StartDate string `json:"startDate"`
	EndDate   string `json:"endDate"`
}

type heartbeatPayload struct {
	HeartbeatList map[string][]heartbeat `json:"heartbeatList"`
}

type heartbeat struct {
	Status int    `json:"status"`
	Time   string `json:"time"`
}

type incidentHistory struct {
	OK        bool     `json:"ok"`
	Incidents []notice `json:"incidents"`
}

type pageSource struct {
	apiURL       string
	heartbeatURL string
	historyURL   string
	pageID       string
}

func (u *UptimeKuma) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	source, err := uptimeKumaSource(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	body, status, retryAfter, err := u.get(ctx, source.apiURL)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var page statusPage
	if err := json.Unmarshal(body, &page); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("uptimekuma: decode %s: %w", source.apiURL, err)
	}
	if page.Config.Slug == "" {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("uptimekuma: %s is not an Uptime Kuma status page", t.URL)
	}

	heartbeatBody, status, retryAfter, err := u.get(ctx, source.heartbeatURL)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: heartbeatBody}, err
	}

	var beats heartbeatPayload
	if err := json.Unmarshal(heartbeatBody, &beats); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: heartbeatBody},
			fmt.Errorf("uptimekuma: decode %s: %w", source.heartbeatURL, err)
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		PageID:            source.pageID,
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}
	rep.SourceUpdatedAt = uptimeKumaUpdated(beats.HeartbeatList)

	include := adapters.LowerSet(t.Include)
	seen := make(map[int64]bool)
	position := 0
	var statuses []adapters.Health

	for _, g := range page.PublicGroupList {
		groupName := strings.TrimSpace(g.Name)
		for _, m := range g.MonitorList {
			if m.ID == 0 || seen[m.ID] {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				continue
			}
			seen[m.ID] = true

			health := adapters.HealthUnknown
			if list := beats.HeartbeatList[strconv.FormatInt(m.ID, 10)]; len(list) > 0 {
				health = uptimeKumaHealth(list[len(list)-1].Status)
			}
			statuses = append(statuses, health)

			position++
			if len(include) > 0 && !include[strings.ToLower(name)] {
				continue
			}
			rep.Components = append(rep.Components, adapters.ComponentStatus{
				SourceID: strconv.FormatInt(m.ID, 10),
				Name:     name,
				Group:    groupName,
				Position: position,
				Status:   health,
			})
		}
	}

	if position == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("uptimekuma: %s lists no monitors", t.URL)
	}
	rep.Global = uptimeKumaGlobal(statuses)

	// The incident history endpoint arrived with Uptime Kuma 2. A page on an
	// older version answers 404, which leaves the active incidents from the
	// status page data as the whole list rather than failing the poll.
	notices := make(map[int64]notice)
	if historyBody, historyStatus, _, historyErr := u.get(ctx, source.historyURL); historyErr == nil &&
		historyStatus == http.StatusOK {
		var history incidentHistory
		if json.Unmarshal(historyBody, &history) == nil && history.OK {
			for _, n := range history.Incidents {
				addNotice(notices, n)
			}
		}
	}
	for _, n := range page.Incidents {
		addNotice(notices, n)
	}
	if page.Incident != nil {
		addNotice(notices, *page.Incident)
	}

	ids := make([]int64, 0, len(notices))
	for id := range notices {
		ids = append(ids, id)
	}
	sort.SliceStable(ids, func(i, j int) bool {
		left, right := notices[ids[i]], notices[ids[j]]
		if !left.CreatedAt().Equal(right.CreatedAt()) {
			return left.CreatedAt().After(right.CreatedAt())
		}
		return left.ID > right.ID
	})
	for _, id := range ids {
		rep.Incidents = append(rep.Incidents, uptimeKumaIncident(notices[id], t.URL))
	}

	for _, m := range page.MaintenanceList {
		if m.ID == 0 {
			continue
		}
		rep.Incidents = append(rep.Incidents, uptimeKumaMaintenance(m, t.URL))
	}

	return rep, nil
}

// addNotice keeps one incident when both the status page data and its history
// carry it. An active notice wins over a resolved copy of the same id.
func addNotice(notices map[int64]notice, n notice) {
	if n.ID == 0 {
		return
	}
	if existing, ok := notices[n.ID]; ok && existing.Active && !n.Active {
		return
	}
	notices[n.ID] = n
}

func uptimeKumaIncident(n notice, pageURL string) adapters.Incident {
	item := adapters.Incident{
		SourceID: "incident-" + strconv.FormatInt(n.ID, 10),
		Name:     strings.TrimSpace(n.Title),
		Status:   "investigating",
		Impact:   uptimeKumaImpact[strings.ToLower(strings.TrimSpace(n.Style))],
		URL:      pageURL,
	}
	if started := n.CreatedAt(); !started.IsZero() {
		item.StartedAt = started
	}
	if !n.Active {
		item.Status = "resolved"
		if resolved := uptimeKumaTime(n.LastUpdatedDate); !resolved.IsZero() {
			item.ResolvedAt = &resolved
		}
	}
	return item
}

func uptimeKumaMaintenance(m maintenance, pageURL string) adapters.Incident {
	status := "in_progress"
	switch strings.ToLower(strings.TrimSpace(m.Status)) {
	case "scheduled":
		status = "scheduled"
	case "ended", "inactive":
		status = "resolved"
	}
	item := adapters.Incident{
		SourceID: "maintenance-" + strconv.FormatInt(m.ID, 10),
		Name:     strings.TrimSpace(m.Title),
		Status:   status,
		Impact:   "maintenance",
		URL:      pageURL,
	}
	if len(m.TimeslotList) > 0 {
		item.StartedAt = uptimeKumaTime(m.TimeslotList[0].StartDate)
		if status == "resolved" {
			if ended := uptimeKumaTime(m.TimeslotList[0].EndDate); !ended.IsZero() {
				item.ResolvedAt = &ended
			}
		}
	}
	return item
}

func (n notice) CreatedAt() time.Time {
	return uptimeKumaTime(n.CreatedDate)
}

func uptimeKumaHealth(code int) adapters.Health {
	if health, ok := uptimeKumaHeartbeat[code]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// uptimeKumaGlobal follows the page's own overall state: an outage wins, and a
// page where some monitors are up and some are not is a partial outage. A page
// with nothing confirmed up is unknown when no monitor is down either.
func uptimeKumaGlobal(statuses []adapters.Health) adapters.Health {
	if len(statuses) == 0 {
		return adapters.HealthUnknown
	}
	var up, down, maintenance, degraded, unknown int
	for _, status := range statuses {
		switch status {
		case adapters.HealthOK:
			up++
		case adapters.HealthMajor:
			down++
		case adapters.HealthMaintenance:
			maintenance++
		case adapters.HealthDegraded:
			degraded++
		default:
			unknown++
		}
	}
	switch {
	case down > 0 && (up > 0 || degraded > 0):
		return adapters.HealthPartial
	case down > 0:
		return adapters.HealthMajor
	case maintenance > 0:
		return adapters.HealthMaintenance
	case degraded > 0:
		return adapters.HealthDegraded
	case up > 0:
		return adapters.HealthOK
	default:
		return adapters.HealthUnknown
	}
}

func uptimeKumaUpdated(list map[string][]heartbeat) time.Time {
	var latest time.Time
	for _, beats := range list {
		if len(beats) == 0 {
			continue
		}
		if at := uptimeKumaTime(beats[len(beats)-1].Time); at.After(latest) {
			latest = at
		}
	}
	return latest
}

// uptimeKumaTime reads the UTC datetime Uptime Kuma writes to its database.
// An incident or maintenance may also carry an ISO timestamp.
func uptimeKumaTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
	} {
		if at, err := time.Parse(layout, raw); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

// uptimeKumaSource reads the page url of an Uptime Kuma status page, which is
// the instance base followed by /status/<slug>. A url without a slug names the
// default page. Everything before /status is kept as a prefix, so an instance
// mounted under a reverse proxy path is read from that same path.
func uptimeKumaSource(raw string) (pageSource, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return pageSource{}, fmt.Errorf("uptimekuma: parse %s: %w", raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return pageSource{}, fmt.Errorf("uptimekuma: %s is not an http status page url", raw)
	}
	if parsed.Host == "" {
		return pageSource{}, fmt.Errorf("uptimekuma: %s has no host", raw)
	}

	segments := make([]string, 0)
	for _, segment := range strings.Split(strings.Trim(parsed.Path, "/"), "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}

	slug := "default"
	prefix := ""
	found := false
	for i, segment := range segments {
		switch strings.ToLower(segment) {
		case "status":
			if i+2 < len(segments) {
				return pageSource{}, fmt.Errorf("uptimekuma: %s names no status page", raw)
			}
			if i+1 < len(segments) {
				slug = segments[i+1]
			}
			if i > 0 {
				prefix = "/" + strings.Join(segments[:i], "/")
			}
			found = true
		case "status-page":
			if i+1 < len(segments) {
				return pageSource{}, fmt.Errorf("uptimekuma: %s names no status page", raw)
			}
			if i > 0 {
				prefix = "/" + strings.Join(segments[:i], "/")
			}
			found = true
		}
		if found {
			break
		}
	}
	if !found && len(segments) != 0 {
		return pageSource{}, fmt.Errorf("uptimekuma: %s is not a /status/<slug> page", raw)
	}

	slug = strings.ToLower(strings.TrimSpace(slug))
	base := parsed.Scheme + "://" + parsed.Host + strings.TrimRight(prefix, "/")
	apiBase := base + "/api/status-page/"
	return pageSource{
		apiURL:       apiBase + url.PathEscape(slug),
		heartbeatURL: apiBase + "heartbeat/" + url.PathEscape(slug),
		historyURL:   apiBase + url.PathEscape(slug) + "/incident-history",
		pageID:       parsed.Host + prefix + "/" + slug,
	}, nil
}

func (u *UptimeKuma) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("uptimekuma: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("uptimekuma: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("uptimekuma: read %s: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("uptimekuma: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewUptimeKuma(nil))
}
