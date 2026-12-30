// Package kenari reads Kenari's model status page. The page is rendered on the
// server and has no JSON API: the overall state is the colour class on the hero,
// and every model row carries its provider group, a state dot and a title. The
// free models are a group of their own and the page says they do not affect the
// overall status.
//
// The page can be asked for English with ?lang=en. The adapter reads the stable
// data-id and dot classes rather than the labels, so a wording change does not
// break it.
package kenari

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindKenari = "kenari"

const (
	defaultPath = "/"
	pageID      = "status.kenari.id"
	bodyLimit   = 8 << 20
)

var (
	heroPattern  = regexp.MustCompile(`<section class="hero([^"]*)">`)
	heroClass    = regexp.MustCompile(`\bb-([gar])\b`)
	staleTag     = regexp.MustCompile(`<[^>]*\bdata-stale\b[^>]*>`)
	groupStart   = regexp.MustCompile(`<details class="group[^"]*" data-group>`)
	groupSummary = regexp.MustCompile(`(?s)<summary[^>]*>(.*?)</summary>`)
	groupName    = regexp.MustCompile(`(?s)<b>(.*?)</b>|<h2[^>]*>(.*?)</h2>`)
	groupCount   = regexp.MustCompile(`\s*\(\d+\)\s*$`)
	rowStart     = regexp.MustCompile(`<div class="mrow" data-id="([^"]+)"`)
	rowName      = regexp.MustCompile(`(?s)<span class="mid"[^>]*>(.*?)</span>`)
	rowTitle     = regexp.MustCompile(`<span class="st" title="([^"]*)">`)
	rowDot       = regexp.MustCompile(`<i class="dot ([a-z]+)"`)
	rowLabel     = regexp.MustCompile(`(?s)<span class="w"[^>]*>(.*?)</span>`)

	incidentHeading = regexp.MustCompile(`(?i)<h2[^>]*class="sec"[^>]*>\s*(?:Incident history|Riwayat insiden)\s*</h2>`)
	incidentStart   = regexp.MustCompile(`<div class="irow[^"]*">`)
	incidentTitle   = regexp.MustCompile(`(?s)<div class="ititle"[^>]*>(.*?)</div>`)
	incidentStatus  = regexp.MustCompile(`(?s)<span class="ist([^"]*)"[^>]*>(.*?)</span>`)
	incidentTime    = regexp.MustCompile(`(?i)<time[^>]*datetime="([^"]+)"`)

	htmlTag = regexp.MustCompile(`(?s)<[^>]+>`)
)

// Kenari marks a model with a colour dot. Green and grey are the two normal
// readings, amber covers both slowness and partial failure, and red is an
// outage.
var (
	dotHealth = map[string]adapters.Health{
		"g": adapters.HealthOK,
		"n": adapters.HealthOK,
		"r": adapters.HealthMajor,
	}
	heroHealth = map[string]adapters.Health{
		"g": adapters.HealthOK,
		"a": adapters.HealthDegraded,
		"r": adapters.HealthMajor,
	}
)

type Kenari struct {
	client *http.Client
}

func NewKenari(client *http.Client) *Kenari {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Kenari{client: client}
}

func (k *Kenari) Kind() string { return KindKenari }

func (k *Kenari) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	page, err := pageURL(t)
	if err != nil {
		return adapters.Report{}, err
	}

	body, status, retryAfter, err := k.get(ctx, page)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	hero := heroPattern.FindSubmatch(body)
	if hero == nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("kenari: %s has no overall status", page)
	}

	stale := staleTag.Match(body)
	report := adapters.Report{
		Global:            overallHealth(hero[1], stale),
		PageID:            pageID,
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	seen := make(map[string]bool)
	position := 0
	for _, start := range groupStart.FindAllIndex(body, -1) {
		rest := body[start[0]:]
		end := len(rest)
		if close := bytes.Index(rest, []byte("</details>")); close >= 0 {
			end = close
		}
		block := rest[:end]
		name := groupOf(block)

		rows := rowStart.FindAllSubmatchIndex(block, -1)
		for i, row := range rows {
			rowEnd := len(block)
			if i+1 < len(rows) {
				rowEnd = rows[i+1][0]
			}
			chunk := block[row[0]:rowEnd]
			id := html.UnescapeString(string(block[row[2]:row[3]]))
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			position++

			display := clean(chunkName(chunk))
			if display == "" {
				display = id
			}
			health := modelHealth(chunk)
			if stale {
				health = adapters.HealthUnknown
			}
			if len(include) > 0 && !include[strings.ToLower(display)] && !include[strings.ToLower(id)] {
				continue
			}

			report.Components = append(report.Components, adapters.ComponentStatus{
				SourceID: id,
				Name:     display,
				Group:    name,
				Position: position,
				Status:   health,
			})
		}
	}

	if len(seen) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("kenari: %s lists no models", page)
	}

	report.Incidents = incidentsOf(body, page)
	return report, nil
}

func pageURL(t adapters.Target) (string, error) {
	endpoint := strings.TrimSpace(t.Endpoint)
	if endpoint == "" {
		endpoint = defaultPath
	}

	raw := endpoint
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		base := strings.TrimRight(strings.TrimSpace(t.URL), "/")
		if base == "" {
			return "", fmt.Errorf("kenari: target has no url")
		}
		raw = base + "/" + strings.TrimLeft(endpoint, "/")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("kenari: parse target url %q: %w", raw, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("kenari: target url %q has no scheme or host", raw)
	}

	query := u.Query()
	if query.Get("lang") == "" {
		query.Set("lang", "en")
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func (k *Kenari) get(ctx context.Context, page string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("kenari: build request: %w", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := k.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("kenari: request %s: %w", page, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return body, resp.StatusCode, 0, fmt.Errorf("kenari: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("kenari: %s returned HTTP %d", page, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

// overallHealth reads the hero's colour class. A class this adapter does not
// know makes no health claim rather than guessing one.
func overallHealth(classes []byte, stale bool) adapters.Health {
	if stale {
		return adapters.HealthUnknown
	}
	match := heroClass.FindSubmatch(classes)
	if match == nil {
		return adapters.HealthUnknown
	}
	if health, ok := heroHealth[string(match[1])]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// groupOf takes the provider name from a group summary. The free models use an
// h2 with the count in it ("Free models (8)") instead of the b tag paid groups
// use, so both are read and the count is dropped.
func groupOf(block []byte) string {
	summary := groupSummary.FindSubmatch(block)
	if summary == nil {
		return ""
	}
	match := groupName.FindSubmatch(summary[1])
	if match == nil {
		return ""
	}
	raw := match[1]
	if len(raw) == 0 {
		raw = match[2]
	}
	return strings.TrimSpace(groupCount.ReplaceAllString(clean(raw), ""))
}

func chunkName(chunk []byte) []byte {
	match := rowName.FindSubmatch(chunk)
	if match == nil {
		return nil
	}
	return match[1]
}

// modelHealth reads a model row. The dot alone separates the normal, amber and
// red states; an amber row is further split by its own words into slowness
// (degraded) and partial failure (partial). Both page languages are understood
// because the label travels with the title.
func modelHealth(chunk []byte) adapters.Health {
	dot := rowDot.FindSubmatch(chunk)
	if dot == nil {
		return adapters.HealthUnknown
	}
	code := string(dot[1])
	if health, ok := dotHealth[code]; ok {
		return health
	}
	if code != "a" {
		return adapters.HealthUnknown
	}

	words := strings.ToLower(titleOf(chunk) + " " + labelOf(chunk))
	if strings.Contains(words, "slow") || strings.Contains(words, "lambat") {
		return adapters.HealthDegraded
	}
	return adapters.HealthPartial
}

func titleOf(chunk []byte) string {
	match := rowTitle.FindSubmatch(chunk)
	if match == nil {
		return ""
	}
	return html.UnescapeString(string(match[1]))
}

func labelOf(chunk []byte) string {
	match := rowLabel.FindSubmatch(chunk)
	if match == nil {
		return ""
	}
	return clean(match[1])
}

// incidentsOf reads the incident history when the page has rows for it. The
// section is empty today, and a row whose shape is not understood is skipped
// rather than failing the whole poll.
func incidentsOf(body []byte, page string) []adapters.Incident {
	heading := incidentHeading.FindIndex(body)
	if heading == nil {
		return nil
	}
	section := body[heading[1]:]
	if end := bytes.Index(section, []byte("</section>")); end >= 0 {
		section = section[:end]
	}

	starts := incidentStart.FindAllIndex(section, -1)
	out := make([]adapters.Incident, 0, len(starts))
	for i, start := range starts {
		end := len(section)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := section[start[0]:end]

		name := ""
		if match := incidentTitle.FindSubmatch(block); match != nil {
			name = clean(match[1])
		}
		if name == "" {
			continue
		}

		status := incidentStatusOf(block)
		started, resolved := incidentTimes(block)
		if status == "resolved" && resolved == nil {
			// Without the recovery time the row would read as an open incident
			// on the site, so a resolved row that cannot be placed is skipped.
			continue
		}

		out = append(out, adapters.Incident{
			SourceID:   incidentID(name, started),
			Name:       name,
			Status:     status,
			StartedAt:  started,
			ResolvedAt: resolved,
			URL:        page,
		})
	}
	return out
}

func incidentStatusOf(block []byte) string {
	status := ""
	if match := incidentStatus.FindSubmatch(block); match != nil {
		status = incidentStatusWord(clean(match[2]))
	}
	if status == "" {
		return "investigating"
	}
	return status
}

func incidentStatusWord(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	switch {
	case text == "":
		return ""
	case strings.Contains(text, "resolved"), strings.Contains(text, "selesai"):
		return "resolved"
	case strings.Contains(text, "monitor"):
		return "monitoring"
	case strings.Contains(text, "identif"):
		return "identified"
	case strings.Contains(text, "investig"):
		return "investigating"
	case strings.Contains(text, "schedul"):
		return "scheduled"
	case strings.Contains(text, "progress"):
		return "in progress"
	case strings.Contains(text, "complet"):
		return "completed"
	default:
		return text
	}
}

// incidentTimes reads the first time in a row as its start and, for a resolved
// row, the second one as its recovery.
func incidentTimes(block []byte) (time.Time, *time.Time) {
	matches := incidentTime.FindAllSubmatch(block, -1)
	if len(matches) == 0 {
		return time.Time{}, nil
	}
	started := pageTime(string(matches[0][1]))
	var resolved *time.Time
	if len(matches) > 1 {
		if at := pageTime(string(matches[1][1])); !at.IsZero() {
			resolved = &at
		}
	}
	return started, resolved
}

func pageTime(value string) time.Time {
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if at, err := time.Parse(layout, strings.TrimSpace(value)); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

// incidentID is stable for a row while its title and start stay the same, so a
// later poll updates the row instead of adding another one.
func incidentID(name string, started time.Time) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	if !started.IsZero() {
		_, _ = h.Write([]byte(started.UTC().Format(time.RFC3339Nano)))
	}
	return fmt.Sprintf("incident-%08x", h.Sum32())
}

func clean(fragment []byte) string {
	text := html.UnescapeString(htmlTag.ReplaceAllString(string(fragment), " "))
	return strings.Join(strings.Fields(text), " ")
}

func init() {
	adapters.Register(NewKenari(nil))
}
