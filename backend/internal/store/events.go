package store

import (
	"errors"
	"fmt"
	"strings"
)

// The kinds of event an alert subscription can choose. Status is the original
// behaviour; the incident kinds are the additions. Incident updates are opt-in
// beta and off by default for new alerts.
const (
	EventStatus           = "status"
	EventIncidentOpened   = "incident_opened"
	EventIncidentResolved = "incident_resolved"
	EventIncidentUpdated  = "incident_updated"
)

// DefaultAlertEvents is what a brand new subscription gets when the caller does
// not choose: status changes, incident opened and incident resolved. Incident
// updates stay off because they are opt-in beta.
var DefaultAlertEvents = []string{EventStatus, EventIncidentOpened, EventIncidentResolved}

// StatusOnlyEvents is the selection an existing subscription keeps after the
// migration that introduced event selection.
var StatusOnlyEvents = []string{EventStatus}

// ErrNoAlertEvents is what a save with an empty event selection is refused with.
var ErrNoAlertEvents = errors.New("at least one event must be chosen")

// ErrInvalidAlertEvent is what a save naming an unknown event is refused with.
var ErrInvalidAlertEvent = errors.New("event kinds must be status, incident_opened, incident_resolved or incident_updated")

// alertEventOrder is the canonical order events are stored and shown in.
var alertEventOrder = []string{EventStatus, EventIncidentOpened, EventIncidentResolved, EventIncidentUpdated}

// AlertEventValid reports whether an event kind is one an alert may choose.
func AlertEventValid(kind string) bool {
	switch kind {
	case EventStatus, EventIncidentOpened, EventIncidentResolved, EventIncidentUpdated:
		return true
	default:
		return false
	}
}

// NormalizeAlertEvents validates a selection and returns it in canonical order
// without duplicates. An empty selection is rejected rather than read as the
// default, because the caller explicitly asked for nothing.
func NormalizeAlertEvents(events []string) ([]string, error) {
	if len(events) == 0 {
		return nil, ErrNoAlertEvents
	}
	seen := map[string]bool{}
	for _, raw := range events {
		kind := strings.ToLower(strings.TrimSpace(raw))
		if !AlertEventValid(kind) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidAlertEvent, raw)
		}
		seen[kind] = true
	}
	if len(seen) == 0 {
		return nil, ErrNoAlertEvents
	}
	out := make([]string, 0, len(seen))
	for _, kind := range alertEventOrder {
		if seen[kind] {
			out = append(out, kind)
		}
	}
	return out, nil
}

// HasAlertEvent reports whether a stored selection includes one event kind.
func HasAlertEvent(events []string, kind string) bool {
	for _, event := range events {
		if event == kind {
			return true
		}
	}
	return false
}

// IncidentEventsSelected reports whether a selection asks for any incident
// event, which is what the capability check and the component-scope note need.
func IncidentEventsSelected(events []string) bool {
	return HasAlertEvent(events, EventIncidentOpened) ||
		HasAlertEvent(events, EventIncidentResolved) ||
		HasAlertEvent(events, EventIncidentUpdated)
}

// IsIncidentEvent reports whether a delivery kind is an incident event rather
// than a status change.
func IsIncidentEvent(kind string) bool {
	return kind == EventIncidentOpened || kind == EventIncidentResolved || kind == EventIncidentUpdated
}
