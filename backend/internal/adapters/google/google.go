// Package google reads the three public Google status dashboards: Search,
// Workspace and Cloud. They run the same software, so one adapter serves all
// three. A dashboard renders a product matrix whose cells carry a status icon,
// and the same page publishes products.json and incidents.json beside it. The
// matrix is what says how a product is doing now; the JSON is where the product
// ids and the incident history come from.
package google

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"downradar.info/backend/internal/adapters"
)

const KindGoogle = "google"

// The page names a state in the icon it draws. A cell of the matrix carries one
// of these, and a product's own state is the worst of its cells: a Cloud product
// can be healthy in one region and down in another, and the row says the worst.
var googleState = map[string]adapters.Health{
	"available":          adapters.HealthOK,
	"information":        adapters.HealthOK,
	"informational":      adapters.HealthOK,
	"disruption":         adapters.HealthDegraded,
	"service disruption": adapters.HealthDegraded,
	"warning":            adapters.HealthPartial,
	"outage":             adapters.HealthMajor,
	"service outage":     adapters.HealthMajor,
	"maintenance":        adapters.HealthMaintenance,
	"unknown":            adapters.HealthUnknown,
}

// An incident's impact is the vendor's own status_impact, which the site shows
// as a word beside the notice. The states an update can carry are folded onto
// the words the rest of the site uses.
var googleImpact = map[string]string{
	"service_information": "informational",
	"service_disruption":  "degraded",
	"service_outage":      "major",
	"service_maintenance": "maintenance",
}

var googleIncidentStatus = map[string]string{
	"available":           "resolved",
	"service_information": "informational",
	"service_disruption":  "investigating",
	"service_outage":      "investigating",
	"service_maintenance": "monitoring",
}

var (
	tableRow   = regexp.MustCompile(`(?s)<tr[^>]*>(.*?)</tr>`)
	productTH  = regexp.MustCompile(`(?s)<th[^>]*class=['"][^'"]*__product\b[^'"]*['"][^>]*>(.*?)</th>`)
	productTD  = regexp.MustCompile(`(?s)<td[^>]*class=['"][^'"]*\bproduct-name\b[^'"]*['"][^>]*>(.*?)</td>`)
	stateLabel = regexp.MustCompile(`aria-label=['"]([^'"]+)['"]`)
	stateClass = regexp.MustCompile(`class=['"][^'"]*psd__(available|information|informational|disruption|warning|outage|maintenance|unknown)[^'"]*['"]`)
	htmlTag    = regexp.MustCompile(`<[^>]+>`)
)

type Google struct {
	client *http.Client
}

func NewGoogle(client *http.Client) *Google {
	if client == nil {
		client = adapters.DefaultClient()
	}
	return &Google{client: client}
}

func (g *Google) Kind() string { return KindGoogle }

// googleProduct is one row of the matrix. The title is what the page shows; the
// id is what the JSON catalog uses, which is how an incident names a product.
type googleProduct struct {
	Title string
	State adapters.Health
}

type googleCatalog struct {
	Products []struct {
		Title        string `json:"title"`
		ID           string `json:"id"`
		CurrentTitle string `json:"current_title"`
	} `json:"products"`
}

type googleIncident struct {
	ID               string `json:"id"`
	Begin            string `json:"begin"`
	End              string `json:"end"`
	ExternalDesc     string `json:"external_desc"`
	StatusImpact     string `json:"status_impact"`
	ServiceName      string `json:"service_name"`
	AffectedProducts []struct {
		Title        string `json:"title"`
		ID           string `json:"id"`
		CurrentTitle string `json:"current_title"`
	} `json:"affected_products"`
	MostRecentUpdate struct {
		Status string `json:"status"`
		When   string `json:"when"`
	} `json:"most_recent_update"`
	URI string `json:"uri"`
}

func (g *Google) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	body, status, retryAfter, err := g.get(ctx, t.URL, "text/html")
	if err != nil {
		return adapters.Report{HTTPStatus: status, RetryAfter: retryAfter, Raw: body}, err
	}

	products := parseMatrix(body)
	if len(products) == 0 {
		return adapters.Report{HTTPStatus: status, Raw: body},
			fmt.Errorf("google: %s has no product matrix", t.URL)
	}

	rep := adapters.Report{
		FetchedAt:  time.Now().UTC(),
		HTTPStatus: status,
		Raw:        body,
	}

	// The JSON catalog names each product, and it is where an incident's
	// product id comes from. A dashboard that does not answer it still has a
	// usable matrix, so the read is allowed to fail and the page's own titles
	// are used.
	catalog, _ := g.fetchCatalog(ctx, t.URL)

	ids := make(map[string]string, len(catalog))
	for _, p := range catalog {
		ids[strings.ToLower(p.Title)] = p.ID
		if p.CurrentTitle != "" {
			ids[strings.ToLower(p.CurrentTitle)] = p.ID
		}
	}

	var statuses []adapters.Health
	for position, product := range products {
		id := ids[strings.ToLower(product.Title)]
		if id == "" {
			id = slugify(product.Title)
		}
		statuses = append(statuses, product.State)
		rep.Components = append(rep.Components, adapters.ComponentStatus{
			SourceID: id,
			Name:     product.Title,
			Position: position + 1,
			Status:   product.State,
		})
	}
	rep.Global = adapters.Worst(statuses...)

	incidents, _ := g.fetchIncidents(ctx, t.URL)
	for _, incident := range incidents {
		item, ok := googleIncidentOf(incident, t.URL)
		if ok {
			rep.Incidents = append(rep.Incidents, item)
		}
	}

	return rep, nil
}

func (g *Google) fetchCatalog(ctx context.Context, pageURL string) ([]struct {
	Title        string `json:"title"`
	ID           string `json:"id"`
	CurrentTitle string `json:"current_title"`
}, error) {
	body, _, _, err := g.get(ctx, beside(pageURL, "products.json"), "application/json")
	if err != nil {
		return nil, err
	}
	var catalog googleCatalog
	if err := json.Unmarshal(body, &catalog); err != nil {
		return nil, fmt.Errorf("google: decode the product catalog: %w", err)
	}
	return catalog.Products, nil
}

func (g *Google) fetchIncidents(ctx context.Context, pageURL string) ([]googleIncident, error) {
	body, _, _, err := g.get(ctx, beside(pageURL, "incidents.json"), "application/json")
	if err != nil {
		return nil, err
	}
	var incidents []googleIncident
	if err := json.Unmarshal(body, &incidents); err != nil {
		return nil, fmt.Errorf("google: decode the incident history: %w", err)
	}
	return incidents, nil
}

// beside is a document next to a dashboard's page. Search and Cloud keep their
// documents at the root of the host; Workspace keeps them under the dashboard's
// own path.
func beside(pageURL, name string) string {
	return resolveBeside(pageURL, name)
}

// resolveBeside puts a relative address next to the page that named it. The page
// itself can be the dashboard root or a directory, so its trailing slash decides
// which of the two is kept.
func resolveBeside(pageURL, name string) string {
	target, err := url.Parse(pageURL)
	if err != nil {
		return pageURL
	}
	path := strings.TrimSuffix(target.Path, "/")
	if strings.HasSuffix(path, "/dashboard") {
		path += "/"
	} else {
		path = "/"
	}
	target.Path = path + strings.TrimPrefix(name, "/")
	target.RawQuery = ""
	target.Fragment = ""
	return target.String()
}

// parseMatrix reads a product row and the states of its cells. The page writes a
// product as either a div in the name cell or the row's own header, and a cell's
// state as the icon's label or its class.
func parseMatrix(body []byte) []googleProduct {
	var products []googleProduct
	for _, row := range tableRow.FindAllStringSubmatch(string(body), -1) {
		title := ""
		if m := productTD.FindStringSubmatch(row[1]); m != nil {
			title = cleanText(m[1])
		} else if m := productTH.FindStringSubmatch(row[1]); m != nil {
			title = cleanText(m[1])
		}
		if title == "" || strings.EqualFold(title, "products") {
			continue
		}

		states := cellStates(row[1])
		if len(states) == 0 {
			continue
		}
		products = append(products, googleProduct{
			Title: title,
			State: adapters.Worst(states...),
		})
	}
	return products
}

// cellStates reads every status icon in a row. A product's own state is the
// worst of them, so one region that is down makes the product down.
func cellStates(row string) []adapters.Health {
	var states []adapters.Health
	for _, m := range stateLabel.FindAllStringSubmatch(row, -1) {
		if health, ok := googleLabelHealth(m[1]); ok {
			states = append(states, health)
		}
	}
	if len(states) > 0 {
		return states
	}
	for _, m := range stateClass.FindAllStringSubmatch(row, -1) {
		if health, ok := googleState[strings.ToLower(m[1])]; ok {
			states = append(states, health)
		}
	}
	return states
}

// googleLabelHealth reads an icon's label, which is the state's own name with
// the word status after it.
func googleLabelHealth(label string) (adapters.Health, bool) {
	key := strings.ToLower(strings.TrimSpace(label))
	key = strings.TrimSuffix(key, " status")
	health, ok := googleState[key]
	return health, ok
}

func googleIncidentOf(incident googleIncident, pageURL string) (adapters.Incident, bool) {
	started, err := time.Parse(time.RFC3339, incident.Begin)
	if err != nil {
		return adapters.Incident{}, false
	}

	name := incidentName(incident.ExternalDesc)
	if name == "" {
		name = strings.TrimSpace(incident.ServiceName)
	}
	if name == "" {
		for _, product := range incident.AffectedProducts {
			if product.CurrentTitle != "" {
				name = product.CurrentTitle
				break
			}
			if product.Title != "" {
				name = product.Title
				break
			}
		}
	}
	if name == "" {
		name = "Google status"
	}

	item := adapters.Incident{
		SourceID:  incident.ID,
		Name:      clip(name, 160),
		Impact:    googleImpact[strings.ToLower(strings.TrimSpace(incident.StatusImpact))],
		StartedAt: started.UTC(),
	}
	if incident.End != "" {
		if at, err := time.Parse(time.RFC3339, incident.End); err == nil {
			resolved := at.UTC()
			item.ResolvedAt = &resolved
		}
	}

	status := strings.ToLower(strings.TrimSpace(incident.MostRecentUpdate.Status))
	item.Status = googleIncidentStatus[status]
	if item.Status == "" {
		if item.ResolvedAt != nil {
			item.Status = "resolved"
		} else {
			item.Status = "investigating"
		}
	}

	if incident.URI != "" {
		item.URL = resolveBeside(pageURL, incident.URI)
	}
	return item, true
}

// incidentName is the one line a notice is called by. Workspace writes its
// description as a markdown summary followed by paragraphs, while Search and
// Cloud write a sentence, so both have to end as the same short title.
func incidentName(description string) string {
	value := strings.ReplaceAll(description, "**", "")
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.Join(strings.Fields(value), " ")
	if i := strings.Index(strings.ToLower(value), "description:"); i > 0 {
		value = value[:i]
	}
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), "Summary:"))
	return strings.TrimSpace(value)
}

// clip keeps an incident's description to one line. The page's own sentence is
// a paragraph, and the site shows a title rather than a page of text.
func clip(value string, limit int) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "..."
}

func cleanText(fragment string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTag.ReplaceAllString(fragment, " ")))
}

// slugify is the id a product falls back to when the catalog does not name it,
// so the row still has a stable identity between polls.
func slugify(value string) string {
	var out strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(value) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			out.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && out.Len() > 0 {
				out.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(out.String(), "-")
}

func (g *Google) get(ctx context.Context, target, accept string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("google: build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("google: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("google: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("google: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewGoogle(nil))
}
