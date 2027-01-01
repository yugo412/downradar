package notify

import (
	"fmt"
	"strings"

	"downradar.info/backend/internal/store"
)

// incidentStatusLabels maps the provider and adapter tokens the site stores to
// the words a person reads, matching the frontend's incident status labels so
// an alert and the page it links to agree.
var incidentStatusLabels = map[string]string{
	"in_progress":   "In progress",
	"inprogress":    "In progress",
	"ongoing":       "Ongoing",
	"investigating": "Investigating",
	"identified":    "Identified",
	"monitoring":    "Monitoring",
	"scheduled":     "Scheduled",
	"resolved":      "Resolved",
	"completed":     "Completed",
	"finished":      "Completed",
	"canceled":      "Canceled",
	"cancelled":     "Canceled",
	"maintenance":   "Maintenance",
	"postmortem":    "Postmortem",
}

func incidentStatusLabel(status string) string {
	raw := strings.TrimSpace(status)
	if raw == "" {
		return ""
	}
	key := strings.ToLower(raw)
	key = strings.ReplaceAll(key, " ", "_")
	key = strings.ReplaceAll(key, "-", "_")
	if known, ok := incidentStatusLabels[key]; ok {
		return known
	}
	words := strings.Join(strings.Fields(strings.ReplaceAll(strings.ReplaceAll(raw, "_", " "), "-", " ")), " ")
	words = strings.ToLower(words)
	if words == "" {
		return ""
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

func incidentImpactLabel(impact string) string {
	raw := strings.TrimSpace(impact)
	if raw == "" {
		return ""
	}
	words := strings.Join(strings.Fields(strings.ReplaceAll(strings.ReplaceAll(raw, "_", " "), "-", " ")), " ")
	words = strings.ToLower(words)
	if words == "" {
		return ""
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

// incidentURL is where an incident message sends the reader: the incident's
// own page when the source gave one, otherwise the vendor's incidents tab.
func (n *Notifier) incidentURL(alert store.PendingAlert) string {
	if alert.Incident != nil && strings.TrimSpace(alert.Incident.URL) != "" {
		return strings.TrimSpace(alert.Incident.URL)
	}
	return n.pageURL(alert.VendorSlug, alert.VendorVisibility) + "?tab=incidents"
}

// incidentSummary is the short meta line an incident carries: status and
// impact when the source gave one.
func incidentSummary(incident *store.AlertIncident) string {
	if incident == nil {
		return ""
	}
	status := incidentStatusLabel(incident.Status)
	impact := incidentImpactLabel(incident.Impact)
	switch {
	case status != "" && impact != "":
		return fmt.Sprintf("%s · Impact: %s", status, impact)
	case status != "":
		return status
	case impact != "":
		return fmt.Sprintf("Impact: %s", impact)
	default:
		return ""
	}
}

// incidentNotificationCopy is the in-site and push title and body for one of
// the incident events.
func incidentNotificationCopy(alert store.PendingAlert) (title, body string) {
	label := vendorLabel(alert.VendorName, alert.VendorRegion)
	inc := alert.Incident
	if inc == nil {
		inc = &store.AlertIncident{}
	}
	status := incidentStatusLabel(inc.Status)
	impact := incidentImpactLabel(inc.Impact)
	incidentTitle := displayIncidentTitle(inc.Title)

	switch alert.EventKind {
	case store.EventIncidentOpened:
		title = fmt.Sprintf("%s opened an incident", label)
		statusWord := status
		if statusWord == "" {
			statusWord = "Reported"
		}
		body = fmt.Sprintf("%s: %s.", statusWord, incidentTitle)
		if impact != "" {
			body += fmt.Sprintf(" Impact: %s.", impact)
		}
	case store.EventIncidentResolved:
		title = fmt.Sprintf("%s resolved an incident", label)
		body = fmt.Sprintf("Resolved: %s.", incidentTitle)
		if impact != "" {
			body += fmt.Sprintf(" Impact was %s.", impact)
		}
	case store.EventIncidentUpdated:
		title = fmt.Sprintf("%s incident update", label)
		body = fmt.Sprintf("%s is now %s.", incidentTitle, status)
		if impact != "" {
			body += fmt.Sprintf(" Impact: %s.", impact)
		}
	default:
		what := label
		if alert.ComponentName != "" {
			what = fmt.Sprintf("%s on %s", alert.ComponentName, label)
		}
		if alert.FromStatus == store.FromFirstCheck {
			title = fmt.Sprintf("First check: %s is %s", what, badgeFor(alert.ToStatus).Label)
			body = fmt.Sprintf("The monitor's first check found it %s.", badgeFor(alert.ToStatus).Label)
			break
		}
		title = fmt.Sprintf("%s is now %s", what, badgeFor(alert.ToStatus).Label)
		body = fmt.Sprintf("The status changed from %s to %s.",
			badgeFor(alert.FromStatus).Label, badgeFor(alert.ToStatus).Label)
	}
	return title, body
}

func displayIncidentTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Incident"
	}
	return title
}

func incidentPushBody(alert store.PendingAlert) string {
	_, body := incidentNotificationCopy(alert)
	return body
}

// emailSubjectFor is the subject line for an incident email.
func incidentEmailSubject(alert store.PendingAlert) string {
	label := vendorLabel(alert.VendorName, alert.VendorRegion)
	inc := alert.Incident
	if inc == nil {
		inc = &store.AlertIncident{}
	}
	title := displayIncidentTitle(inc.Title)
	switch alert.EventKind {
	case store.EventIncidentOpened:
		return fmt.Sprintf("%s opened an incident: %s", label, title)
	case store.EventIncidentResolved:
		return fmt.Sprintf("%s resolved an incident: %s", label, title)
	case store.EventIncidentUpdated:
		status := incidentStatusLabel(inc.Status)
		return fmt.Sprintf("%s incident update: %s is now %s", label, title, status)
	default:
		return label
	}
}

// incidentInlineLine is the compact sentence chat and other short channels use
// for an incident event.
func incidentInlineLine(alert store.PendingAlert) string {
	label := vendorLabel(alert.VendorName, alert.VendorRegion)
	inc := alert.Incident
	if inc == nil {
		inc = &store.AlertIncident{}
	}
	title := displayIncidentTitle(inc.Title)
	status := incidentStatusLabel(inc.Status)
	impact := incidentImpactLabel(inc.Impact)
	switch alert.EventKind {
	case store.EventIncidentOpened:
		line := fmt.Sprintf("%s opened an incident: %s", label, title)
		if status != "" {
			line += " (" + status
			if impact != "" {
				line += ", impact: " + impact
			}
			line += ")"
		}
		return line
	case store.EventIncidentResolved:
		line := fmt.Sprintf("%s resolved an incident: %s", label, title)
		if impact != "" {
			line += fmt.Sprintf(" (impact was %s)", impact)
		}
		return line
	case store.EventIncidentUpdated:
		line := fmt.Sprintf("%s incident update: %s is now %s", label, title, status)
		if impact != "" {
			line += " (impact: " + impact + ")"
		}
		return line
	default:
		return fmt.Sprintf("%s is now %s", label, badgeFor(alert.ToStatus).Label)
	}
}

// statusContextLine is the compact open-incident line attached to a status
// notification when one is open.
func statusContextLine(alert store.PendingAlert) string {
	if alert.EventKind != "" && store.IsIncidentEvent(alert.EventKind) {
		return ""
	}
	if alert.Incident == nil || strings.TrimSpace(alert.Incident.Title) == "" {
		return ""
	}
	meta := incidentSummary(alert.Incident)
	if meta == "" {
		return fmt.Sprintf("Active incident: %s", alert.Incident.Title)
	}
	return fmt.Sprintf("Active incident: %s (%s)", alert.Incident.Title, meta)
}
