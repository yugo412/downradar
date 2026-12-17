// Package aws reads the public AWS Health Dashboard. The dashboard is a
// single-page app; its current events come from a UTF-16 JSON document, while
// the service list has thousands of service-region rows that would not make a
// useful component table. The adapter reads the current events and reports the
// overall state and active incidents.
package aws

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"downradar.info/backend/internal/adapters"
)

const KindAWS = "aws"

const awsCurrentEventsURL = "https://health.aws.amazon.com/public/currentevents"

type AWS struct {
	client *http.Client
	url    string
}

func NewAWS(client *http.Client) *AWS {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &AWS{client: client, url: awsCurrentEventsURL}
}

func (a *AWS) Kind() string { return KindAWS }

type awsEvent struct {
	Date        string `json:"date"`
	ARN         string `json:"arn"`
	RegionName  string `json:"region_name"`
	Status      string `json:"status"`
	Service     string `json:"service"`
	ServiceName string `json:"service_name"`
	Summary     string `json:"summary"`
	EventLog    []struct {
		Summary   string `json:"summary"`
		Message   string `json:"message"`
		Status    int    `json:"status"`
		Timestamp int64  `json:"timestamp"`
	} `json:"event_log"`
	ImpactedServices map[string]struct {
		ServiceName string `json:"service_name"`
		Current     string `json:"current"`
		Max         string `json:"max"`
	} `json:"impacted_services"`
}

func (a *AWS) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	url := a.url
	if url == "" {
		url = awsCurrentEventsURL
	}
	body, status, retryAfter, err := a.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}
	body, err = decodeUTF16(body)
	if err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body}, err
	}

	var events []awsEvent
	if err := json.Unmarshal(body, &events); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("aws: decode current events: %w", err)
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
		Global:            adapters.HealthOK,
	}
	if len(events) == 0 {
		return rep, nil
	}

	// The current events endpoint only carries active or unresolved events.
	// The dashboard presents those as a small number of regional issues; the
	// impacted_services map repeats nearly every AWS service for each region and
	// would turn two incidents into hundreds of duplicate component rows. One
	// component per region is the useful shape.
	rep.Global = adapters.HealthMajor
	components := make(map[string]adapters.ComponentStatus)
	for _, event := range events {
		if event.ARN == "" {
			continue
		}
		item := adapters.Incident{
			SourceID: event.ARN,
			Name:     awsIncidentName(event),
			Status:   "active",
			Impact:   strings.TrimSpace(event.Impact()),
			URL:      "https://status.aws.amazon.com/",
		}
		if at, err := time.Parse(time.RFC3339, event.Date); err == nil {
			item.StartedAt = at.UTC()
		} else if seconds, err := parseInt64(event.Date); err == nil {
			item.StartedAt = time.Unix(seconds, 0).UTC()
		}
		rep.Incidents = append(rep.Incidents, item)

		region := strings.TrimSpace(event.RegionName)
		if region == "" {
			continue
		}
		id := "aws-region-" + awsSlug(region)
		health := awsServiceHealth(event.Status)
		if current, ok := components[id]; ok && current.Status.Severity() >= health.Severity() {
			continue
		}
		components[id] = adapters.ComponentStatus{
			SourceID: id,
			Name:     region,
			Group:    "AWS Regions",
			Status:   health,
		}
	}

	keys := make([]string, 0, len(components))
	for key := range components {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for position, key := range keys {
		component := components[key]
		component.Position = position + 1
		rep.Components = append(rep.Components, component)
	}
	return rep, nil
}

func awsServiceHealth(code string) adapters.Health {
	switch strings.TrimSpace(code) {
	case "0":
		return adapters.HealthOK
	case "1", "2":
		return adapters.HealthDegraded
	case "3":
		return adapters.HealthMajor
	default:
		return adapters.HealthUnknown
	}
}

func awsSlug(value string) string {
	var out strings.Builder
	dash := false
	for _, r := range strings.ToLower(value) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
			dash = false
		case !dash && out.Len() > 0:
			out.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(out.String(), "-")
}

func awsIncidentName(event awsEvent) string {
	name := strings.TrimSpace(event.ServiceName)
	if name == "" {
		name = strings.TrimSpace(event.Service)
	}
	region := strings.TrimSpace(event.RegionName)
	summary := strings.TrimSpace(event.Summary)
	if region != "" {
		name += " · " + region
	}
	if summary != "" {
		name += ": " + summary
	}
	if name == "" {
		name = "AWS service event"
	}
	return name
}

func parseInt64(value string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(strings.TrimSpace(value), "%d", &n)
	return n, err
}

// decodeUTF16 turns the BOM-prefixed UTF-16 document the dashboard serves into
// UTF-8. The endpoint has used both byte orders, so both are accepted.
func decodeUTF16(body []byte) ([]byte, error) {
	if len(body) < 2 {
		return body, nil
	}
	var order binary.ByteOrder
	switch {
	case body[0] == 0xff && body[1] == 0xfe:
		order = binary.LittleEndian
		body = body[2:]
	case body[0] == 0xfe && body[1] == 0xff:
		order = binary.BigEndian
		body = body[2:]
	default:
		return body, nil
	}
	if len(body)%2 != 0 {
		return nil, fmt.Errorf("aws: odd UTF-16 body length")
	}
	units := make([]uint16, len(body)/2)
	for i := range units {
		units[i] = order.Uint16(body[i*2:])
	}
	return []byte(string(utf16.Decode(units))), nil
}

func (a *AWS) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("aws: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("aws: request current events: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("aws: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("aws: current events returned HTTP %d", resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func (e awsEvent) Impact() string {
	if e.RegionName == "" {
		return ""
	}
	return e.RegionName
}

func init() {
	adapters.Register(NewAWS(nil))
}
