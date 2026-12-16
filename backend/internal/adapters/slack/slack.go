package slack

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindSlack = "slack"

const slackCurrentPath = "/api/v2.0.0/current"
const slackHistoryPath = "/api/v2.0.0/history"

// The JSON API carries no per-feature states, so the page is read for them.
const slackPagePath = "/"

var (
	slackServiceStart = regexp.MustCompile(`<div class="service header align_center">`)
	slackServiceName  = regexp.MustCompile(`<p class="bold">([^<]+)</p>`)
	slackServiceState = regexp.MustCompile(`/img/v2/Table(Check|Maintenance|Notice|Incident|Outage)\.png`)
)

// The page names a feature's state with the little table icon beside it.
var slackFeature = map[string]adapters.Health{
	"check":       adapters.HealthOK,
	"maintenance": adapters.HealthMaintenance,
	"notice":      adapters.HealthDegraded,
	"incident":    adapters.HealthPartial,
	"outage":      adapters.HealthMajor,
}

var slackStatus = map[string]adapters.Health{
	"ok":          adapters.HealthOK,
	"notice":      adapters.HealthDegraded,
	"incident":    adapters.HealthPartial,
	"outage":      adapters.HealthMajor,
	"maintenance": adapters.HealthMaintenance,
}

type Slack struct {
	client *http.Client
}

func NewSlack(client *http.Client) *Slack {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Slack{client: client}
}

func (s *Slack) Kind() string { return KindSlack }

type slackCurrent struct {
	Status          string          `json:"status"`
	DateUpdated     string          `json:"date_updated"`
	ActiveIncidents []slackIncident `json:"active_incidents"`
}

type slackIncident struct {
	ID          int64    `json:"id"`
	Title       string   `json:"title"`
	Type        string   `json:"type"`
	Status      string   `json:"status"`
	URL         string   `json:"url"`
	DateCreated string   `json:"date_created"`
	DateUpdated string   `json:"date_updated"`
	Services    []string `json:"services"`
}

func (s *Slack) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	base := strings.TrimRight(t.URL, "/")

	currentBody, status, retryAfter, err := s.get(ctx, base+slackCurrentPath, "application/json")
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: currentBody}, err
	}

	var current slackCurrent
	if err := json.Unmarshal(currentBody, &current); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: currentBody},
			fmt.Errorf("slack: decode current: %w", err)
	}
	if current.Status == "" {
		return adapters.Report{HTTPStatus: status, Raw: currentBody},
			fmt.Errorf("slack: %s returned no status", base+slackCurrentPath)
	}

	health := slackHealthOf(current)

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               currentBody,
		Global:            health,
		ReplaceComponents: true,
	}

	historyBody, status, retryAfter, err := s.get(ctx, base+slackHistoryPath, "application/json")
	if err != nil {
		rep.HTTPStatus = status
		rep.RetryAfter = retryAfter
		return rep, err
	}
	var incidents []slackIncident
	if err := json.Unmarshal(historyBody, &incidents); err != nil {
		return rep, fmt.Errorf("slack: decode history: %w", err)
	}

	if updated, err := time.Parse(time.RFC3339, current.DateUpdated); err == nil {
		rep.SourceUpdatedAt = updated.UTC()
	}

	pageBody, status, retryAfter, err := s.get(ctx, base+slackPagePath, "text/html")
	if err != nil {
		rep.HTTPStatus = status
		rep.RetryAfter = retryAfter
		return rep, err
	}
	components, ok := slackComponents(pageBody)
	if !ok {
		return rep, fmt.Errorf("slack: %s carried no feature list", base+slackPagePath)
	}
	rep.Components = components

	for _, inc := range incidents {
		item := adapters.Incident{
			SourceID: strconv.FormatInt(inc.ID, 10),
			Name:     inc.Title,
			Status:   inc.Status,
			URL:      inc.URL,
			Impact:   strings.Join(inc.Services, ", "),
		}
		if started, err := time.Parse(time.RFC3339, inc.DateCreated); err == nil {
			item.StartedAt = started.UTC()
		}
		if inc.Status == "resolved" {
			if updated, err := time.Parse(time.RFC3339, inc.DateUpdated); err == nil {
				resolved := updated.UTC()
				item.ResolvedAt = &resolved
			}
		}
		rep.Incidents = append(rep.Incidents, item)
	}

	return rep, nil
}

// slackHealthOf reads what Slack says the system is doing. Older answers put
// the state itself in status; the current API answers "active" whenever there
// is an open incident and carries the severity on each incident's type.
func slackHealthOf(current slackCurrent) adapters.Health {
	status := strings.ToLower(current.Status)
	if health, ok := slackStatus[status]; ok {
		return health
	}
	if status != "active" {
		return adapters.HealthUnknown
	}

	health := adapters.HealthUnknown
	worst := -1
	for _, incident := range current.ActiveIncidents {
		incidentHealth, ok := slackStatus[strings.ToLower(incident.Type)]
		if !ok {
			incidentHealth = adapters.HealthUnknown
		}
		if incidentHealth.Severity() > worst {
			health = incidentHealth
			worst = incidentHealth.Severity()
		}
	}
	return health
}

func (s *Slack) get(ctx context.Context, url, accept string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("slack: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("slack: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("slack: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp), fmt.Errorf("slack: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

// slackComponents reads the Current Status by Feature list. The page wraps each
// feature in one service header with its name and the table icon that names its
// state; a page without that section is refused rather than emptying the
// component list.
func slackComponents(body []byte) ([]adapters.ComponentStatus, bool) {
	page := string(body)
	start := strings.Index(page, `<div id="services">`)
	if start < 0 {
		return nil, false
	}
	parts := slackServiceStart.Split(page[start:], -1)
	out := make([]adapters.ComponentStatus, 0, len(parts)-1)
	for _, part := range parts[1:] {
		nameMatch := slackServiceName.FindStringSubmatch(part)
		stateMatch := slackServiceState.FindStringSubmatch(part)
		if nameMatch == nil || stateMatch == nil {
			continue
		}
		name := strings.TrimSpace(html.UnescapeString(nameMatch[1]))
		if name == "" {
			continue
		}
		state := strings.ToLower(stateMatch[1])
		health, ok := slackFeature[state]
		if !ok {
			health = adapters.HealthUnknown
		}
		out = append(out, adapters.ComponentStatus{
			SourceID: slackSourceID(name),
			Name:     name,
			Group:    "Features",
			Position: len(out) + 1,
			Status:   health,
		})
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func slackSourceID(name string) string {
	var out strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
			dash = false
		case !dash:
			out.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(out.String(), "-")
}

func init() {
	adapters.Register(NewSlack(nil))
}
