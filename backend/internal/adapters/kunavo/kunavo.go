// Package kunavo reads the status page of Kunavo. The page on kunavo.com/status
// is a Next.js app rendered on the server, and it has no public JSON endpoint:
// the service cards are already in the html it returns. The adapter reads those
// cards rather than guessing at an internal API.
package kunavo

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

const KindKunavo = "kunavo"

const kunavoStatusURL = "https://kunavo.com/status"

// The page names its states in its own words. A card with no recent activity is
// unknown rather than healthy.
var kunavoState = map[string]adapters.Health{
	"operational": adapters.HealthOK,
	"degraded":    adapters.HealthDegraded,
	"outage":      adapters.HealthMajor,
	"no data":     adapters.HealthUnknown,
}

// The overall line at the top of the page is the page's own summary of the
// cards, so it wins when it is there.
var kunavoOverall = map[string]adapters.Health{
	"all systems operational": adapters.HealthOK,
	"partial outage":          adapters.HealthDegraded,
	"major outage":            adapters.HealthMajor,
}

// The service ids are stable across page renders even though the html only shows
// the display names.
var kunavoServices = map[string]string{
	"API Gateway":      "api_gateway",
	"Chat & Messages":  "chat_messages",
	"Generative Media": "images_video",
	"Auth & Billing":   "auth_billing",
}

var (
	cardStart = regexp.MustCompile(`<div class="rounded-2xl`)
	cardName  = regexp.MustCompile(`<h3[^>]*>([^<]+)</h3>`)
	cardState = regexp.MustCompile(`(?s)</svg>\s*([^<]+?)\s*</span>`)
	overall   = regexp.MustCompile(`<span>\s*(All systems operational|Partial outage|Major outage)\s*</span>`)
	scripts   = regexp.MustCompile(`(?s)<script.*?</script>`)
)

type Kunavo struct {
	client *http.Client
	url    string
}

func NewKunavo(client *http.Client) *Kunavo {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Kunavo{client: client, url: kunavoStatusURL}
}

func (k *Kunavo) Kind() string { return KindKunavo }

func (k *Kunavo) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	url := k.url
	if url == "" {
		url = kunavoStatusURL
	}

	body, status, retryAfter, err := k.get(ctx, url)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	// The page carries the same strings again inside the React payload, so the
	// scripts are dropped before the visible cards are read.
	page := scripts.ReplaceAllString(string(body), "")
	rep := adapters.Report{
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}

	if match := overall.FindStringSubmatch(page); match != nil {
		rep.Global = kunavoOverall[strings.ToLower(strings.TrimSpace(html.UnescapeString(match[1])))]
	}

	positions := cardStart.FindAllStringIndex(page, -1)
	var statuses []adapters.Health
	for i, position := range positions {
		end := len(page)
		if i+1 < len(positions) {
			end = positions[i+1][0]
		}
		card := page[position[0]:end]

		nameMatch := cardName.FindStringSubmatch(card)
		if nameMatch == nil {
			continue
		}
		name := strings.TrimSpace(html.UnescapeString(nameMatch[1]))
		if name == "" {
			continue
		}
		stateMatch := cardState.FindStringSubmatch(card)
		if stateMatch == nil {
			continue
		}
		state := strings.ToLower(strings.TrimSpace(html.UnescapeString(stateMatch[1])))
		health, ok := kunavoState[state]
		if !ok {
			health = adapters.HealthUnknown
		}
		statuses = append(statuses, health)

		id := kunavoServices[name]
		if id == "" {
			id = kunavoSourceID(name)
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: id,
			Name:     name,
			Position: len(rep.Components) + 1,
			Status:   health,
		})
	}

	if len(statuses) > 0 && rep.Global == "" {
		rep.Global = adapters.Worst(statuses...)
	}
	if rep.Global == "" {
		rep.Global = adapters.HealthUnknown
	}

	return rep, nil
}

// kunavoSourceID gives a service the page adds later a stable address of its
// own, without a second table to keep.
func kunavoSourceID(name string) string {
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

func (k *Kunavo) get(ctx context.Context, url string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("kunavo: build request: %w", err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := k.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("kunavo: request %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("kunavo: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("kunavo: %s returned HTTP %d", url, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewKunavo(nil))
}
