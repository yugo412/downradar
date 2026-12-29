package poller

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/catalog"
	"downradar.info/backend/internal/store"
)

type durationAdapter struct{}

func (durationAdapter) Kind() string { return "duration-test" }

func (durationAdapter) Fetch(ctx context.Context, t adapters.Target) (adapters.Report, error) {
	time.Sleep(15 * time.Millisecond)
	return adapters.Report{
		FetchedAt:  time.Now().UTC(),
		HTTPStatus: http.StatusOK,
		Global:     adapters.HealthOK,
	}, nil
}

func TestPollOneRecordsTheFetchDuration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set, skipping the integration test")
	}
	ctx := context.Background()
	st, err := store.New(ctx, dsn, store.Options{AppKey: "test-app-key"})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	adapters.Register(durationAdapter{})

	name := fmt.Sprintf("zz poll duration %d", time.Now().UnixNano())
	slug, err := st.CreateService(ctx, store.NewService{
		Name:                  name,
		URL:                   "https://status.example.com",
		Profile:               "duration-test",
		PollIntervalSeconds:   300,
		ActiveIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	t.Cleanup(func() { _ = st.PurgeService(context.Background(), slug) })

	rows, err := st.Services(ctx)
	if err != nil {
		t.Fatalf("Services: %v", err)
	}
	var row *store.ServiceRow
	for i := range rows {
		if rows[i].Slug == slug {
			row = &rows[i]
			break
		}
	}
	if row == nil {
		t.Fatalf("service %s not in the poll rotation", slug)
	}

	p := New(st, catalog.Catalog{Profiles: catalog.Profiles{
		"duration-test": {Kind: "duration-test", PollIntervalSeconds: 300, ActiveIntervalSeconds: 60},
	}}, 1, time.Minute, quietLogger())

	jobs := p.resolve([]store.ServiceRow{*row})
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	p.pollOne(ctx, jobs[0])

	runs, err := st.RecentPollRuns(ctx, slug, 1)
	if err != nil {
		t.Fatalf("RecentPollRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("poll runs = %d, want 1", len(runs))
	}
	if !runs[0].OK {
		t.Fatal("poll run should be ok")
	}
	if runs[0].DurationMS == nil {
		t.Fatal("successful poll run has no duration")
	}
	if *runs[0].DurationMS < 15 {
		t.Errorf("duration = %d ms, want at least the 15 ms fetch", *runs[0].DurationMS)
	}
}
