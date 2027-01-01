package adapters

// StatusSource says where a service's overall status came from. Component
// distribution is the normal source; vendor is kept only as a fallback when a
// vendor platform reports no components at all.
type StatusSource string

const (
	StatusSourceVendor  StatusSource = "vendor"
	StatusSourceDerived StatusSource = "derived"
)

// DerivedSummary is the status calculated from the component distribution.
type DerivedSummary struct {
	Status   Health
	Affected int
	Total    int
	Rated    int
	Major    int
	Partial  int
	Degraded int
}

// OverallResult is what ApplyReport stores for one service.
type OverallResult struct {
	Status   Health
	Source   StatusSource
	Reported Health
	Derived  Health
}

// derivedOverallKinds are adapters whose Global is calculated from component
// rows rather than published by the vendor as an overall state.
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
// kinds, including test fixtures without a kind, use the legacy reported value.
func OverallSourceOf(kind string) StatusSource {
	if derivedOverallKinds[kind] {
		return StatusSourceDerived
	}
	return StatusSourceVendor
}

// IsKnownOverallKind says whether kind is in either audited classification.
func IsKnownOverallKind(kind string) bool {
	return derivedOverallKinds[kind] || vendorOverallKinds[kind]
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

// DeriveOverall calculates the overall status from the component distribution.
// Maintenance and unknown components are not outages and do not count in the
// rated denominator. A status level needs at least half of the rated components
// at that severity (or worse): major needs half major, partial needs half
// major+partial, degraded needs half affected; otherwise the service reads
// operational. This makes one major component out of eleven operational overall
// while a single-component service follows that component and a wide outage
// stays major. Incident impact is metadata, not an overall-status override.
func DeriveOverall(components []ComponentStatus) DerivedSummary {
	sum := DerivedSummary{Total: len(components)}
	hasMaintenance := false
	hasUnknown := false
	for _, c := range components {
		switch c.Status {
		case HealthOK:
			sum.Rated++
		case HealthDegraded:
			sum.Rated++
			sum.Affected++
			sum.Degraded++
		case HealthPartial:
			sum.Rated++
			sum.Affected++
			sum.Partial++
		case HealthMajor:
			sum.Rated++
			sum.Affected++
			sum.Major++
		case HealthMaintenance:
			hasMaintenance = true
		default:
			hasUnknown = true
		}
	}

	switch {
	case sum.Rated == 0:
		switch {
		case hasMaintenance:
			sum.Status = HealthMaintenance
		case hasUnknown:
			sum.Status = HealthUnknown
		default:
			sum.Status = HealthUnknown
		}
	case sum.Major*2 >= sum.Rated:
		sum.Status = HealthMajor
	case (sum.Major+sum.Partial)*2 >= sum.Rated:
		sum.Status = HealthPartial
	case sum.Affected*2 >= sum.Rated:
		sum.Status = HealthDegraded
	default:
		sum.Status = HealthOK
	}
	return sum
}

// EvaluateOverall returns the stored overall status for a report. Known
// adapter kinds use the component majority rule; the vendor overall is kept as
// Reported metadata instead of overriding the component result. When a known
// vendor adapter reports no components at all its reported status is the only
// evidence and is used as a fallback. Unknown kinds keep the legacy reported
// value so fixtures without a kind stay stable.
func EvaluateOverall(kind string, reported Health, components []ComponentStatus) OverallResult {
	derived := DeriveOverall(components).Status
	if kind == "" || !IsKnownOverallKind(kind) {
		if reported != "" {
			return OverallResult{Status: reported, Source: StatusSourceVendor, Reported: reported, Derived: derived}
		}
		return OverallResult{Status: derived, Source: StatusSourceDerived, Derived: derived}
	}

	vendorReported := OverallSourceOf(kind) == StatusSourceVendor
	reportedStatus := Health("")
	if vendorReported && reported != "" && reported != HealthUnknown {
		reportedStatus = reported
	}
	if len(components) == 0 && vendorReported && reported != "" && reported != HealthUnknown {
		return OverallResult{
			Status: reported, Source: StatusSourceVendor,
			Reported: reported, Derived: reported,
		}
	}
	return OverallResult{
		Status: derived, Source: StatusSourceDerived,
		Reported: reportedStatus, Derived: derived,
	}
}
