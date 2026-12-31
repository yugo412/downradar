package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/go-co-op/gocron/v2"

	"downradar.info/backend/internal/config"
	"downradar.info/backend/internal/live"
	"downradar.info/backend/internal/store"
)

// pollRunDeleteBatch is how many fetch log rows one delete statement removes.
// The first run against an existing backlog can be millions of rows, so small
// batches keep locks short and give autovacuum room to keep up.
const pollRunDeleteBatch = 5000

// cronJob is one piece of periodic maintenance. Everything the server runs on a
// timer lives in cronJobs below; runCron registers the list with one gocron
// scheduler.
type cronJob struct {
	name     string
	schedule gocron.JobDefinition
	task     func()
	options  []gocron.JobOption
}

// cronJobs is the single list of scheduled maintenance work.
func cronJobs(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger, hub *live.Hub) []cronJob {
	jobs := []cronJob{
		{
			name:     "session-cleanup",
			schedule: gocron.DurationJob(6 * time.Hour),
			task:     func() { cleanExpiredSessionsAndTokens(ctx, st, log) },
		},
		{
			name:     "status-rollup-closer",
			schedule: gocron.DurationJob(time.Minute),
			task:     func() { closeStatusRollups(ctx, st, log, hub) },
			options:  []gocron.JobOption{gocron.WithStartAt(gocron.WithStartImmediately())},
		},
	}

	if cfg.RawPayloadDays > 0 {
		age := time.Duration(cfg.RawPayloadDays) * 24 * time.Hour
		jobs = append(jobs, cronJob{
			name:     "raw-payload-cleanup",
			schedule: gocron.DurationJob(time.Hour),
			task:     func() { cleanRawPayloads(ctx, st, age, log) },
		})
	}

	if cfg.PollRunDays > 0 {
		age := time.Duration(cfg.PollRunDays) * 24 * time.Hour
		jobs = append(jobs, cronJob{
			name:     "poll-run-cleanup",
			schedule: gocron.CronJob("0 3 * * *", false),
			task:     func() { cleanPollRuns(ctx, st, age, log) },
			// Clear an old backlog on deploy instead of waiting for 03:00.
			options: []gocron.JobOption{gocron.WithStartAt(gocron.WithStartImmediately())},
		})
	}

	return jobs
}

// runCron starts one scheduler for every job in cronJobs and stops it when the
// server shuts down. gocron owns the schedules; the jobs only do the work.
func runCron(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger, hub *live.Hub) {
	scheduler, err := gocron.NewScheduler(gocron.WithLocation(time.UTC))
	if err != nil {
		log.Error("cron scheduler failed", "error", err)
		return
	}

	for _, job := range cronJobs(ctx, st, cfg, log, hub) {
		options := append([]gocron.JobOption{
			gocron.WithName(job.name),
			gocron.WithSingletonMode(gocron.LimitModeReschedule),
		}, job.options...)
		if _, err := scheduler.NewJob(job.schedule, gocron.NewTask(job.task), options...); err != nil {
			log.Error("cron job could not be scheduled", "job", job.name, "error", err)
		}
	}

	scheduler.Start()
	<-ctx.Done()
	if err := scheduler.Shutdown(); err != nil {
		log.Error("cron scheduler stop failed", "error", err)
	}
}

func cleanExpiredSessionsAndTokens(ctx context.Context, st *store.Store, log *slog.Logger) {
	removed, err := st.DeleteExpiredSessions(ctx)
	if err != nil {
		log.Error("session cleanup failed", "error", err)
		return
	}
	if removed > 0 {
		log.Info("expired sessions removed", "removed", removed)
	}

	tokens, err := st.DeleteExpiredUserTokens(ctx)
	if err != nil {
		log.Error("account link cleanup failed", "error", err)
		return
	}
	if tokens > 0 {
		log.Info("expired account links removed", "removed", tokens)
	}
}

func cleanRawPayloads(ctx context.Context, st *store.Store, age time.Duration, log *slog.Logger) {
	removed, err := st.DeleteRawPayloadsOlderThan(ctx, age)
	if err != nil {
		log.Error("raw payload cleanup failed", "error", err)
		return
	}
	if removed == 0 {
		return
	}
	rows, bytes, err := st.RawPayloadStats(ctx)
	if err != nil {
		log.Info("raw payload cleanup", "removed", removed)
		return
	}
	log.Info("raw payload cleanup",
		"removed", removed, "kept", rows, "size", fmt.Sprintf("%.1f MB", float64(bytes)/(1<<20)))
}

func cleanPollRuns(ctx context.Context, st *store.Store, age time.Duration, log *slog.Logger) {
	removed, err := st.DeletePollRunsOlderThan(ctx, age, pollRunDeleteBatch)
	if err != nil {
		if ctx.Err() == nil {
			log.Error("poll run cleanup failed", "error", err)
		}
		return
	}
	if removed > 0 {
		log.Info("poll run cleanup", "removed", removed, "retention", age.String())
	}
}

func closeStatusRollups(ctx context.Context, st *store.Store, log *slog.Logger, hub *live.Hub) {
	updated, err := st.CloseStatusRollups(ctx, time.Now().UTC())
	if err != nil {
		if ctx.Err() == nil {
			log.Error("status rollup closer failed", "error", err)
		}
		return
	}
	if len(updated) == 0 {
		return
	}
	log.Debug("status rollups closed", "services", len(updated))
	// The closer extends today's partial bar without a new status event, so
	// open pages are told the rollup moved. Only a generic public signal
	// travels; private service slugs never reach the public feed.
	if hub != nil {
		hub.Publish(live.Event{Type: "status-history"})
	}
}
