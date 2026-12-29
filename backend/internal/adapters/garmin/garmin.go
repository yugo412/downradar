// Package garmin reads the Garmin Connect status page. The page at
// connect.garmin.com/status is a small shell whose only content is an iframe of
// a hand-written html fragment, and that fragment has no feed beside it. Each
// service is a div whose class names its state, grouped under the Platforms and
// Features headings, and the profile names the fragment as its endpoint.
//
// The fragment carries only the current status: a reason is shown while a
// service is affected and deleted once it recovers, with no history or
// timestamps, so it is kept in the raw payload rather than turned into an
// incident that could never be closed.
package garmin

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindGarmin = "garmin"

const garminStatusURL = "https://connect.garmin.com/site-status/garmin-connect-status-content.html"

// The page sets its state as a colour class and lets the stylesheet print the
// word: green ONLINE, yellow LIMITED, red DOWN. A neutral class makes no health
// claim, so it reads as unknown rather than healthy.
var garminState = map[string]adapters.Health{
	"green":  adapters.HealthOK,
	"yellow": adapters.HealthDegraded,
	"red":    adapters.HealthMajor,
	"gray":   adapters.HealthUnknown,
	"grey":   adapters.HealthUnknown,
	"blue":   adapters.HealthUnknown,
}

var (
	sectionPattern = regexp.MustCompile(`<div class="status-container" id="([^"]+)">`)
	servicePattern = regexp.MustCompile(`<div\b[^>]*\bid="([^"]+)"[^>]*\bclass="([^"]*)"[^>]*>`)
	itemPattern    = regexp.MustCompile(`(?s)<div class="item">(.*?)</div>`)
	tagPattern     = regexp.MustCompile(`(?s)<[^>]*>`)
)

type Garmin struct {
	client *http.Client
}

func NewGarmin(client *http.Client) *Garmin {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Garmin{client: client}
}

func (g *Garmin) Kind() string { return KindGarmin }

func (g *Garmin) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	url := t.Endpoint
	if url == "" {
		url = garminStatusURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return adapters.Report{}, fmt.Errorf("garmin: build request: %w", err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := g.client.Do(req)
	if err != nil {
		return adapters.Report{}, fmt.Errorf("garmin: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return adapters.Report{HTTPStatus: resp.StatusCode}, fmt.Errorf("garmin: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return adapters.Report{HTTPStatus: resp.StatusCode, RetryAfter: adapters.RetryAfter(resp), Raw: body},
			fmt.Errorf("garmin: %s returned HTTP %d", url, resp.StatusCode)
	}

	sections := sectionPattern.FindAllSubmatchIndex(body, -1)
	if len(sections) == 0 {
		return adapters.Report{HTTPStatus: resp.StatusCode, Raw: body},
			fmt.Errorf("garmin: %s is not the Garmin Connect status page", url)
	}

	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        resp.StatusCode,
		Raw:               body,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	for i, section := range sections {
		group := sectionName(string(body[section[2]:section[3]]))
		end := len(body)
		if i+1 < len(sections) {
			end = sections[i+1][0]
		}
		chunk := body[section[1]:end]

		starts := servicePattern.FindAllSubmatchIndex(chunk, -1)
		for j, start := range starts {
			class := strings.Fields(string(chunk[start[4]:start[5]]))
			if !hasClass(class, "service") {
				continue
			}
			blockEnd := len(chunk)
			if j+1 < len(starts) {
				blockEnd = starts[j+1][0]
			}
			block := chunk[start[0]:blockEnd]
			id := string(chunk[start[2]:start[3]])

			item := itemPattern.FindSubmatch(block)
			if item == nil {
				return adapters.Report{HTTPStatus: resp.StatusCode, Raw: body},
					fmt.Errorf("garmin: service %q has no item line", id)
			}
			name := clean(string(item[1]))
			if name == "" {
				return adapters.Report{HTTPStatus: resp.StatusCode, Raw: body},
					fmt.Errorf("garmin: service %q has no name", id)
			}

			health, ok := garminState[stateClass(class)]
			if !ok {
				health = adapters.HealthUnknown
			}
			statuses = append(statuses, health)

			if len(include) > 0 && !include[strings.ToLower(name)] {
				continue
			}
			rep.Components = append(rep.Components, adapters.ComponentStatus{
				SourceID: id,
				Name:     name,
				Group:    group,
				Position: len(rep.Components) + 1,
				Status:   health,
			})
		}
	}

	if len(statuses) == 0 {
		return adapters.Report{HTTPStatus: resp.StatusCode, Raw: body},
			fmt.Errorf("garmin: %s lists no services", url)
	}

	rep.Global = adapters.Worst(statuses...)
	return rep, nil
}

func hasClass(fields []string, want string) bool {
	for _, field := range fields {
		if field == want {
			return true
		}
	}
	return false
}

// stateClass picks the class that names a state. A word this adapter does not
// know is not ranked as a guess, so the service reads as unknown.
func stateClass(fields []string) string {
	for _, field := range fields {
		if field == "service" {
			continue
		}
		if _, ok := garminState[field]; ok {
			return field
		}
	}
	return ""
}

func sectionName(id string) string {
	if id == "" {
		return ""
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

func clean(fragment string) string {
	text := html.UnescapeString(tagPattern.ReplaceAllString(fragment, " "))
	return strings.Join(strings.Fields(text), " ")
}

func init() {
	adapters.Register(NewGarmin(nil))
}
