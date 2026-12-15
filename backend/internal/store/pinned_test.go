package store

import (
	"context"
	"testing"

	"downradar.info/backend/internal/adapters"
)

// A pin goes away by itself when a service moves into ok: that is the recovery
// the highlight was waiting for.
func TestAPinClearsWhenTheServiceRecovers(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("pinned")
	id := testService(t, st, slug)
	if _, err := st.ApplyReport(ctx, id, reportWith(adapters.HealthMajor)); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}

	if err := st.SetServicePinned(ctx, slug, true); err != nil {
		t.Fatalf("SetServicePinned: %v", err)
	}

	vendors, err := st.ListVendors(ctx)
	if err != nil {
		t.Fatalf("ListVendors: %v", err)
	}
	// Other rows may be pinned too, so the rule is that every row above ours is
	// pinned as well rather than that ours is the first of the whole list.
	at := -1
	for i, v := range vendors {
		if v.Slug == slug {
			at = i
			if !v.Pinned {
				t.Errorf("%s is not pinned", slug)
			}
		}
	}
	if at < 0 {
		t.Fatalf("vendors do not contain %s", slug)
	}
	for _, v := range vendors[:at] {
		if !v.Pinned {
			t.Errorf("%s sits above the pin", v.Slug)
		}
	}

	// The poll that finds it operational takes the pin down, in the same
	// transaction as the state.
	if _, err := st.ApplyReport(ctx, id, reportWith(adapters.HealthOK)); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	vendors, err = st.ListVendors(ctx)
	if err != nil {
		t.Fatalf("ListVendors after recovery: %v", err)
	}
	for _, v := range vendors {
		if v.Slug == slug && v.Pinned {
			t.Errorf("%s is still pinned after recovering", slug)
		}
	}
}

// A pin taken out while the service was already healthy is not a recovery, so
// the next ok poll leaves it alone.
func TestAnOperationalServiceKeepsAPinUntilItIsTakenDown(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("pinned-healthy")
	id := testService(t, st, slug)
	if _, err := st.ApplyReport(ctx, id, reportWith(adapters.HealthOK)); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	if err := st.SetServicePinned(ctx, slug, true); err != nil {
		t.Fatalf("SetServicePinned: %v", err)
	}

	if _, err := st.ApplyReport(ctx, id, reportWith(adapters.HealthOK)); err != nil {
		t.Fatalf("second ok report: %v", err)
	}

	var pinned bool
	if err := st.pool.QueryRow(ctx, `
		select pinned_at is not null from services where slug = $1`, slug).Scan(&pinned); err != nil {
		t.Fatalf("read the pin: %v", err)
	}
	if !pinned {
		t.Error("an ok poll cleared a pin taken out on a healthy service")
	}
}

// Pausing takes the row off the board too: a service that is not polled would
// keep a highlight nobody refreshes.
func TestAPauseTakesThePinDown(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("pinned-pause")
	id := testService(t, st, slug)
	if _, err := st.ApplyReport(ctx, id, reportWith(adapters.HealthDegraded)); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	if err := st.SetServicePinned(ctx, slug, true); err != nil {
		t.Fatalf("SetServicePinned: %v", err)
	}

	paused := true
	if err := st.UpdateService(ctx, slug, ServicePatch{Paused: &paused}); err != nil {
		t.Fatalf("UpdateService: %v", err)
	}

	var pinned bool
	if err := st.pool.QueryRow(ctx, `
		select pinned_at is not null from services where slug = $1`, slug).Scan(&pinned); err != nil {
		t.Fatalf("read the pin: %v", err)
	}
	if pinned {
		t.Error("a paused service is still pinned")
	}
}

// Unpinning is allowed without a poll, so a row that changed stage while pinned
// can still be cleared.
func TestAPinCanBeTakenDownByHand(t *testing.T) {
	st := integrationStore(t)
	ctx := context.Background()

	slug := uniqueName("pinned-manual")
	id := testService(t, st, slug)
	if _, err := st.ApplyReport(ctx, id, reportWith(adapters.HealthMajor)); err != nil {
		t.Fatalf("ApplyReport: %v", err)
	}
	if err := st.SetServicePinned(ctx, slug, true); err != nil {
		t.Fatalf("SetServicePinned: %v", err)
	}
	if err := st.SetServicePinned(ctx, slug, false); err != nil {
		t.Fatalf("unpin: %v", err)
	}

	var pinned bool
	if err := st.pool.QueryRow(ctx, `
		select pinned_at is not null from services where slug = $1`, slug).Scan(&pinned); err != nil {
		t.Fatalf("read the pin: %v", err)
	}
	if pinned {
		t.Error("the pin was not cleared")
	}
}
