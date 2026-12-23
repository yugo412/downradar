// Package failures counts consecutive failed polls for one service, so a brief
// network timeout does not put a notice in the staff feed.
package failures

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Result is what one failed poll adds up to. Streak is the number of failed
// polls in a row, and Notify says this failure crossed the threshold and has not
// claimed the notice yet.
type Result struct {
	Streak int
	Notify bool
}

// Tracker keeps the consecutive failure count for each service. Failure and
// Success are called by the poller. Release undoes the claim that came with a
// notice that could not be written, so the next failure tries it again.
type Tracker interface {
	Failure(ctx context.Context, serviceID int64) (Result, error)
	Success(ctx context.Context, serviceID int64) error
	Release(ctx context.Context, serviceID int64) error
}

// Memory is the fallback when Redis is not there. It keeps the same count and
// threshold in this process, so a Redis outage does not bring back one notice
// per failed poll. A restart starts every streak again.
type Memory struct {
	threshold int
	ttl       time.Duration
	now       func() time.Time
	mu        sync.Mutex
	streaks   map[int64]*memoryStreak
}

type memoryStreak struct {
	count    int
	notified bool
	expires  time.Time
}

func NewMemory(threshold int, ttl time.Duration) *Memory {
	threshold, ttl = normalise(threshold, ttl)
	return &Memory{
		threshold: threshold,
		ttl:       ttl,
		now:       time.Now,
		streaks:   make(map[int64]*memoryStreak),
	}
}

func (m *Memory) Failure(_ context.Context, serviceID int64) (Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	streak := m.streaks[serviceID]
	if streak == nil || !now.Before(streak.expires) {
		streak = &memoryStreak{}
		m.streaks[serviceID] = streak
	}
	streak.count++
	streak.expires = now.Add(m.ttl)

	notify := false
	if streak.count >= m.threshold && !streak.notified {
		streak.notified = true
		notify = true
	}
	return Result{Streak: streak.count, Notify: notify}, nil
}

func (m *Memory) Success(_ context.Context, serviceID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.streaks, serviceID)
	return nil
}

func (m *Memory) Release(_ context.Context, serviceID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	streak := m.streaks[serviceID]
	if streak != nil && m.now().Before(streak.expires) {
		streak.notified = false
	}
	return nil
}

// Fallback uses Redis while it answers and moves to memory for the rest of the
// process once it does not. Staying on one store for a whole outage keeps the
// streak from jumping between the two and writing a second notice.
type Fallback struct {
	primary  Tracker
	backup   Tracker
	log      *slog.Logger
	mu       sync.Mutex
	degraded bool
}

func NewFallback(primary, backup Tracker, log *slog.Logger) *Fallback {
	if log == nil {
		log = slog.Default()
	}
	return &Fallback{primary: primary, backup: backup, log: log}
}

func (f *Fallback) Failure(ctx context.Context, serviceID int64) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.degraded {
		return f.backup.Failure(ctx, serviceID)
	}
	result, err := f.primary.Failure(ctx, serviceID)
	if err == nil {
		return result, nil
	}
	f.degrade(err)
	return f.backup.Failure(ctx, serviceID)
}

func (f *Fallback) Success(ctx context.Context, serviceID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.degraded {
		return f.backup.Success(ctx, serviceID)
	}
	if err := f.primary.Success(ctx, serviceID); err != nil {
		f.degrade(err)
		return f.backup.Success(ctx, serviceID)
	}
	return nil
}

func (f *Fallback) Release(ctx context.Context, serviceID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.degraded {
		return f.backup.Release(ctx, serviceID)
	}
	if err := f.primary.Release(ctx, serviceID); err != nil {
		f.degrade(err)
		return f.backup.Release(ctx, serviceID)
	}
	return nil
}

func (f *Fallback) degrade(err error) {
	f.degraded = true
	f.log.Warn("redis is unavailable, keeping consecutive poll failures in memory", "error", err)
}

func normalise(threshold int, ttl time.Duration) (int, time.Duration) {
	if threshold < 1 {
		threshold = 1
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return threshold, ttl
}
