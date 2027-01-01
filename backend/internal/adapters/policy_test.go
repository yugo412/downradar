package adapters

import (
	"testing"
	"time"
)

func comp(name string, status Health) ComponentStatus {
	return ComponentStatus{SourceID: name, Name: name, Status: status}
}

func TestDeriveOverallProportionalMajor(t *testing.T) {
	cases := []struct {
		name       string
		components []ComponentStatus
		incidents  []Incident
		want       Health
	}{
		{
			name:       "single major component stays major",
			components: []ComponentStatus{comp("only", HealthMajor)},
			want:       HealthMajor,
		},
		{
			name:       "single ok component stays ok",
			components: []ComponentStatus{comp("only", HealthOK)},
			want:       HealthOK,
		},
		{
			name: "one major of four rated is major at threshold",
			components: []ComponentStatus{
				comp("a", HealthMajor), comp("b", HealthOK), comp("c", HealthOK), comp("d", HealthOK),
			},
			want: HealthMajor,
		},
		{
			name: "one major of five rated is capped at partial",
			components: []ComponentStatus{
				comp("a", HealthMajor), comp("b", HealthOK), comp("c", HealthOK), comp("d", HealthOK), comp("e", HealthOK),
			},
			want: HealthPartial,
		},
		{
			name:       "one minority component out of 67 is partial",
			components: append([]ComponentStatus{comp("a", HealthMajor)}, manyOK(66)...),
			want:       HealthPartial,
		},
		{
			name:       "wide outage stays major",
			components: append(manyMajor(24), manyOK(24)...),
			want:       HealthMajor,
		},
		{
			name: "maintenance and unknown do not count as outages",
			components: []ComponentStatus{
				comp("a", HealthDegraded), comp("b", HealthMaintenance), comp("c", HealthMaintenance), comp("d", HealthUnknown),
			},
			want: HealthDegraded,
		},
		{
			name: "all maintenance is maintenance",
			components: []ComponentStatus{
				comp("a", HealthMaintenance), comp("b", HealthMaintenance),
			},
			want: HealthMaintenance,
		},
		{
			name: "all unknown is unknown",
			components: []ComponentStatus{
				comp("a", HealthUnknown), comp("b", HealthUnknown),
			},
			want: HealthUnknown,
		},
		{
			name: "resolved major incident is ignored",
			components: []ComponentStatus{
				comp("a", HealthOK), comp("b", HealthOK), comp("c", HealthOK), comp("d", HealthOK),
			},
			incidents: []Incident{{
				SourceID: "old", Status: "resolved", Impact: "major",
				ResolvedAt: ptrTime(),
			}},
			want: HealthOK,
		},
		{
			name: "active major incident keeps a minority outage major",
			components: []ComponentStatus{
				comp("a", HealthMajor), comp("b", HealthOK), comp("c", HealthOK), comp("d", HealthOK), comp("e", HealthOK),
			},
			incidents: []Incident{{SourceID: "open", Status: "investigating", Impact: "major"}},
			want:      HealthMajor,
		},
		{
			name: "active minor incident sets a degraded floor",
			components: []ComponentStatus{
				comp("a", HealthOK), comp("b", HealthOK), comp("c", HealthOK), comp("d", HealthOK),
			},
			incidents: []Incident{{SourceID: "open", Status: "monitoring", Impact: "minor"}},
			want:      HealthDegraded,
		},
		{
			name: "scheduled maintenance incident does not raise status",
			components: []ComponentStatus{
				comp("a", HealthOK), comp("b", HealthOK),
			},
			incidents: []Incident{{SourceID: "maint", Status: "scheduled", Impact: "maintenance"}},
			want:      HealthOK,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveOverall(tc.components, tc.incidents).Status; got != tc.want {
				t.Errorf("DeriveOverall = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEvaluateOverallSources(t *testing.T) {
	drbComponents := append([]ComponentStatus{
		{SourceID: "customer", Name: "Customer App", Group: "Washify", Status: HealthMajor},
		{SourceID: "owner", Name: "Owner App", Group: "Washify", Status: HealthMajor},
	}, manyOK(13)...)

	status, source, derived := EvaluateOverall("statusio", false, HealthMajor, drbComponents, nil)
	if status != HealthMajor || source != StatusSourceVendor || derived != HealthPartial {
		t.Errorf("statusio vendor major = (%q, %q, %q), want (major, vendor, partial)", status, source, derived)
	}

	status, source, derived = EvaluateOverall("statusiq", false, HealthPartial, drbComponents, nil)
	if status != HealthPartial || source != StatusSourceDerived || derived != HealthPartial {
		t.Errorf("statusiq derived minority = (%q, %q, %q), want (partial, derived, partial)", status, source, derived)
	}

	status, source, derived = EvaluateOverall("statuspage", true, HealthMajor,
		[]ComponentStatus{comp("watched", HealthOK)}, nil)
	if status != HealthOK || source != StatusSourceDerived || derived != HealthOK {
		t.Errorf("include-filtered vendor row = (%q, %q, %q), want (ok, derived, ok)", status, source, derived)
	}

	status, source, derived = EvaluateOverall("aws", false, HealthMajor, manyOK(3), nil)
	if status != HealthOK || source != StatusSourceDerived || derived != HealthOK {
		t.Errorf("derived adapter with no affected components = (%q, %q, %q), want (ok, derived, ok)", status, source, derived)
	}
}

func ptrTime() *time.Time {
	at := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	return &at
}

func manyOK(n int) []ComponentStatus {
	out := make([]ComponentStatus, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, ComponentStatus{SourceID: "ok", Name: "OK", Status: HealthOK})
	}
	return out
}

func manyMajor(n int) []ComponentStatus {
	out := make([]ComponentStatus, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, ComponentStatus{SourceID: "major", Name: "Major", Status: HealthMajor})
	}
	return out
}
