// Package vmwarecloud reads Broadcom's VMware Cloud Services status portal at
// status.broadcom.com. The portal runs on sorryapp, whose JSON API lists the
// page's components as a tree of products and regions. One service is one
// product group (or one component picked by id); its components are the nodes
// under that selection and its incidents are the active and recently resolved
// notices that name one of them.
package vmwarecloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"downradar.info/backend/internal/adapters"
)

const KindVMwareCloud = "vmware-cloud"

const (
	defaultCacheTTL = 2 * time.Minute
	pageComponentID = 61198
	pageRootName    = "VMware Cloud Services"
	pageIDBase      = "status.broadcom.com/services/vmware-cloud-services"
	maxPages        = 20
	bodyLimit       = 8 << 20
)

// Component states from the portal's JSON API. Maintenance counts as
// maintenance, partial and major faults keep their place on the scale, and an
// unfamiliar name is reported as unknown rather than guessed.
var stateHealth = map[string]adapters.Health{
	"operational":           adapters.HealthOK,
	"ok":                    adapters.HealthOK,
	"normal":                adapters.HealthOK,
	"available":             adapters.HealthOK,
	"degraded":              adapters.HealthDegraded,
	"degraded_performance":  adapters.HealthDegraded,
	"performance_degraded":  adapters.HealthDegraded,
	"minor":                 adapters.HealthDegraded,
	"partial":               adapters.HealthPartial,
	"partial_outage":        adapters.HealthPartial,
	"major":                 adapters.HealthMajor,
	"major_outage":          adapters.HealthMajor,
	"outage":                adapters.HealthMajor,
	"maintenance":           adapters.HealthMaintenance,
	"under_maintenance":     adapters.HealthMaintenance,
	"scheduled_maintenance": adapters.HealthMaintenance,
	"planned_maintenance":   adapters.HealthMaintenance,
}

type VMwareCloud struct {
	client *http.Client

	ttl   time.Duration
	now   func() time.Time
	mu    sync.Mutex
	cache map[string]cachedResponse
	group singleflight.Group
}

type cachedResponse struct {
	body    []byte
	status  int
	fetched time.Time
}

type fetchResult struct {
	body   []byte
	status int
}

type fetchError struct {
	err        error
	status     int
	retryAfter time.Duration
}

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

func NewVMwareCloud(client *http.Client) *VMwareCloud {
	return newVMwareCloud(client, defaultCacheTTL, time.Now)
}

func newVMwareCloud(client *http.Client, ttl time.Duration, now func() time.Time) *VMwareCloud {
	if client == nil {
		client = adapters.DefaultClient()
	}
	if now == nil {
		now = time.Now
	}
	return &VMwareCloud{
		client: client,
		ttl:    ttl,
		now:    now,
		cache:  map[string]cachedResponse{},
	}
}

func (v *VMwareCloud) Kind() string { return KindVMwareCloud }

type componentNode struct {
	ID       int64            `json:"id"`
	Name     string           `json:"name"`
	State    string           `json:"state"`
	ParentID *int64           `json:"parent_id,omitempty"`
	Position int              `json:"position"`
	Children []*componentNode `json:"children,omitempty"`
}

type apiComponent struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	State    string `json:"state"`
	ParentID *int64 `json:"parent_id"`
	Position int    `json:"position"`
	Links    struct {
		Children struct {
			Count int `json:"count"`
		} `json:"children"`
	} `json:"links"`
}

type apiComponents struct {
	Components []apiComponent `json:"components"`
	Meta       struct {
		NextPage string `json:"next_page"`
	} `json:"meta"`
}

type apiNotice struct {
	ID            int64  `json:"id"`
	Type          string `json:"type"`
	State         string `json:"state"`
	TimelineState string `json:"timeline_state"`
	Subject       string `json:"subject"`
	URL           string `json:"url"`
	BeginsAt      string `json:"begins_at"`
	EndsAt        string `json:"ends_at"`
	BeganAt       string `json:"began_at"`
	EndedAt       string `json:"ended_at"`
}

type noticesPage struct {
	Notices []apiNotice `json:"notices"`
	Meta    struct {
		NextPage string `json:"next_page"`
	} `json:"meta"`
}

type noticeComponent struct {
	ID int64 `json:"id"`
}

type apiNoticeDetail struct {
	Notice struct {
		apiNotice
		Components []noticeComponent `json:"components"`
	} `json:"notice"`
}

func (v *VMwareCloud) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	apiBase, err := apiBaseFor(t.URL)
	if err != nil {
		return adapters.Report{}, err
	}

	treeBody, status, err := v.cached(ctx, apiBase+"tree/"+strconv.Itoa(pageComponentID),
		func() ([]byte, int, time.Duration, error) {
			return v.loadTree(ctx, apiBase)
		})
	if err != nil {
		return reportError(err, treeBody, status)
	}

	var root componentNode
	if err := json.Unmarshal(treeBody, &root); err != nil {
		return adapters.Report{HTTPStatus: status, Raw: treeBody},
			fmt.Errorf("vmware-cloud: decode components: %w", err)
	}

	selected, err := findNode(&root, t.Endpoint)
	if err != nil {
		return adapters.Report{HTTPStatus: status}, err
	}

	ids := map[int64]bool{}
	var collect func(node *componentNode)
	collect = func(node *componentNode) {
		ids[node.ID] = true
		for _, child := range node.Children {
			collect(child)
		}
	}
	collect(selected)

	pageID := pageIDBase
	if selected.ID != pageComponentID {
		pageID = pageIDBase + "/" + strconv.FormatInt(selected.ID, 10)
	}

	rep := adapters.Report{
		PageID:            pageID,
		FetchedAt:         v.now().UTC(),
		HTTPStatus:        status,
		ReplaceComponents: true,
	}

	include := adapters.LowerSet(t.Include)
	position := 0
	var statuses []adapters.Health

	var visit func(node *componentNode, group string)
	visit = func(node *componentNode, group string) {
		for _, child := range node.Children {
			position++
			health := healthOf(child.State)
			statuses = append(statuses, health)
			if len(include) == 0 || include[normalizeName(child.Name)] {
				rep.Components = append(rep.Components, adapters.ComponentStatus{
					SourceID: strconv.FormatInt(child.ID, 10),
					Name:     strings.TrimSpace(child.Name),
					Group:    strings.TrimSpace(group),
					Position: position,
					Status:   health,
				})
			}
			visit(child, child.Name)
		}
	}
	visit(selected, "")

	global := adapters.HealthUnknown
	if len(statuses) > 0 {
		global = adapters.Worst(statuses...)
	}
	if selected.ID != pageComponentID {
		own := healthOf(selected.State)
		if len(statuses) == 0 {
			global = own
		} else {
			global = adapters.Worst(append([]adapters.Health{own}, statuses...)...)
		}
	}
	rep.Global = global

	if raw, err := json.Marshal(selected); err == nil {
		rep.Raw = raw
	}

	incidents, err := v.incidents(ctx, apiBase, ids)
	if err != nil {
		return reportError(err, rep.Raw, status)
	}
	rep.Incidents = incidents

	return rep, nil
}

func reportError(err error, raw []byte, status int) (adapters.Report, error) {
	rep := adapters.Report{HTTPStatus: status, Raw: raw}
	var fe *fetchError
	if errors.As(err, &fe) {
		rep.HTTPStatus = fe.status
		rep.RetryAfter = fe.retryAfter
	}
	return rep, err
}

func (v *VMwareCloud) loadTree(ctx context.Context, apiBase string) ([]byte, int, time.Duration, error) {
	root := &componentNode{ID: pageComponentID, Name: pageRootName}
	nodes := map[int64]*componentNode{pageComponentID: root}
	pending := []int64{pageComponentID}
	status := 0

	for round := 0; len(pending) > 0 && round < maxPages; round++ {
		rows, pageStatus, retryAfter, err := v.children(ctx, apiBase, pending)
		status = pageStatus
		if err != nil {
			return nil, status, retryAfter, err
		}
		var next []int64
		for _, row := range rows {
			if row.ParentID == nil {
				continue
			}
			parent := nodes[*row.ParentID]
			if parent == nil {
				continue
			}
			child := &componentNode{
				ID:       row.ID,
				Name:     row.Name,
				State:    row.State,
				ParentID: row.ParentID,
				Position: row.Position,
			}
			parent.Children = append(parent.Children, child)
			nodes[row.ID] = child
			if row.Links.Children.Count > 0 {
				next = append(next, row.ID)
			}
		}
		pending = next
	}

	body, err := json.Marshal(root)
	if err != nil {
		return nil, status, 0, fmt.Errorf("vmware-cloud: encode components: %w", err)
	}
	return body, status, 0, nil
}

func (v *VMwareCloud) children(ctx context.Context, apiBase string, ids []int64) ([]apiComponent, int, time.Duration, error) {
	query := url.Values{}
	for _, id := range ids {
		query.Add("filter[parent_id_in][]", strconv.FormatInt(id, 10))
	}
	next := apiBase + "components?" + query.Encode()

	var rows []apiComponent
	status := 0
	for page := 0; next != "" && page < maxPages; page++ {
		body, pageStatus, retryAfter, err := v.get(ctx, next)
		status = pageStatus
		if err != nil {
			return nil, status, retryAfter, err
		}
		var resp apiComponents
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, status, 0, fmt.Errorf("vmware-cloud: decode components: %w", err)
		}
		rows = append(rows, resp.Components...)
		next = resolvePage(apiBase, resp.Meta.NextPage)
	}
	return rows, status, 0, nil
}

func (v *VMwareCloud) incidents(ctx context.Context, apiBase string, ids map[int64]bool) ([]adapters.Incident, error) {
	body, _, err := v.cached(ctx, apiBase+"notices/"+strconv.Itoa(pageComponentID),
		func() ([]byte, int, time.Duration, error) {
			return v.loadNotices(ctx, apiBase)
		})
	if err != nil {
		return nil, err
	}

	var page noticesPage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("vmware-cloud: decode notices: %w", err)
	}

	var incidents []adapters.Incident
	for _, notice := range page.Notices {
		if notice.ID == 0 {
			continue
		}
		detailBody, _, err := v.cached(ctx, apiBase+"notice/"+strconv.FormatInt(notice.ID, 10),
			func() ([]byte, int, time.Duration, error) {
				return v.loadNotice(ctx, apiBase, notice.ID)
			})
		if err != nil {
			// Without the detail's component list a notice cannot be tied to a
			// service, so it is left out rather than shown on every service.
			continue
		}
		var detail apiNoticeDetail
		if err := json.Unmarshal(detailBody, &detail); err != nil {
			continue
		}
		matched := false
		for _, component := range detail.Notice.Components {
			if ids[component.ID] {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if detail.Notice.ID != 0 {
			notice = detail.Notice.apiNotice
		}
		incidents = append(incidents, incidentOf(notice))
	}
	return incidents, nil
}

func (v *VMwareCloud) loadNotices(ctx context.Context, apiBase string) ([]byte, int, time.Duration, error) {
	query := url.Values{}
	query.Set("filter[components_id_eq]", strconv.Itoa(pageComponentID))
	for _, state := range []string{"present", "future", "past_recent"} {
		query.Add("filter[timeline_state_in][]", state)
	}
	next := apiBase + "notices?" + query.Encode()

	var all noticesPage
	status := 0
	for page := 0; next != "" && page < maxPages; page++ {
		body, pageStatus, retryAfter, err := v.get(ctx, next)
		status = pageStatus
		if err != nil {
			return nil, status, retryAfter, err
		}
		var resp noticesPage
		if err := json.Unmarshal(body, &resp); err != nil {
			return body, status, 0, fmt.Errorf("vmware-cloud: decode notices: %w", err)
		}
		all.Notices = append(all.Notices, resp.Notices...)
		next = resolvePage(apiBase, resp.Meta.NextPage)
	}

	out, err := json.Marshal(all)
	if err != nil {
		return nil, status, 0, fmt.Errorf("vmware-cloud: encode notices: %w", err)
	}
	return out, status, 0, nil
}

func (v *VMwareCloud) loadNotice(ctx context.Context, apiBase string, id int64) ([]byte, int, time.Duration, error) {
	body, status, retryAfter, err := v.get(ctx, apiBase+"notices/"+strconv.FormatInt(id, 10))
	if err != nil {
		return nil, status, retryAfter, err
	}
	return body, status, 0, nil
}

func incidentOf(notice apiNotice) adapters.Incident {
	state := strings.ToLower(strings.TrimSpace(notice.State))
	name := strings.TrimSpace(notice.Subject)
	if name == "" {
		name = "VMware Cloud incident " + strconv.FormatInt(notice.ID, 10)
	}

	started := parseTime(notice.BeganAt)
	if started.IsZero() {
		started = parseTime(notice.BeginsAt)
	}
	var resolved *time.Time
	switch state {
	case "resolved", "complete", "canceled", "cancelled":
		if at := parseTime(notice.EndedAt); !at.IsZero() {
			resolved = &at
		}
	}

	impact := ""
	switch strings.ToLower(strings.TrimSpace(notice.Type)) {
	case "planned":
		impact = "maintenance"
	case "unplanned":
		impact = "incident"
	default:
		impact = strings.ToLower(strings.TrimSpace(notice.Type))
	}

	return adapters.Incident{
		SourceID:   strconv.FormatInt(notice.ID, 10),
		Name:       name,
		Status:     state,
		Impact:     impact,
		StartedAt:  started,
		ResolvedAt: resolved,
		URL:        strings.TrimSpace(notice.URL),
	}
}

func parseTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	if at, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return at.UTC()
	}
	return time.Time{}
}

func healthOf(state string) adapters.Health {
	key := strings.ToLower(strings.TrimSpace(state))
	key = strings.NewReplacer(" ", "_", "-", "_").Replace(key)
	if health, ok := stateHealth[key]; ok {
		return health
	}
	return adapters.HealthUnknown
}

func normalizeName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func findNode(root *componentNode, selection string) (*componentNode, error) {
	sel := strings.TrimSpace(selection)
	if sel == "" {
		return root, nil
	}
	if id, err := strconv.ParseInt(sel, 10, 64); err == nil {
		if node := findID(root, id); node != nil {
			return node, nil
		}
		return nil, fmt.Errorf("vmware-cloud: component %d is not on the status page", id)
	}

	if want := normalizeName(sel); want != "" {
		var matches []*componentNode
		collectByName(root, want, &matches)
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return nil, fmt.Errorf("vmware-cloud: %q names %d components; use the component id or its parent path", selection, len(matches))
		}
	}

	parts := strings.Split(sel, "/")
	path := make([]string, 0, len(parts))
	for _, part := range parts {
		if normalized := normalizeName(part); normalized != "" {
			path = append(path, normalized)
		}
	}
	if len(path) == 0 {
		return root, nil
	}
	if path[0] == normalizeName(root.Name) {
		path = path[1:]
		if len(path) == 0 {
			return root, nil
		}
	}

	current := root
	for _, want := range path {
		var found *componentNode
		for _, child := range current.Children {
			if normalizeName(child.Name) == want {
				found = child
				break
			}
		}
		if found == nil {
			return nil, fmt.Errorf("vmware-cloud: %q is not on the status page", selection)
		}
		current = found
	}
	return current, nil
}

func findID(node *componentNode, id int64) *componentNode {
	if node.ID == id {
		return node
	}
	for _, child := range node.Children {
		if found := findID(child, id); found != nil {
			return found
		}
	}
	return nil
}

func collectByName(node *componentNode, want string, out *[]*componentNode) {
	for _, child := range node.Children {
		if normalizeName(child.Name) == want {
			*out = append(*out, child)
		}
		collectByName(child, want, out)
	}
}

func apiBaseFor(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("vmware-cloud: parse target url %q: %w", raw, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("vmware-cloud: target url %q has no scheme or host", raw)
	}
	return parsed.Scheme + "://" + parsed.Host + "/api/v1/", nil
}

func resolvePage(apiBase, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	parsed, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if parsed.IsAbs() {
		return parsed.String()
	}
	base, err := url.Parse(apiBase)
	if err != nil {
		return ""
	}
	return base.ResolveReference(parsed).String()
}

func (v *VMwareCloud) cached(ctx context.Context, key string, load func() ([]byte, int, time.Duration, error)) ([]byte, int, error) {
	if body, status, ok := v.lookup(key); ok {
		return body, status, nil
	}

	value, err, _ := v.group.Do(key, func() (any, error) {
		if body, status, ok := v.lookup(key); ok {
			return fetchResult{body: body, status: status}, nil
		}
		body, status, retryAfter, err := load()
		if err != nil {
			return nil, &fetchError{err: err, status: status, retryAfter: retryAfter}
		}
		v.store(key, body, status)
		return fetchResult{body: body, status: status}, nil
	})
	if err != nil {
		return nil, 0, err
	}
	result := value.(fetchResult)
	return result.body, result.status, nil
}

func (v *VMwareCloud) lookup(key string) ([]byte, int, bool) {
	if v.ttl <= 0 {
		return nil, 0, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, ok := v.cache[key]
	if !ok {
		return nil, 0, false
	}
	if v.now().Sub(entry.fetched) >= v.ttl {
		delete(v.cache, key)
		return nil, 0, false
	}
	return entry.body, entry.status, true
}

func (v *VMwareCloud) store(key string, body []byte, status int) {
	if v.ttl <= 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	for cachedKey, entry := range v.cache {
		if now.Sub(entry.fetched) >= v.ttl {
			delete(v.cache, cachedKey)
		}
	}
	v.cache[key] = cachedResponse{body: body, status: status, fetched: now}
}

func (v *VMwareCloud) get(ctx context.Context, target string) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vmware-cloud: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", adapters.UserAgent)

	resp, err := v.client.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("vmware-cloud: request %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return nil, resp.StatusCode, 0, fmt.Errorf("vmware-cloud: read %s: %w", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, adapters.RetryAfter(resp),
			fmt.Errorf("vmware-cloud: %s returned HTTP %d", target, resp.StatusCode)
	}
	return body, resp.StatusCode, 0, nil
}

func init() {
	adapters.Register(NewVMwareCloud(nil))
}
