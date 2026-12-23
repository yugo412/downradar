package failures

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestMemoryNotifiesOnceTheThresholdIsReached(t *testing.T) {
	tracker := NewMemory(3, time.Hour)
	ctx := context.Background()

	for i := 1; i <= 2; i++ {
		result, err := tracker.Failure(ctx, 1)
		if err != nil {
			t.Fatalf("failure %d: %v", i, err)
		}
		if result.Streak != i {
			t.Errorf("streak after failure %d = %d", i, result.Streak)
		}
		if result.Notify {
			t.Errorf("failure %d notified before the threshold", i)
		}
	}

	result, err := tracker.Failure(ctx, 1)
	if err != nil {
		t.Fatalf("third failure: %v", err)
	}
	if result.Streak != 3 || !result.Notify {
		t.Errorf("third failure = %+v, want a streak of 3 worth a notice", result)
	}

	result, err = tracker.Failure(ctx, 1)
	if err != nil {
		t.Fatalf("fourth failure: %v", err)
	}
	if result.Streak != 4 || result.Notify {
		t.Errorf("fourth failure = %+v, want the streak to continue without another notice", result)
	}

	if err := tracker.Success(ctx, 1); err != nil {
		t.Fatalf("success: %v", err)
	}
	result, err = tracker.Failure(ctx, 1)
	if err != nil {
		t.Fatalf("failure after recovery: %v", err)
	}
	if result.Streak != 1 || result.Notify {
		t.Errorf("failure after recovery = %+v, want a fresh streak", result)
	}
}

func TestMemoryReleaseLetsTheNoticeBeTriedAgain(t *testing.T) {
	tracker := NewMemory(1, time.Hour)
	ctx := context.Background()

	result, err := tracker.Failure(ctx, 7)
	if err != nil {
		t.Fatalf("failure: %v", err)
	}
	if !result.Notify {
		t.Fatal("the first failure should claim the notice")
	}
	if err := tracker.Release(ctx, 7); err != nil {
		t.Fatalf("release: %v", err)
	}
	result, err = tracker.Failure(ctx, 7)
	if err != nil {
		t.Fatalf("failure after release: %v", err)
	}
	if !result.Notify {
		t.Error("the released notice was not claimed again")
	}
}

func TestMemoryForgetsAQuietStreak(t *testing.T) {
	now := time.Date(2026, time.December, 23, 9, 0, 0, 0, time.UTC)
	tracker := NewMemory(2, time.Hour)
	tracker.now = func() time.Time { return now }
	ctx := context.Background()

	if _, err := tracker.Failure(ctx, 3); err != nil {
		t.Fatalf("failure: %v", err)
	}
	now = now.Add(2 * time.Hour)
	result, err := tracker.Failure(ctx, 3)
	if err != nil {
		t.Fatalf("failure after the ttl: %v", err)
	}
	if result.Streak != 1 || result.Notify {
		t.Errorf("failure after the ttl = %+v, want a new streak", result)
	}
}

func TestFallbackCountsInMemoryWhenRedisFails(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	memory := NewMemory(3, time.Hour)
	tracker := NewFallback(errorTracker{}, memory, log)
	ctx := context.Background()

	for i := 1; i <= 3; i++ {
		result, err := tracker.Failure(ctx, 9)
		if err != nil {
			t.Fatalf("failure %d: %v", i, err)
		}
		if result.Notify != (i == 3) {
			t.Errorf("failure %d = %+v, want the threshold to decide the notice", i, result)
		}
	}
	if err := tracker.Success(ctx, 9); err != nil {
		t.Fatalf("success: %v", err)
	}
	result, err := tracker.Failure(ctx, 9)
	if err != nil {
		t.Fatalf("failure after success: %v", err)
	}
	if result.Streak != 1 {
		t.Errorf("streak after success = %d, want 1", result.Streak)
	}
}

type errorTracker struct{}

func (errorTracker) Failure(context.Context, int64) (Result, error) {
	return Result{}, errors.New("redis is down")
}

func (errorTracker) Success(context.Context, int64) error {
	return errors.New("redis is down")
}

func (errorTracker) Release(context.Context, int64) error {
	return errors.New("redis is down")
}

func TestRedisStreakIsSharedAndCleared(t *testing.T) {
	client := testRedis(t)
	ctx := context.Background()
	prefix := fmt.Sprintf("downradar-test:%d:", time.Now().UnixNano())
	tracker := NewRedis(client, RedisOptions{Threshold: 3, TTL: time.Minute, Prefix: prefix})
	id := int64(11)

	t.Cleanup(func() {
		_ = client.Del(context.Background(), tracker.counterKey(id), tracker.noticeKey(id)).Err()
	})

	for i := 1; i <= 2; i++ {
		result, err := tracker.Failure(ctx, id)
		if err != nil {
			t.Fatalf("failure %d: %v", i, err)
		}
		if result.Streak != i || result.Notify {
			t.Errorf("failure %d = %+v, want an unnotified streak of %d", i, result, i)
		}
	}

	result, err := tracker.Failure(ctx, id)
	if err != nil {
		t.Fatalf("third failure: %v", err)
	}
	if result.Streak != 3 || !result.Notify {
		t.Errorf("third failure = %+v, want a streak of 3 worth a notice", result)
	}

	result, err = tracker.Failure(ctx, id)
	if err != nil {
		t.Fatalf("fourth failure: %v", err)
	}
	if result.Streak != 4 || result.Notify {
		t.Errorf("fourth failure = %+v, want no second notice", result)
	}

	if err := client.PExpire(ctx, tracker.noticeKey(id), 10*time.Millisecond).Err(); err != nil {
		t.Fatalf("shorten the notice claim: %v", err)
	}
	if _, err := tracker.Failure(ctx, id); err != nil {
		t.Fatalf("failure while the claim was old: %v", err)
	}
	if ttl, err := client.PTTL(ctx, tracker.noticeKey(id)).Result(); err != nil {
		t.Fatalf("read the notice claim ttl: %v", err)
	} else if ttl < 30*time.Second {
		t.Errorf("notice claim ttl = %v, want the failure to refresh it", ttl)
	}

	if err := tracker.Release(ctx, id); err != nil {
		t.Fatalf("release: %v", err)
	}
	result, err = tracker.Failure(ctx, id)
	if err != nil {
		t.Fatalf("failure after release: %v", err)
	}
	if !result.Notify {
		t.Error("the released notice was not claimed again")
	}

	if err := tracker.Success(ctx, id); err != nil {
		t.Fatalf("success: %v", err)
	}
	result, err = tracker.Failure(ctx, id)
	if err != nil {
		t.Fatalf("failure after success: %v", err)
	}
	if result.Streak != 1 || result.Notify {
		t.Errorf("failure after success = %+v, want a new streak", result)
	}
}

func testRedis(t *testing.T) *redis.Client {
	t.Helper()

	dsn := os.Getenv("REDIS_URL")
	if dsn == "" {
		t.Skip("REDIS_URL is not set, skipping the redis test")
	}
	opts, err := redis.ParseURL(dsn)
	if err != nil {
		t.Fatalf("REDIS_URL: %v", err)
	}
	client := redis.NewClient(opts)
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("redis ping: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}
