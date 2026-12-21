// Package vpsdime reads VPSDime's service status page. The page is rendered on
// the server and has no JSON API. Its location table and overall status line
// say how each location is doing now, and the incident records under it carry
// their own timelines. The RSS feed at the same address serves the recent
// records only, so the page itself is read.
package vpsdime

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

const KindVPSDime = "vpsdime"

const pageID = "vpsdime.com/service-status"

// The legend above the table gives each state its own colour: green the
// normal state, red an open incident, amber maintenance in progress and blue a
// scheduled window. That is how the site's own states map onto ours.
var vpsdimeHealth = map[string]adapters.Health{
	"operational":             adapters.HealthOK,
	"open incident":           adapters.HealthMajor,
	"maintenance in progress": adapters.HealthDegraded,
	"maintenance scheduled":   adapters.HealthMaintenance,
	"unknown":                 adapters.HealthUnknown,
}

// The overall line above the table summarises every location. A page that
// words it differently still has its rows to fall back on.
var vpsdimeOverall = map[string]adapters.Health{
	"all systems operational":              adapters.HealthOK,
	"all systems are operational":          adapters.HealthOK,
	"all services operational":             adapters.HealthOK,
	"some systems are experiencing issues": adapters.HealthDegraded,
	"partial outage":                       adapters.HealthPartial,
	"major outage":                         adapters.HealthMajor,
	"maintenance in progress":              adapters.HealthMaintenance,
}

// An incident record and each update in its timeline carry a state class. An
// update is a further report on an open incident, not a state of its own.
var vpsdimeIncidentState = map[string]string{
	"investigating": "investigating",
	"monitoring":    "monitoring",
	"resolved":      "resolved",
	"resolution":    "resolved",
	"scheduled":     "scheduled",
	"in-progress":   "in progress",
	"completed":     "completed",
	"cancelled":     "cancelled",
}

var (
	overallPattern = regexp.MustCompile(`(?s)<div class="status-overall"[^>]*>.*?<strong>(.*?)</strong>`)

	locationTablePattern = regexp.MustCompile(`(?s)<table[^>]*id="status-table"[^>]*>(.*?)</table>`)
	locationRowPattern   = regexp.MustCompile(`(?s)<tr[^>]*>(.*?)</tr>`)
	locationNamePattern  = regexp.MustCompile(`(?s)<th[^>]*scope="row"[^>]*>(.*?)</th>`)
	locationCellPattern  = regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`)

	incidentSectionPattern = regexp.MustCompile(`(?s)<section[^>]*id="incidents"[^>]*>(.*?)</section>`)
	recordStartPattern     = regexp.MustCompile(`<details[^>]*id="(incident-[0-9]+)"[^>]*>`)
	recordTimePattern      = regexp.MustCompile(`<time datetime="([^"]+)"`)
	recordTitlePattern     = regexp.MustCompile(`(?s)<h3>(.*?)</h3>`)
	recordMetaPattern      = regexp.MustCompile(`(?s)<span class="record-meta">(.*?)<i class="record-toggle"`)
	recordMetaPlace        = regexp.MustCompile(`(?s)<span>(.*?)</span>`)
	recordMetaState        = regexp.MustCompile(`record-state--([a-z-]+)`)
	recordSummaryPattern   = regexp.MustCompile(`(?s)<span class="record-summary">(.*?)</span>`)
	affectedPattern        = regexp.MustCompile(`(?i)Affected:\s*(.*)$`)
	recordTimelinePattern  = regexp.MustCompile(`(?s)<ol class="incident-timeline">(.*?)</ol>`)
	updatePattern          = regexp.MustCompile(`(?s)<li class="incident-update is-([a-z-]+)"><strong>.*?</strong><time datetime="([^"]+)"`)
	stateClassPattern      = regexp.MustCompile(`record-state--([a-z-]+)`)

	htmlTag = regexp.MustCompile(`<[^>]+>`)
)

type VPSDime struct {
	client *http.Client
}

func NewVPSDime(client *http.Client) *VPSDime {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &VPSDime{client: client}
}

func (v *VPSDime) Kind() string { return KindVPSDime }

func (v *VPSDime) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	body, status, retryAfter, err := v.get(ctx, t.URL)
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	table := locationTablePattern.FindSubmatch(body)
	if table == nil {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("vpsdime: %s has no location table", t.URL)
	}

	rep := adapters.Report{
		PageID:            pageID,
		FetchedAt:         time.Now().UTC(),
		HTTPStatus:        status,
		Raw:               body,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	var statuses []adapters.Health
	seen := make(map[string]bool, 8)
	for _, row := range locationRowPattern.FindAllSubmatch(table[1], -1) {
		nameMatch := locationNamePattern.FindSubmatch(row[1])
		if nameMatch == nil {
			continue
		}
		name := cleanText(nameMatch[1])
		if name == "" {
			continue
		}
		cells := locationCellPattern.FindAllSubmatch(row[1], -1)
		if len(cells) == 0 {
			continue
		}
		health := healthOfCell(cells[len(cells)-1][1])
		statuses = append(statuses, health)

		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(include) > 0 && !include[strings.ToLower(name)] {
			continue
		}
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: slugify(name),
			Name:     name,
			Position: len(rep.Components) + 1,
			Status:   health,
		})
	}

	if len(seen) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("vpsdime: %s lists no locations", t.URL)
	}

	rep.Global = overallOf(body)
	if worst := adapters.Worst(statuses...); worst.Severity() > rep.Global.Severity() {
		rep.Global = worst
	}

	base := strings.TrimRight(t.URL, "/")
	if section := incidentSectionPattern.FindSubmatch(body); section != nil {
		rep.Incidents = incidentsOf(section[1], base)
	}

	return rep, nil
}

// overallOf reads the page's own summary line. A page without it is judged by
// the location rows alone.
func overallOf(body []byte) adapters.Health {
	match := overallPattern.FindSubmatch(body)
	if match == nil {
		return adapters.HealthUnknown
	}
	if health, ok := vpsdimeOverall[strings.ToLower(cleanText(match[1]))]; ok {
		return health
	}
	return adapters.HealthUnknown
}

// incidentsOf reads the incident records on the page. A record's own anchor is
// its id, and its block runs until the next record of the same kind.
func incidentsOf(section []byte, pageURL string) []adapters.Incident {
	starts := recordStartPattern.FindAllSubmatchIndex(section, -1)
	out := make([]adapters.Incident, 0, len(starts))
	for i, start := range starts {
		end := len(section)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := section[start[0]:end]
		if item, ok := incidentOf(block, string(section[start[2]:start[3]]), pageURL); ok {
			out = append(out, item)
		}
	}
	return out
}

func incidentOf(block []byte, id, pageURL string) (adapters.Incident, bool) {
	title := recordTitlePattern.FindSubmatch(block)
	if title == nil {
		return adapters.Incident{}, false
	}
	name := cleanText(title[1])
	if name == "" {
		return adapters.Incident{}, false
	}

	started := time.Time{}
	if match := recordTimePattern.FindSubmatch(block); match != nil {
		started = pageTime(string(match[1]))
	}

	status := ""
	location := ""
	if meta := recordMetaPattern.FindSubmatch(block); meta != nil {
		if place := recordMetaPlace.FindSubmatch(meta[1]); place != nil {
			location = cleanText(place[1])
		}
		if class := recordMetaState.FindSubmatch(meta[1]); class != nil {
			status = vpsdimeIncidentState[string(class[1])]
		}
	}

	affected := ""
	if summary := recordSummaryPattern.FindSubmatch(block); summary != nil {
		if match := affectedPattern.FindSubmatch([]byte(cleanText(summary[1]))); match != nil {
			affected = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(match[1])), "."))
		}
	}
	if affected == "" {
		affected = location
	}

	var resolvedAt *time.Time
	if timeline := recordTimelinePattern.FindSubmatch(block); timeline != nil {
		updates := updatePattern.FindAllSubmatch(timeline[1], -1)
		if len(updates) > 0 {
			if at := pageTime(string(updates[0][2])); !at.IsZero() {
				started = at
			}
			for _, update := range updates {
				state := vpsdimeIncidentState[string(update[1])]
				if state == "" {
					continue
				}
				status = state
				if state == "resolved" || state == "completed" {
					if at := pageTime(string(update[2])); !at.IsZero() {
						resolvedAt = &at
					}
				}
			}
		}
	}
	if started.IsZero() {
		return adapters.Incident{}, false
	}
	if status == "" {
		status = "investigating"
	}
	if status != "resolved" && status != "completed" && status != "cancelled" {
		resolvedAt = nil
	}

	return adapters.Incident{
		SourceID:   id,
		Name:       name,
		Status:     status,
		Impact:     affected,
		StartedAt:  started,
		ResolvedAt: resolvedAt,
		URL:        pageURL + "#" + id,
	}, true
}

// pageTime reads a timestamp the page writes without a zone. Its notices are
// written in US Central time, CST in winter and CDT in summer, so the wall
// clock is read as Central time rather than the server's.
func pageTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04"} {
		at, err := time.ParseInLocation(layout, value, time.UTC)
		if err != nil {
			continue
		}
		return at.Add(-centralOffset(at)).UTC()
	}
	return time.Time{}
}

// centralOffset is how far US Central is from UTC at a local wall-clock time.
func centralOffset(local time.Time) time.Duration {
	year := local.Year()
	dstStart := nthSunday(year, time.March, 2).Add(2 * time.Hour)
	dstEnd := nthSunday(year, time.November, 1).Add(2 * time.Hour)
	if !local.Before(dstStart) && local.Before(dstEnd) {
		return -5 * time.Hour
	}
	return -6 * time.Hour
}

func nthSunday(year int, month time.Month, n int) time.Time {
	first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	offset := (7 - int(first.Weekday())) % 7
	return first.AddDate(0, 0, offset+7*(n-1))
}

// healthOfCell reads a location's state from its table cell: by the word the
// page prints, and by the state class when the word is not one it knows.
func healthOfCell(raw []byte) adapters.Health {
	if health, ok := vpsdimeHealth[strings.ToLower(cleanText(raw))]; ok {
		return health
	}
	if class := stateClassPattern.FindSubmatch(raw); class != nil {
		switch string(class[1]) {
		case "completed", "resolved", "cancelled":
			return adapters.HealthOK
		case "investigating":
			return adapters.HealthMajor
		case "monitoring", "update", "in-progress":
			return adapters.HealthDegraded
		case "scheduled":
			return adapters.HealthMaintenance
		}
	}
	return adapters.HealthUnknown
}

// cleanText is the text of a fragment with its markup taken off.
func cleanText(raw []byte) string {
	text := htmlTag.ReplaceAllString(string(raw), " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

// slugify keeps a stable component id for a location, so its name can change
// without making a new component.
func slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	if b.Len() == 0 {
		return name
	}
	return b.String()
}

func (v *VPSDime) get(ctx context.Context, target string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vpsdime: build request: %w", err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := v.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vpsdime: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("vpsdime: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("vpsdime: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewVPSDime(nil))
}
