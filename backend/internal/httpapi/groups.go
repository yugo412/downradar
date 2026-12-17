package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"downradar.info/backend/internal/catalog"
	"downradar.info/backend/internal/store"
)

type groupPayload struct {
	Name    *string `json:"name"`
	URL     *string `json:"url"`
	LogoURL *string `json:"logoUrl"`
}

func decodeGroupPayload(w http.ResponseWriter, r *http.Request) (*groupPayload, bool) {
	var body groupPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return nil, false
	}
	return &body, true
}

// validateGroup checks what a group is made of: a name, and optionally a page
// and a logo to point at. The name is what the edit form autocompletes on.
func (h *handlers) validateGroup(name, pageURL, logoURL string) string {
	if n := utf8.RuneCountInString(name); n < 2 || n > 80 {
		return "group name must be between 2 and 80 characters"
	}
	if pageURL != "" {
		if err := catalog.ValidateURL(pageURL); err != nil {
			return "group url " + err.Error()
		}
	}
	if logoURL != "" {
		if err := catalog.ValidateURL(logoURL); err != nil {
			return "group logo url " + err.Error()
		}
	}
	return ""
}

func (h *handlers) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := h.store.ListGroups(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if groups == nil {
		groups = []store.Group{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

// getGroup is the public page a service links to. It answers with the group and
// the services in it that are on the site.
func (h *handlers) getGroup(w http.ResponseWriter, r *http.Request) {
	// The rows carry the state of the services, so the answer is never stored.
	w.Header().Set("Cache-Control", "no-store")

	group, err := h.store.GetGroup(r.Context(), r.PathValue("slug"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": group})
}

func (h *handlers) createGroup(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeGroupPayload(w, r)
	if !ok {
		return
	}

	name := clean(sanitize(stringValue(body.Name)))
	pageURL := clean(sanitize(stringValue(body.URL)))
	logoURL := clean(sanitize(stringValue(body.LogoURL)))
	if problem := h.validateGroup(name, pageURL, logoURL); problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}

	slug, err := h.store.CreateGroup(r.Context(), store.NewGroup{
		Name: name, URL: pageURL, LogoURL: logoURL,
	})
	switch {
	case errors.Is(err, store.ErrGroupNameTaken):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "a group with that name already exists",
		})
		return
	case err != nil:
		h.fail(w, r, err)
		return
	}

	h.log.Info("group created", "slug", slug, "by", h.user(r).Email)
	writeJSON(w, http.StatusCreated, map[string]string{"slug": slug})
}

func (h *handlers) updateGroup(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")

	current, err := h.store.GetGroup(r.Context(), slug)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}

	body, ok := decodeGroupPayload(w, r)
	if !ok {
		return
	}
	if body.Name == nil && body.URL == nil && body.LogoURL == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing to update"})
		return
	}

	name := current.Name
	pageURL := current.URL
	logoURL := current.LogoURL
	patch := store.GroupPatch{}
	if body.Name != nil {
		name = clean(sanitize(*body.Name))
		patch.Name = &name
	}
	if body.URL != nil {
		pageURL = clean(sanitize(*body.URL))
		patch.URL = &pageURL
	}
	if body.LogoURL != nil {
		logoURL = clean(sanitize(*body.LogoURL))
		patch.LogoURL = &logoURL
	}
	if problem := h.validateGroup(name, pageURL, logoURL); problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}

	err = h.store.UpdateGroup(r.Context(), slug, patch)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	case errors.Is(err, store.ErrGroupNameTaken):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "a group with that name already exists",
		})
		return
	case err != nil:
		h.fail(w, r, err)
		return
	}

	updated, err := h.store.GetGroup(r.Context(), slug)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.log.Info("group updated", "slug", slug, "by", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]any{"group": updated})
}

func (h *handlers) deleteGroup(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")

	if err := h.store.DeleteGroup(r.Context(), slug); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
			return
		}
		h.fail(w, r, err)
		return
	}

	h.log.Info("group deleted", "slug", slug, "by", h.user(r).Email)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// parseGroupID reads the field the group picker sends. JSON null is a real
// answer: it takes the service out of its group. An absent field leaves the
// group alone, which is why a raw message is decoded instead of a pointer.
func parseGroupID(raw json.RawMessage) (id *int64, set bool, err error) {
	if raw == nil {
		return nil, false, nil
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, true, nil
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil || n <= 0 {
		return nil, true, errors.New("group is invalid")
	}
	return &n, true, nil
}
