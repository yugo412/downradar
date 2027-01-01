package adapters

import "testing"

func comp(name string, status Health) ComponentStatus {
	return ComponentStatus{SourceID: name, Name: name, Status: status}
}

func TestDeriveOverallComponentMajority(t *testing.T) {
	cases := []struct {
		name       string
		components []ComponentStatus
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
			name:       "one major out of eleven is operational",
			components: append([]ComponentStatus{comp("educate", HealthMajor)}, manyOK(10)...),
			want:       HealthOK,
		},
		{
			name:       "two major out of fifteen is operational",
			components: append([]ComponentStatus{comp("a", HealthMajor), comp("b", HealthMajor)}, manyOK(13)...),
			want:       HealthOK,
		},
		{
			name: "one major out of four is operational",
			components: []ComponentStatus{
				comp("a", HealthMajor), comp("b", HealthOK), comp("c", HealthOK), comp("d", HealthOK),
			},
			want: HealthOK,
		},
		{
			name: "one major and one ok is major at half threshold",
			components: []ComponentStatus{
				comp("a", HealthMajor), comp("b", HealthOK),
			},
			want: HealthMajor,
		},
		{
			name:       "wide outage stays major",
			components: append(manyMajor(24), manyOK(24)...),
			want:       HealthMajor,
		},
		{
			name:       "one partial out of ten is operational",
			components: append([]ComponentStatus{comp("a", HealthPartial)}, manyOK(9)...),
			want:       HealthOK,
		},
		{
			name:       "six partial out of ten is partial",
			components: append(manyPartial(6), manyOK(4)...),
			want:       HealthPartial,
		},
		{
			name:       "five degraded out of nine is degraded",
			components: append(manyDegraded(5), manyOK(4)...),
			want:       HealthDegraded,
		},
		{
			name: "one major and five degraded out of eleven is degraded",
			components: append([]ComponentStatus{comp("major", HealthMajor)},
				append(manyDegraded(5), manyOK(5)...)...),
			want: HealthDegraded,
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
			name: "no components is unknown",
			want: HealthUnknown,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveOverall(tc.components).Status; got != tc.want {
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

	got := EvaluateOverall("statusio", HealthMajor, drbComponents)
	if got.Status != HealthOK || got.Source != StatusSourceDerived || got.Reported != HealthMajor || got.Derived != HealthOK {
		t.Errorf("statusio vendor minority = %+v, want ok/derived with reported major", got)
	}

	eido := append([]ComponentStatus{comp("educate", HealthMajor)}, manyOK(10)...)
	got = EvaluateOverall("instatus", HealthMajor, eido)
	if got.Status != HealthOK || got.Source != StatusSourceDerived || got.Reported != HealthMajor || got.Derived != HealthOK {
		t.Errorf("instatus eido = %+v, want ok/derived with reported major", got)
	}

	got = EvaluateOverall("statusiq", HealthMajor, drbComponents)
	if got.Status != HealthOK || got.Source != StatusSourceDerived || got.Reported != "" || got.Derived != HealthOK {
		t.Errorf("statusiq minority = %+v, want ok/derived without reported", got)
	}

	got = EvaluateOverall("statuspage", HealthMajor, []ComponentStatus{comp("watched", HealthOK)})
	if got.Status != HealthOK || got.Source != StatusSourceDerived || got.Reported != HealthMajor || got.Derived != HealthOK {
		t.Errorf("statuspage watched = %+v, want ok/derived with reported major", got)
	}

	got = EvaluateOverall("aws", HealthMajor, manyOK(3))
	if got.Status != HealthOK || got.Source != StatusSourceDerived || got.Reported != "" || got.Derived != HealthOK {
		t.Errorf("aws with no affected components = %+v, want ok/derived", got)
	}

	got = EvaluateOverall("statusio", HealthMajor, nil)
	if got.Status != HealthMajor || got.Source != StatusSourceVendor || got.Reported != HealthMajor || got.Derived != HealthMajor {
		t.Errorf("vendor with no components = %+v, want vendor fallback major", got)
	}

	got = EvaluateOverall("", HealthMajor, []ComponentStatus{comp("web", HealthOK)})
	if got.Status != HealthMajor || got.Source != StatusSourceVendor || got.Reported != HealthMajor || got.Derived != HealthOK {
		t.Errorf("legacy fixture without kind = %+v, want legacy major", got)
	}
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

func manyPartial(n int) []ComponentStatus {
	out := make([]ComponentStatus, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, ComponentStatus{SourceID: "partial", Name: "Partial", Status: HealthPartial})
	}
	return out
}

func manyDegraded(n int) []ComponentStatus {
	out := make([]ComponentStatus, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, ComponentStatus{SourceID: "degraded", Name: "Degraded", Status: HealthDegraded})
	}
	return out
}
