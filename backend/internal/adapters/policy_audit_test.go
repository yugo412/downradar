package adapters_test

import (
	"testing"

	"downradar.info/backend/internal/adapters"
	_ "downradar.info/backend/internal/adapters/all"
)

func TestEveryRegisteredAdapterHasAnOverallClassification(t *testing.T) {
	derived, vendor := adapters.OverallKinds()
	kinds := adapters.Kinds()
	if len(kinds) == 0 {
		t.Fatal("no adapters registered")
	}
	for _, kind := range kinds {
		if derived[kind] == vendor[kind] {
			t.Errorf("adapter %q must be classified as exactly one of derived or vendor", kind)
		}
	}
	for kind := range derived {
		if vendor[kind] {
			t.Errorf("adapter %q is classified as both derived and vendor", kind)
		}
	}
}
