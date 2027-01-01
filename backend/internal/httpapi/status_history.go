package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/store"
)

// statusHistory serves the time-weighted daily status bars for a service and
// its visible components. days defaults to 30 and is capped at 60; end moves
// the UTC-day window back for the past-date view.
func (h *handlers) statusHistory(w http.ResponseWriter, r *http.Request) {
	days := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "days must be a whole number"})
			return
		}
		if value < 1 {
			value = 1
		}
		if value > 60 {
			value = 60
		}
		days = value
	}

	end := strings.TrimSpace(r.URL.Query().Get("end"))
	if end != "" {
		if _, err := time.Parse("2006-01-02", end); err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the end date must be in YYYY-MM-DD format"})
			return
		}
	}

	sourceIDs, filtered := requestedSourceIDs(r)

	viewer := store.Public()
	if user, err := h.authenticate(r); err == nil {
		viewer = store.Viewer{UserID: user.ID, IsStaff: auth.CanManageServices(user.Role)}
	}

	var history *store.StatusHistory
	var err error
	if filtered {
		history, err = h.store.StatusHistoryFiltered(r.Context(), r.PathValue("slug"), viewer, days, end, sourceIDs)
	} else {
		history, err = h.store.StatusHistory(r.Context(), r.PathValue("slug"), viewer, days, end)
	}
	if errors.Is(err, store.ErrNotFound) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Service not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if history.Public && viewer.UserID == 0 && !viewer.IsStaff {
		w.Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	writeJSON(w, http.StatusOK, history)
}

// requestedSourceIDs reads the optional batch filter. Both sourceIds and the
// snake_case spelling are accepted, repeated params and comma-separated values
// are joined, and an empty value still counts as a filter so the service card
// can ask for the service series without any component bars.
func requestedSourceIDs(r *http.Request) ([]string, bool) {
	query := r.URL.Query()
	var values []string
	found := false
	for _, key := range []string{"sourceIds", "source_ids"} {
		if raw, ok := query[key]; ok {
			found = true
			values = append(values, raw...)
		}
	}
	if !found {
		return nil, false
	}
	seen := map[string]bool{}
	ids := make([]string, 0)
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			id := strings.TrimSpace(part)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, true
}
