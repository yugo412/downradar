package adapters

import "strings"

// StatusSource says where a service's overall status came from. A vendor
// reports an overall state of its own on some platforms; on others the adapter
// calculates one from the component rows.
type StatusSource string

const (
	StatusSourceVendor  StatusSource = "vendor"
	StatusSourceDerived StatusSource = "derived"
)

// DerivedSummary is the status calculated from component rows and open
// incidents, independent of any overall status the vendor publishes.
type DerivedSummary struct {
	Status   Health
	Affected int
	Total    int
	Rated    int
	Major    int
	Partial  int
	Degraded int
}

// derivedOverallKinds are adapters whose overall status is calculated from
// component rows (and not from an overall state published by the vendor).
var derivedOverallKinds = map[string]bool{
	"adobe":            true,
	"alibaba":          true,
	"apple":            true,
	"auth0":            true,
	"aws":              true,
	"azure":            true,
	"contabo":          true,
	"coros":            true,
	"cronjob":          true,
	"datadog":          true,
	"exoscale":         true,
	"flashduty":        true,
	"garmin":           true,
	"google":           true,
	"google-ai-studio": true,
	"heroku":           true,
	"hetzner":          true,
	"huawei":           true,
	"ibm":              true,
	"indodax":          true,
	"lark":             true,
	"meta":             true,
	"microsoft":        true,
	"midtrans":         true,
	"naver-cloud":      true,
	"oracle":           true,
	"pagerduty":        true,
	"paypal":           true,
	"playstation":      true,
	"railway":          true,
	"salesforce":       true,
	"sap":              true,
	"statusiq":         true,
	"tencent":          true,
	"twogis":           true,
	"uptimekuma":       true,
	"uptimerobot":      true,
	"vmware-cloud":     true,
	"xbox":             true,
}

// vendorOverallKinds are adapters that read an overall state the vendor
// publishes, even when they fall back to components if that state is missing
// or uses a vocabulary the adapter does not know.
var vendorOverallKinds = map[string]bool{
	"aclclouds":       true,
	"betterstack":     true,
	"biznetgio":       true,
	"cstate":          true,
	"emailvalidation": true,
	"hund":            true,
	"instatus":        true,
	"kenari":          true,
	"kunavo":          true,
	"opencode":        true,
	"ping":            true,
	"shinory":         true,
	"slack":           true,
	"solarwinds":      true,
	"sorryapp":        true,
	"statuscake":      true,
	"statusio":        true,
	"statuspage":      true,
	"vocalstack":      true,
	"vpsdime":         true,
	"vultr":           true,
	"wp-engine":       true,
	"xai":             true,
}

// OverallSourceOf returns the audited source for an adapter kind. Unknown
// kinds, including test fixtures without a kind, keep the reported value.
func OverallSourceOf(kind string) StatusSource {
	if derivedOverallKinds[kind] {
		return StatusSourceDerived
	}
	return StatusSourceVendor
}

// OverallKinds returns the classified kinds, for the audit test and staff
// diagnostics.
func OverallKinds() (derived, vendor map[string]bool) {
	derived = make(map[string]bool, len(derivedOverallKinds))
	for kind := range derivedOverallKinds {
		derived[kind] = true
	}
	vendor = make(map[string]bool, len(vendorOverallKinds))
	for kind := range vendorOverallKinds {
		vendor[kind] = true
	}
	return derived, vendor
}

// DeriveOverall calculates the proportional status from component rows and
// active incidents. Maintenance and unknown components are not outages and do
// not dilute the rated share. A service with one rated component takes its
// status; a service needs at least 25% of each rated component to be major
// before it reads major. A single minority major component is capped at partial.
func DeriveOverall(components []ComponentStatus, incidents []Incident) DerivedSummary {
	sum := DerivedSummary{Total: len(components)}
	hasMaintenance := false
	var single Health
	for _, c := range components {
		switch c.Status {
		case HealthOK:
			sum.Rated++
			single = c.Status
		case HealthDegraded:
			sum.Rated++
			sum.Affected++
			sum.Degraded++
			single = c.Status
		case HealthPartial:
			sum.Rated++
			sum.Affected++
			sum.Partial++
			single = c.Status
		case HealthMajor:
			sum.Rated++
			sum.Affected++
			sum.Major++
			single = c.Status
		case HealthMaintenance:
			hasMaintenance = true
		}
	}

	switch {
	case sum.Rated == 0:
		if hasMaintenance {
			sum.Status = HealthMaintenance
		} else {
			sum.Status = HealthUnknown
		}
	case sum.Rated == 1:
		sum.Status = single
	case sum.Major > 0 && sum.Major*4 >= sum.Rated:
		sum.Status = HealthMajor
	case sum.Major > 0 || sum.Partial > 0:
		sum.Status = HealthPartial
	case sum.Degraded > 0:
		sum.Status = HealthDegraded
	default:
		sum.Status = HealthOK
	}

	if incident := activeIncidentHealth(incidents); incident.Severity() > sum.Status.Severity() {
		sum.Status = incident
	}
	return sum
}

// EvaluateOverall picks the status to store for an adapter report. A vendor
// reported overall stays the displayed status unless an include filter scopes
// the service to a subset of the page. Derived adapters use the proportional
// status; if a derived adapter sent no component or incident evidence at all,
// its reported value is kept rather than turning the service unknown.
func EvaluateOverall(kind string, includeFiltered bool, reported Health, components []ComponentStatus, incidents []Incident) (status Health, source StatusSource, derived Health) {
	summary := DeriveOverall(components, incidents)
	derived = summary.Status
	source = OverallSourceOf(kind)
	if includeFiltered {
		source = StatusSourceDerived
	}
	if source == StatusSourceDerived {
		if derived == HealthUnknown && len(components) == 0 && len(incidents) == 0 && reported != "" && reported != HealthUnknown {
			return reported, source, reported
		}
		return derived, source, derived
	}
	if reported == "" {
		return derived, StatusSourceDerived, derived
	}
	return reported, StatusSourceVendor, derived
}

func activeIncidentHealth(incidents []Incident) Health {
	worst := HealthOK
	for _, inc := range incidents {
		if !incidentOpen(inc) {
			continue
		}
		health := incidentHealth(inc.Impact)
		if health.Severity() > worst.Severity() {
			worst = health
		}
	}
	return worst
}

func incidentOpen(inc Incident) bool {
	if inc.ResolvedAt != nil {
		return false
	}
	switch normalizeStatusWord(inc.Status) {
	case "resolved", "completed", "finished", "canceled", "cancelled", "postmortem", "closed", "done", "fixed":
		return false
	}
	return true
}

func incidentHealth(impact string) Health {
	switch normalizeStatusWord(impact) {
	case "critical", "major", "major_outage", "outage", "service_disruption", "security_issue", "down":
		return HealthMajor
	case "partial", "partial_outage", "partial_service_disruption":
		return HealthPartial
	case "minor", "degraded", "degraded_performance", "degradedperformance":
		return HealthDegraded
	default:
		return HealthOK
	}
}

func normalizeStatusWord(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.ReplaceAll(value, " ", "_")
	value = strings.ReplaceAll(value, "-", "_")
	return value
}
