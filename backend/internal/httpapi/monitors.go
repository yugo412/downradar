package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"

	"downradar.info/backend/internal/store"
)

// monitorComponentBody is one checked URL in a create request or component
// route. A nil field is simply not provided; the store fills defaults and
// checks what is required.
type monitorComponentBody struct {
	Name            *string           `json:"name"`
	URL             *string           `json:"url"`
	Kind            *string           `json:"kind"`
	TimeoutMS       *int              `json:"timeoutMs"`
	Method          *string           `json:"method"`
	Headers         map[string]string `json:"headers"`
	AuthType        *string           `json:"authType"`
	AuthUsername    *string           `json:"authUsername"`
	AuthPassword    *string           `json:"authPassword"`
	AuthToken       *string           `json:"authToken"`
	Body            *string           `json:"body"`
	BodyType        *string           `json:"bodyType"`
	IntervalSeconds *int              `json:"intervalSeconds"`
}

func (b monitorComponentBody) input() store.MonitorComponentInput {
	var in store.MonitorComponentInput
	if b.Name != nil {
		in.Name = clean(sanitize(*b.Name))
	}
	if b.URL != nil {
		in.URL = clean(sanitize(*b.URL))
	}
	if b.Kind != nil {
		in.Kind = clean(sanitize(*b.Kind))
	}
	if b.TimeoutMS != nil {
		in.TimeoutMS = *b.TimeoutMS
	}
	if b.Method != nil {
		in.Method = clean(sanitize(*b.Method))
	}
	if b.Headers != nil {
		in.Headers = make(map[string]string, len(b.Headers))
		for name, value := range b.Headers {
			in.Headers[clean(sanitize(name))] = sanitize(value)
		}
	}
	if b.AuthType != nil {
		in.AuthType = clean(sanitize(*b.AuthType))
	}
	if b.AuthUsername != nil {
		in.AuthUsername = *b.AuthUsername
	}
	if b.AuthPassword != nil {
		in.AuthPassword = *b.AuthPassword
	}
	if b.AuthToken != nil {
		in.AuthToken = clean(sanitize(*b.AuthToken))
	}
	if b.Body != nil {
		in.Body = *b.Body
	}
	if b.BodyType != nil {
		in.BodyType = clean(sanitize(*b.BodyType))
	}
	if b.IntervalSeconds != nil {
		in.IntervalSeconds = b.IntervalSeconds
	}
	return in
}

// monitorPayload carries the fields the monitor routes accept. A nil field is
// left alone on an update; create requires name and components.
type monitorPayload struct {
	Name                *string                `json:"name"`
	Visibility          *string                `json:"visibility"`
	PollIntervalSeconds *int                   `json:"pollIntervalSeconds"`
	Paused              *bool                  `json:"paused"`
	Components          []monitorComponentBody `json:"components"`
	// CreateAlert asks for the default owner alert on creation. Omitted means
	// yes, matching the checked creation form; false opts out.
	CreateAlert *bool `json:"createAlert"`
}

func decodeJSONBody[T any](w http.ResponseWriter, r *http.Request, dst *T) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return false
	}
	return true
}

func monitorName(value string) (string, bool) {
	name := clean(sanitize(value))
	if utf8.RuneCountInString(name) > 80 {
		return "", false
	}
	return name, true
}

// writeMonitorError turns the store's monitor sentinels into the lower-case
// messages a person reads on the form.
func (h *handlers) writeMonitorError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrMonitorOwner):
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in required"})
	case errors.Is(err, store.ErrMonitorName):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a monitor needs a name"})
	case errors.Is(err, store.ErrMonitorVisibility):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "visibility must be public or private"})
	case errors.Is(err, store.ErrMonitorInterval):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that check interval is not offered"})
	case errors.Is(err, store.ErrMonitorComponent):
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "a component needs a name and an http address",
		})
	case errors.Is(err, store.ErrMonitorURL):
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "that address is not allowed; use a public http or https address",
		})
	case errors.Is(err, store.ErrMonitorCheckTimeout):
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "the check timeout must be between 1 and 30000 milliseconds",
		})
	case errors.Is(err, store.ErrMonitorMethod):
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "the method must be GET, POST or HEAD",
		})
	case errors.Is(err, store.ErrMonitorHeader):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that request header is not allowed"})
	case errors.Is(err, store.ErrMonitorAuth):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that authentication setting is not valid"})
	case errors.Is(err, store.ErrMonitorBody):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that request body is not valid"})
	case errors.Is(err, store.ErrMonitorComponentInterval):
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "that component interval is not offered",
		})
	case errors.Is(err, store.ErrMonitorNoAppKey):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "saving secrets is not configured on this install",
		})
	case errors.Is(err, store.ErrMonitorTargetTaken):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "that address is already checked by this monitor",
		})
	case errors.Is(err, store.ErrMonitorNeedsComponent):
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "a monitor needs at least one component",
		})
	case errors.Is(err, store.ErrMonitorComponentLimit):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "this monitor has reached its component limit",
		})
	case errors.Is(err, store.ErrMonitorLimit):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "your account has reached its monitor limit; delete a monitor first",
		})
	case errors.Is(err, store.ErrSlugTaken):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "another service already answers to that address",
		})
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrNotMonitor):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "monitor not found"})
	default:
		h.fail(w, r, err)
	}
}

func (h *handlers) monitorService(ctx context.Context, slug string) (*store.AdminService, error) {
	return h.store.AdminGetService(ctx, slug)
}

func (h *handlers) createMonitor(w http.ResponseWriter, r *http.Request) {
	var body monitorPayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	name := ""
	if body.Name != nil {
		var valid bool
		name, valid = monitorName(*body.Name)
		if !valid {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "monitor name must be at most 80 characters"})
			return
		}
	}
	visibility := ""
	if body.Visibility != nil {
		visibility = clean(sanitize(*body.Visibility))
	}
	interval := 0
	if body.PollIntervalSeconds != nil {
		interval = *body.PollIntervalSeconds
	}
	components := make([]store.MonitorComponentInput, 0, len(body.Components))
	for _, raw := range body.Components {
		components = append(components, raw.input())
	}

	result, err := h.store.CreateMonitorWithResult(r.Context(), h.viewer(r), store.NewMonitor{
		Name:                name,
		Visibility:          visibility,
		PollIntervalSeconds: interval,
		Components:          components,
		CreateAlert:         body.CreateAlert,
		AlertLimit:          h.alertLimit,
	})
	if err != nil {
		h.writeMonitorError(w, r, err)
		return
	}
	created, err := h.monitorService(r.Context(), result.Slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log.Info("monitor created", "slug", result.Slug, "visibility", created.Visibility,
		"alert_created", result.Alert.Created, "alert_reason", result.Alert.Reason, "by", h.user(r).Email)
	writeJSON(w, http.StatusCreated, map[string]any{"service": created, "alert": result.Alert})
}

func monitorPatchFromPayload(body *monitorPayload) (store.MonitorPatch, string) {
	var patch store.MonitorPatch
	if body.Name != nil {
		name, valid := monitorName(*body.Name)
		if !valid {
			return patch, "monitor name must be at most 80 characters"
		}
		patch.Name = &name
	}
	if body.Visibility != nil {
		visibility := clean(sanitize(*body.Visibility))
		patch.Visibility = &visibility
	}
	if body.PollIntervalSeconds != nil {
		patch.PollIntervalSeconds = body.PollIntervalSeconds
	}
	if body.Paused != nil {
		patch.Paused = body.Paused
	}
	return patch, ""
}

func monitorPatchEmpty(patch store.MonitorPatch) bool {
	return patch.Name == nil && patch.Visibility == nil && patch.PollIntervalSeconds == nil &&
		patch.Paused == nil && patch.Active == nil
}

func (h *handlers) updateMonitor(w http.ResponseWriter, r *http.Request) {
	var body monitorPayload
	if !decodeJSONBody(w, r, &body) {
		return
	}
	patch, problem := monitorPatchFromPayload(&body)
	if problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}
	if monitorPatchEmpty(patch) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nothing to update"})
		return
	}

	slug := r.PathValue("slug")
	if err := h.store.UpdateMonitor(r.Context(), h.viewer(r), slug, patch); err != nil {
		h.writeMonitorError(w, r, err)
		return
	}
	updated, err := h.monitorService(r.Context(), slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log.Info("monitor updated", "slug", slug, "by", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]any{"service": updated})
}

func (h *handlers) deleteMonitor(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if err := h.store.DeleteMonitor(r.Context(), h.viewer(r), slug); err != nil {
		h.writeMonitorError(w, r, err)
		return
	}
	h.log.Info("monitor deleted", "slug", slug, "by", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]any{"slug": slug, "outcome": store.DeleteDeactivated})
}

// getMonitorComponent is the page a component row opens: its configuration,
// when it is due next, and the totals of its fetch log.
func (h *handlers) getMonitorComponent(w http.ResponseWriter, r *http.Request) {
	component, err := h.store.MonitorComponent(
		r.Context(), h.viewer(r), r.PathValue("slug"), r.PathValue("sourceId"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "component not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"component": component})
}

func (h *handlers) monitorComponentRuns(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "the limit must be a whole number above zero",
			})
			return
		}
		limit = min(value, 100)
	}

	runs, err := h.store.ComponentPollRuns(
		r.Context(), h.viewer(r), r.PathValue("slug"), r.PathValue("sourceId"), limit)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "component not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *handlers) addMonitorComponent(w http.ResponseWriter, r *http.Request) {
	var body monitorComponentBody
	if !decodeJSONBody(w, r, &body) {
		return
	}
	slug := r.PathValue("slug")
	sourceID, err := h.store.AddMonitorComponent(r.Context(), h.viewer(r), slug, body.input())
	if err != nil {
		h.writeMonitorError(w, r, err)
		return
	}
	updated, err := h.monitorService(r.Context(), slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log.Info("monitor component added", "slug", slug, "component", sourceID, "by", h.user(r).Email)
	writeJSON(w, http.StatusCreated, map[string]any{"sourceId": sourceID, "service": updated})
}

func (h *handlers) updateMonitorComponent(w http.ResponseWriter, r *http.Request) {
	var body monitorComponentBody
	if !decodeJSONBody(w, r, &body) {
		return
	}
	slug := r.PathValue("slug")
	sourceID := r.PathValue("sourceId")
	if err := h.store.UpdateMonitorComponent(r.Context(), h.viewer(r), slug, sourceID, body.input()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "component not found"})
			return
		}
		h.writeMonitorError(w, r, err)
		return
	}
	updated, err := h.monitorService(r.Context(), slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log.Info("monitor component updated", "slug", slug, "component", sourceID, "by", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]any{"sourceId": sourceID, "service": updated})
}

func (h *handlers) deleteMonitorComponent(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sourceID := r.PathValue("sourceId")
	if err := h.store.RemoveMonitorComponent(r.Context(), h.viewer(r), slug, sourceID); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "component not found"})
		case errors.Is(err, store.ErrMonitorNeedsComponent):
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "a monitor needs at least one component",
			})
		default:
			h.writeMonitorError(w, r, err)
		}
		return
	}
	updated, err := h.monitorService(r.Context(), slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log.Info("monitor component removed", "slug", slug, "component", sourceID, "by", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]any{"sourceId": sourceID, "service": updated})
}

// updateMonitorThroughService keeps the existing /services/{slug} pause, resume
// and restore routes working for monitor rows. Only monitor-safe fields are
// read; status-page fields in the same body are ignored.
func (h *handlers) updateMonitorThroughService(
	w http.ResponseWriter, r *http.Request, current *store.AdminService, body *servicePayload, staff bool,
) {
	patch, problem := monitorPatchFromPayload(&monitorPayload{
		Name:       body.Name,
		Visibility: body.Visibility,
		Paused:     body.Paused,
	})
	if problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}
	if staff && body.Active != nil {
		patch.Active = body.Active
	}
	if monitorPatchEmpty(patch) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nothing to update"})
		return
	}
	if err := h.store.UpdateMonitor(r.Context(), h.viewer(r), current.Slug, patch); err != nil {
		h.writeMonitorError(w, r, err)
		return
	}
	updated, err := h.monitorService(r.Context(), current.Slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log.Info("monitor updated", "slug", current.Slug, "by", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]any{"service": updated})
}
