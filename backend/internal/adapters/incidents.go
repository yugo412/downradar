package adapters

// IncidentCapable is an optional adapter capability. An adapter that reports
// incidents in its Report implements it; one that has no incident history does
// not, so the alert UI can offer incident events only where the source can
// actually emit them.
type IncidentCapable interface {
	SupportsIncidents() bool
}

// incidentKinds is the set of registered adapters that emit incidents. It is
// capability metadata rather than a guess from past incident rows: a status
// page with no incident history still cannot notify about one, and a newly
// added source on an incident-capable adapter can.
var incidentKinds = map[string]bool{
	"adobe":           true,
	"alibaba":         true,
	"auth0":           true,
	"aws":             true,
	"azure":           true,
	"betterstack":     true,
	"biznetgio":       true,
	"contabo":         true,
	"cstate":          true,
	"datadog":         true,
	"emailvalidation": true,
	"exoscale":        true,
	"flashduty":       true,
	"google":          true,
	"heroku":          true,
	"hetzner":         true,
	"huawei":          true,
	"hund":            true,
	"ibm":             true,
	"instatus":        true,
	"meta":            true,
	"naver-cloud":     true,
	"opencode":        true,
	"oracle":          true,
	"pagerduty":       true,
	"paypal":          true,
	"railway":         true,
	"salesforce":      true,
	"sap":             true,
	"shinory":         true,
	"slack":           true,
	"solarwinds":      true,
	"sorryapp":        true,
	"statusiq":        true,
	"statusio":        true,
	"statuspage":      true,
	"tencent":         true,
	"uptimekuma":      true,
	"vmware-cloud":    true,
	"vocalstack":      true,
	"vpsdime":         true,
	"vultr":           true,
	"wp-engine":       true,
	"xai":             true,
}

// SupportsIncidents reports whether the adapter of the given kind can emit
// incidents. A registered adapter may also declare its capability through the
// optional IncidentCapable interface.
func SupportsIncidents(kind string) bool {
	mu.RLock()
	adapter, ok := registry[kind]
	mu.RUnlock()
	if ok {
		if capable, ok := adapter.(IncidentCapable); ok {
			return capable.SupportsIncidents()
		}
	}
	return incidentKinds[kind]
}

// IncidentKinds returns a copy of the adapter kinds known to emit incidents,
// which tests and staff views can read.
func IncidentKinds() map[string]bool {
	out := make(map[string]bool, len(incidentKinds))
	for kind := range incidentKinds {
		out[kind] = true
	}
	return out
}
