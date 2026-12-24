package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

// componentHiddenRequest names one component and whether the public page should
// show it. The id is the source's own id, which is what the page already holds.
type componentHiddenRequest struct {
	SourceID string `json:"sourceId"`
	Hidden   bool   `json:"hidden"`
}

// listComponents returns every component of a service for staff, hidden ones
// included, so the vendor page can offer to show one again.
func (h *handlers) listComponents(w http.ResponseWriter, r *http.Request) {
	components, err := h.store.ServiceComponents(r.Context(), r.PathValue("slug"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Service not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"components": components})
}

// setComponentHidden takes one component off the public vendor page, or puts it
// back. The component keeps being polled and keeps its state either way.
func (h *handlers) setComponentHidden(w http.ResponseWriter, r *http.Request) {
	var body componentHiddenRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}

	sourceID := strings.TrimSpace(body.SourceID)
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a component id is required"})
		return
	}

	slug := r.PathValue("slug")
	if err := h.store.SetComponentHidden(r.Context(), slug, sourceID, body.Hidden); errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Component not found"})
		return
	} else if err != nil {
		h.fail(w, r, err)
		return
	}

	h.log.Info("component visibility changed", "vendor", slug, "component", sourceID,
		"hidden", body.Hidden, "user", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]any{"sourceId": sourceID, "hidden": body.Hidden})
}

// componentHistoryDays is the window a component's bar covers: two months,
// which is about as far back as the recorded history reaches.
const componentHistoryDays = 60

// componentHistory serves the daily status bar for one component. It is read
// when a component row is opened, so a vendor with hundreds of components does
// not carry every bar with the vendor response itself. end (YYYY-MM-DD) moves
// the sixty-day window to end on a past date in the reader's zone.
func (h *handlers) componentHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	sourceID := strings.TrimSpace(r.URL.Query().Get("sourceId"))
	if sourceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a component id is required"})
		return
	}

	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The offset must be a whole number of minutes"})
			return
		}
		offset = value
	}

	end := strings.TrimSpace(r.URL.Query().Get("end"))
	if end != "" {
		if _, err := time.Parse("2006-01-02", end); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the end date must be in YYYY-MM-DD format"})
			return
		}
	}

	// A signed in owner or staff member can read the history of a private
	// service from the same route the public page uses.
	viewer := store.Public()
	if user, err := h.authenticate(r); err == nil {
		viewer = store.Viewer{UserID: user.ID, IsStaff: auth.CanManageServices(user.Role)}
	}

	history, err := h.store.ComponentHistory(
		r.Context(), r.PathValue("slug"), sourceID, viewer, componentHistoryDays, offset, end)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Component not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, history)
}

// componentHistories serves the daily bars for every component the page shows,
// in one answer, so the detail page can draw a bar beside each row without a
// request per row. offset and end work as on the single component route.
func (h *handlers) componentHistories(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The offset must be a whole number of minutes"})
			return
		}
		offset = value
	}

	end := strings.TrimSpace(r.URL.Query().Get("end"))
	if end != "" {
		if _, err := time.Parse("2006-01-02", end); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the end date must be in YYYY-MM-DD format"})
			return
		}
	}

	// A signed in owner or staff member can read the history of a private
	// service from the same route the public page uses.
	viewer := store.Public()
	if user, err := h.authenticate(r); err == nil {
		viewer = store.Viewer{UserID: user.ID, IsStaff: auth.CanManageServices(user.Role)}
	}

	histories, err := h.store.ComponentHistories(
		r.Context(), r.PathValue("slug"), viewer, componentHistoryDays, offset, end)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Service not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"histories": histories})
}

// componentStatuses serves the component list with statuses as they were on a
// past date: the worst state each component held that day in the reader's zone,
// reconstructed from status_events. Visibility matches the vendor page, hidden
// components included only for staff.
func (h *handlers) componentStatuses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	date := strings.TrimSpace(r.URL.Query().Get("date"))
	if date == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a date is required"})
		return
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the date must be in YYYY-MM-DD format"})
		return
	}

	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The offset must be a whole number of minutes"})
			return
		}
		offset = value
	}

	viewer := store.Public()
	if user, err := h.authenticate(r); err == nil {
		viewer = store.Viewer{UserID: user.ID, IsStaff: auth.CanManageServices(user.Role)}
	}

	statuses, err := h.store.ComponentStatusesOn(r.Context(), r.PathValue("slug"), date, offset, viewer)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Service not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, statuses)
}
