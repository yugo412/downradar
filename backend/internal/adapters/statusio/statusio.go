package statusio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindStatusio = "statusio"

const defaultStatusioEndpoint = "/1.0/status/"

// The page carries its own id, under a few spellings of the same name:
// "var statuspageId = '...'", "page_id: \"...\"" and so on. The id is what the
// public API is addressed by, so it is read from the page rather than configured.
var statusioPageID = regexp.MustCompile(`(?i)(?:statuspage_?id|page_?id)\s*[:=]\s*["']([0-9a-f]{24})["']`)

// Status.io numbers its states: 100 Operational, 200 Planned maintenance,
// 300 Degraded performance, 400 Partial service disruption, 500 Service
// disruption, 600 Security issue, which is major as it is an active problem.
var statusioCode = map[int]adapters.Health{
	100: adapters.HealthOK,
	200: adapters.HealthMaintenance,
	300: adapters.HealthDegraded,
	400: adapters.HealthPartial,
	500: adapters.HealthMajor,
	600: adapters.HealthMajor,
}

type Statusio struct {
	client *http.Client
}

func NewStatusio(client *http.Client) *Statusio {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Statusio{client: client}
}

func (s *Statusio) Kind() string { return KindStatusio }

func (s *Statusio) SupportsIncidents() bool { return true }

type statusioPayload struct {
	Result struct {
		StatusOverall struct {
			Updated    string `json:"updated"`
			StatusCode int    `json:"status_code"`
		} `json:"status_overall"`
		Status []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			StatusCode int    `json:"status_code"`
			Containers []struct {
				ID         string `json:"id"`
				Name       string `json:"name"`
				StatusCode int    `json:"status_code"`
			} `json:"containers"`
		} `json:"status"`
		Incidents []struct {
			ID             string            `json:"_id"`
			Name           string            `json:"name"`
			DateTimeOpen   string            `json:"datetime_open"`
			DateTimeClosed string            `json:"datetime_closed"`
			CurrentActive  *bool             `json:"current_active"`
			Messages       []statusioMessage `json:"messages"`
		} `json:"incidents"`
	} `json:"result"`
}

type statusioMessage struct {
	Details  string `json:"details"`
	State    int    `json:"state"`
	Status   int    `json:"status"`
	DateTime string `json:"datetime"`
}

func (s *Statusio) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	base := strings.TrimRight(t.URL, "/")

	page, status, retryAfter, err := s.get(ctx, base+"/", "text/html")
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: page}, err
	}

	match := statusioPageID.FindSubmatch(page)
	if match == nil {
		return adapters.Report{HTTPStatus: status, Raw: page},
			fmt.Errorf("statusio: no page id found on %s", t.URL)
	}
	pageID := string(match[1])

	endpoint := t.Endpoint
	if endpoint == "" {
		endpoint = defaultStatusioEndpoint
	}
	// A page may keep its JSON on another host, as Roblox does with
	// api.status.io. An endpoint that names a scheme is used as it stands;
	// otherwise it is a path on the page's own host.
	var url string
	if strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://") {
		url = strings.TrimRight(endpoint, "/") + "/" + pageID
	} else {
		url = base + "/" + strings.TrimLeft(endpoint, "/") + pageID
	}

	body, status, retryAfter, err := s.get(ctx, url, "application/json")
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	var payload statusioPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("statusio: decode json: %w", err)
	}
	if payload.Result.StatusOverall.StatusCode == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("statusio: %s returned no status_overall", url)
	}

	rep := adapters.Report{
		FetchedAt:  time.Now().UTC(),
		HTTPStatus: status,
		Raw:        body,
		PageID:     pageID,
		Global:     statusioHealth(payload.Result.StatusOverall.StatusCode),
	}
	if updated, err := time.Parse(time.RFC3339, payload.Result.StatusOverall.Updated); err == nil {
		rep.SourceUpdatedAt = updated.UTC()
	}

	// The top level of "status" is a group with a rolled up status of its own.
	// Only the containers below it are reported, each carrying its group name.
	include := adapters.LowerSet(t.Include)
	position := 0
	for _, group := range payload.Result.Status {
		for _, container := range group.Containers {
			if container.ID == "" {
				continue
			}
			if len(include) > 0 && !include[strings.ToLower(strings.TrimSpace(container.Name))] {
				continue
			}
			position++
			rep.Components = append(rep.Components, adapters.ComponentStatus{
				SourceID: container.ID,
				Name:     container.Name,
				Group:    group.Name,
				Position: position,
				Status:   statusioHealth(container.StatusCode),
			})
		}
	}

	for _, item := range payload.Result.Incidents {
		if item.ID == "" {
			continue
		}
		incident := adapters.Incident{
			SourceID: item.ID,
			Name:     strings.TrimSpace(item.Name),
			Impact:   statusioIncidentImpact(item.Messages),
		}
		if started, err := time.Parse(time.RFC3339, item.DateTimeOpen); err == nil {
			incident.StartedAt = started.UTC()
		}
		resolved := false
		var resolvedAt *time.Time
		if closed, err := time.Parse(time.RFC3339, item.DateTimeClosed); err == nil {
			resolved = true
			at := closed.UTC()
			resolvedAt = &at
		} else if item.CurrentActive != nil && !*item.CurrentActive {
			resolved = true
			if at := statusioLastMessageTime(item.Messages); !at.IsZero() {
				resolvedAt = &at
			}
		}
		if resolved {
			incident.Status = "resolved"
			incident.ResolvedAt = resolvedAt
		} else {
			incident.Status = statusioIncidentState(item.Messages)
		}
		rep.Incidents = append(rep.Incidents, incident)
	}

	return rep, nil
}

func statusioIncidentImpact(messages []statusioMessage) string {
	worst := adapters.HealthOK
	for _, message := range messages {
		health := statusioHealth(message.Status)
		if health.Severity() > worst.Severity() {
			worst = health
		}
	}
	switch worst {
	case adapters.HealthMajor:
		return "major"
	case adapters.HealthPartial:
		return "partial"
	case adapters.HealthDegraded:
		return "degraded"
	case adapters.HealthMaintenance:
		return "maintenance"
	default:
		return ""
	}
}

func statusioIncidentState(messages []statusioMessage) string {
	if len(messages) == 0 {
		return "investigating"
	}
	last := messages[len(messages)-1]
	switch last.State {
	case 200:
		return "identified"
	case 300, 400, 500:
		return "monitoring"
	default:
		return "investigating"
	}
}

func statusioLastMessageTime(messages []statusioMessage) time.Time {
	var latest time.Time
	for _, message := range messages {
		if at, err := time.Parse(time.RFC3339, message.DateTime); err == nil && at.UTC().After(latest) {
			latest = at.UTC()
		}
	}
	return latest
}

func statusioHealth(code int) adapters.Health {
	if health, ok := statusioCode[code]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func (s *Statusio) get(ctx context.Context, url, accept string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("statusio: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("statusio: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("statusio: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp), fmt.Errorf("statusio: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewStatusio(nil))
}
