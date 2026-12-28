// Package monitors runs the periodic HTTP checks for user-created monitors.
package monitors

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"golang.org/x/sync/errgroup"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/checks"
	"downradar.info/backend/internal/live"
	"downradar.info/backend/internal/store"
)

const (
	defaultConcurrency = 4
	defaultTick        = 5 * time.Second

	// jitterShare spreads each wait by up to a tenth of the tick so two runners
	// do not wake in lockstep.
	jitterShare = 0.1
)

// Runner claims due monitors on a ticker, checks their components and stores
// the results. It is separate from the status-page poller: neither reads the
// other's rows.
type Runner struct {
	store       *store.Store
	checks      *checks.Registry
	live        *live.Hub
	concurrency int
	tick        time.Duration
	log         *slog.Logger
	now         func() time.Time
	rand        func() float64
}

func New(st *store.Store, registry *checks.Registry, concurrency int, tick time.Duration, log *slog.Logger) *Runner {
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	if tick <= 0 {
		tick = defaultTick
	}
	if log == nil {
		log = slog.Default()
	}
	return &Runner{
		store:       st,
		checks:      registry,
		concurrency: concurrency,
		tick:        tick,
		log:         log,
		now:         time.Now,
		rand:        rand.Float64,
	}
}

func (r *Runner) Run(ctx context.Context) {
	r.log.Info("monitor runner started", "concurrency", r.concurrency, "tick", r.tick)

	for {
		if err := r.runOnce(ctx); err != nil && ctx.Err() == nil {
			r.log.Error("monitor cycle failed", "error", err)
		}

		select {
		case <-ctx.Done():
			r.log.Info("monitor runner stopped")
			return
		case <-time.After(r.wait()):
		}
	}
}

// WithLive turns on the feed the open pages read, so a monitor check reaches
// the board without the reader reloading it.
func (r *Runner) WithLive(hub *live.Hub) *Runner {
	r.live = hub
	return r
}

func (r *Runner) wait() time.Duration {
	return jitteredWait(r.tick, r.rand())
}

// jitteredWait adds between zero and a tenth of base, using a fraction in
// [0, 1], so the wait stays inside [base, base*1.1].
func jitteredWait(base time.Duration, fraction float64) time.Duration {
	if base <= 0 {
		return base
	}
	if fraction < 0 {
		fraction = 0
	} else if fraction > 1 {
		fraction = 1
	}
	return base + time.Duration(float64(base)*jitterShare*fraction)
}

func (r *Runner) runOnce(ctx context.Context) error {
	due, err := r.store.ClaimDueMonitors(ctx, r.now().UTC())
	if err != nil {
		return err
	}
	if len(due) == 0 {
		return nil
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(r.concurrency)
	for _, monitor := range due {
		monitor := monitor
		g.Go(func() error {
			r.checkMonitor(gctx, monitor)
			return nil
		})
	}
	return g.Wait()
}

func (r *Runner) checkMonitor(ctx context.Context, monitor store.DueMonitor) {
	results := make([]store.MonitorCheckResult, len(monitor.Components))

	// All components of one monitor go out together; the monitor pool bounds
	// how many monitors run at once, and one slow target only occupies its own
	// goroutine.
	g, gctx := errgroup.WithContext(ctx)
	for i, component := range monitor.Components {
		i, component := i, component
		g.Go(func() error {
			results[i] = r.checkComponent(gctx, component)
			return nil
		})
	}
	_ = g.Wait()

	if ctx.Err() != nil {
		return
	}

	checkedAt := r.now().UTC()
	changed, err := r.store.ApplyMonitorResults(ctx, monitor.ID, checkedAt, results)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("failed to store monitor check", "monitor", monitor.Slug, "error", err)
		}
		return
	}
	r.publishMonitor(ctx, monitor.ID, monitor.Slug, changed)
}

// publishMonitor hands the fresh row to the live feed. A monitor that is no
// longer public has nothing for a page to show, which is not a failure.
func (r *Runner) publishMonitor(ctx context.Context, serviceID int64, slug string, statusChanged bool) {
	if r.live == nil {
		return
	}
	summary, err := r.store.VendorSummaryByID(ctx, serviceID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			r.log.Warn("failed to read the monitor for the live feed", "monitor", slug, "error", err)
		}
		return
	}
	r.live.Publish(live.Event{
		Type:          "vendor",
		Slug:          summary.Slug,
		StatusChanged: statusChanged,
		Vendor:        summary,
	})
}

func (r *Runner) checkComponent(ctx context.Context, component store.MonitorCheck) store.MonitorCheckResult {
	checker, ok := r.checks.Get(component.Kind)
	if !ok {
		return store.MonitorCheckResult{
			ComponentID: component.ComponentID,
			Status:      adapters.HealthUnknown,
			OK:          false,
			Error:       "unknown check kind",
		}
	}

	result := checker.Check(ctx, checks.Target{
		URL:          component.URL,
		TimeoutMS:    component.TimeoutMS,
		Method:       component.Method,
		Headers:      component.Headers,
		AuthType:     component.Auth.Type,
		AuthUsername: component.Auth.Username,
		AuthPassword: component.Auth.Password,
		AuthToken:    component.Auth.Token,
		Body:         component.Body,
		BodyType:     component.BodyType,
	})
	return store.MonitorCheckResult{
		ComponentID: component.ComponentID,
		Status:      result.Status,
		OK:          result.OK,
		HTTPStatus:  result.HTTPStatus,
		DurationMS:  int(result.Duration.Milliseconds()),
		Error:       result.Error,
	}
}
