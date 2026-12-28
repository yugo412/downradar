package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const rateLimitPrefix = "downradar:ratelimit:"

// limitTarget is one identifier a request is counted under, such as the client
// IP, the normalized email in a sign in body or a signed in account id.
type limitTarget struct {
	kind       string
	identifier string
}

// limiterDecision is the answer of one rate limit check. RetryAfter is in
// seconds and is only set when Allowed is false.
type limiterDecision struct {
	Allowed    bool
	Limit      int
	Remaining  int
	ResetAfter time.Duration
	RetryAfter int
	Err        error
}

type limitSpec struct {
	Bucket string
	Limit  int
	Window time.Duration
	Burst  int
}

func newLimitSpec(bucket string, limit, burst int, window time.Duration) *limitSpec {
	if limit <= 0 || window <= 0 {
		return nil
	}
	if burst <= 0 {
		burst = limit
	}
	return &limitSpec{Bucket: bucket, Limit: limit, Window: window, Burst: burst}
}

// limiter checks every target against the same limit. A nil limiter allows
// everything.
type limiter interface {
	allow(ctx context.Context, spec *limitSpec, targets []limitTarget) limiterDecision
}

// rateKey names one counter in the shared store. The kind separates an IP from
// an email or account, so one identifier can never spend another's budget.
func rateKey(bucket, kind, identifier string, burst bool) string {
	suffix := "rate"
	if burst {
		suffix = "burst"
	}
	if kind == "email" {
		sum := sha256.Sum256([]byte(identifier))
		identifier = hex.EncodeToString(sum[:])
	}
	return rateLimitPrefix + bucket + ":" + kind + ":" + identifier + ":" + suffix
}

// memoryLimiter is the fallback when Redis is unavailable. It keeps the same
// fixed window counters in this process, so a Redis outage still has limits,
// even though they are per api process and reset on restart.
type memoryLimiter struct {
	mu      sync.Mutex
	entries map[string]*memoryWindow
	now     func() time.Time
	sweptAt time.Time
}

type memoryWindow struct {
	count   int
	expires time.Time
}

func newMemoryLimiter() *memoryLimiter {
	return &memoryLimiter{
		entries: make(map[string]*memoryWindow),
		now:     time.Now,
		sweptAt: time.Now(),
	}
}

func (l *memoryLimiter) allow(_ context.Context, spec *limitSpec, targets []limitTarget) limiterDecision {
	if spec == nil {
		return limiterDecision{Allowed: true}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	if now.Sub(l.sweptAt) > time.Minute {
		for key, entry := range l.entries {
			if !now.Before(entry.expires) {
				delete(l.entries, key)
			}
		}
		l.sweptAt = now
	}

	decision := limiterDecision{Allowed: true, Limit: spec.Limit, Remaining: spec.Limit}
	var blockingWait time.Duration
	var rateReset time.Duration
	firstRate := true

	for _, target := range targets {
		for i, window := range []struct {
			key    string
			limit  int
			window time.Duration
		}{
			{rateKey(spec.Bucket, target.kind, target.identifier, false), spec.Limit, spec.Window},
			{rateKey(spec.Bucket, target.kind, target.identifier, true), spec.Burst, time.Second},
		} {
			isRate := i == 0
			entry := l.entries[window.key]
			if entry == nil || !now.Before(entry.expires) {
				entry = &memoryWindow{expires: now.Add(window.window)}
				l.entries[window.key] = entry
			}
			entry.count++
			reset := entry.expires.Sub(now)
			if reset < 0 {
				reset = 0
			}
			if isRate && (firstRate || reset < rateReset) {
				rateReset = reset
				firstRate = false
			}
			if entry.count > window.limit {
				decision.Allowed = false
				if reset > blockingWait {
					blockingWait = reset
				}
			}
			if isRate {
				remaining := window.limit - entry.count
				if remaining < 0 {
					remaining = 0
				}
				if remaining < decision.Remaining {
					decision.Remaining = remaining
				}
			}
		}
	}

	decision.ResetAfter = rateReset
	if !decision.Allowed {
		decision.Remaining = 0
		decision.ResetAfter = blockingWait
		decision.RetryAfter = retryAfterSeconds(blockingWait)
	}
	return decision
}

// redisLimiter keeps every fixed window counter in Redis. The Lua script
// increments the counters and sets each expiry only when the key is new or has
// no TTL, so the expiry is the reset and no request can extend a blocked
// window.
type redisLimiter struct {
	client redis.UniversalClient
}

const rateLimitScript = `
local count = #KEYS
local rateCount = tonumber(ARGV[1])
local rateLimit = tonumber(ARGV[2])
local burstLimit = tonumber(ARGV[3])
local rateMs = tonumber(ARGV[4])
local burstMs = tonumber(ARGV[5])

local allowed = 1
local remaining = rateLimit
local retry = -1
local rateReset = 0

for i = 1, count do
  local current = redis.call('INCR', KEYS[i])
  local limit = rateLimit
  local window = rateMs
  if i > rateCount then
    limit = burstLimit
    window = burstMs
  end
  if current == 1 then
    redis.call('PEXPIRE', KEYS[i], window)
  end
  local ms = redis.call('PTTL', KEYS[i])
  if ms < 0 then
    redis.call('PEXPIRE', KEYS[i], window)
    ms = window
  end
  if i <= rateCount then
    if rateReset == 0 or ms < rateReset then
      rateReset = ms
    end
    local left = limit - current
    if left < 0 then
      left = 0
    end
    if left < remaining then
      remaining = left
    end
  end
  if current > limit then
    allowed = 0
    if ms > retry then
      retry = ms
    end
  end
end

if allowed == 0 then
  remaining = 0
  local seconds = math.ceil(retry / 1000)
  if seconds < 1 then
    seconds = 1
  end
  retry = seconds
  rateReset = retry * 1000
end

return {allowed, remaining, rateReset, retry}
`

func (l *redisLimiter) allow(ctx context.Context, spec *limitSpec, targets []limitTarget) limiterDecision {
	if spec == nil || len(targets) == 0 {
		return limiterDecision{Allowed: true}
	}

	rateKeys := make([]string, 0, len(targets))
	burstKeys := make([]string, 0, len(targets))
	for _, target := range targets {
		rateKeys = append(rateKeys, rateKey(spec.Bucket, target.kind, target.identifier, false))
		burstKeys = append(burstKeys, rateKey(spec.Bucket, target.kind, target.identifier, true))
	}
	keys := append(rateKeys, burstKeys...)

	rateMs := spec.Window.Milliseconds()
	if rateMs < 1 {
		rateMs = 1
	}
	burstMs := int64(time.Second / time.Millisecond)

	values, err := l.client.Eval(ctx, rateLimitScript, keys,
		len(rateKeys), spec.Limit, spec.Burst, rateMs, burstMs).Int64Slice()
	if err != nil {
		return limiterDecision{Allowed: false, Err: err}
	}
	if len(values) != 4 {
		return limiterDecision{Allowed: false, Err: errors.New("httpapi: unexpected rate limit redis reply")}
	}

	decision := limiterDecision{
		Allowed:    values[0] == 1,
		Limit:      spec.Limit,
		Remaining:  int(values[1]),
		ResetAfter: time.Duration(values[2]) * time.Millisecond,
	}
	if decision.Remaining < 0 {
		decision.Remaining = 0
	}
	if decision.ResetAfter < 0 {
		decision.ResetAfter = 0
	}
	if !decision.Allowed {
		decision.Remaining = 0
		decision.RetryAfter = int(values[3])
		if decision.RetryAfter < 1 {
			decision.RetryAfter = 1
		}
	}
	return decision
}

// fallbackLimiter uses Redis while it answers and moves to memory for the rest
// of the process once it does not, matching the poll failure tracker.
type fallbackLimiter struct {
	primary  limiter
	backup   limiter
	log      *slog.Logger
	degraded atomic.Bool
	once     sync.Once
}

func newFallbackLimiter(primary, backup limiter, log *slog.Logger) *fallbackLimiter {
	if primary == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &fallbackLimiter{primary: primary, backup: backup, log: log}
}

func (f *fallbackLimiter) allow(ctx context.Context, spec *limitSpec, targets []limitTarget) limiterDecision {
	if f == nil {
		return limiterDecision{Allowed: true}
	}
	if f.degraded.Load() {
		return f.backup.allow(ctx, spec, targets)
	}
	decision := f.primary.allow(ctx, spec, targets)
	if decision.Err == nil {
		return decision
	}
	if errors.Is(decision.Err, context.Canceled) || errors.Is(decision.Err, context.DeadlineExceeded) {
		return f.backup.allow(ctx, spec, targets)
	}
	f.once.Do(func() {
		f.degraded.Store(true)
		f.log.Warn("redis is unavailable, keeping rate limits in memory", "error", decision.Err)
	})
	return f.backup.allow(ctx, spec, targets)
}

func retryAfterSeconds(wait time.Duration) int {
	seconds := int(math.Ceil(wait.Seconds()))
	if seconds < 1 {
		return 1
	}
	return seconds
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *handlers) clientIP(r *http.Request) string {
	if h.isInternal(r) {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			first, _, _ := strings.Cut(forwarded, ",")
			if ip := strings.TrimSpace(first); ip != "" {
				return ip
			}
		}
	}
	return remoteIP(r)
}

func ipTarget(ip string) limitTarget {
	ip = strings.TrimSpace(ip)
	if addr, err := netip.ParseAddr(ip); err == nil {
		ip = addr.Unmap().String()
	}
	return limitTarget{kind: "ip", identifier: ip}
}

func emailTarget(email string) limitTarget {
	return limitTarget{kind: "email", identifier: strings.ToLower(strings.TrimSpace(email))}
}

func accountTarget(id int64) limitTarget {
	return limitTarget{kind: "account", identifier: strconv.FormatInt(id, 10)}
}

// enforceEmailLimit applies the same bucket to the normalized address a body
// carries, beside the IP check the route middleware already made.
func (h *handlers) enforceEmailLimit(w http.ResponseWriter, r *http.Request, spec *limitSpec, email, message string) bool {
	if email == "" {
		return true
	}
	return h.enforceLimit(w, r, spec, []limitTarget{emailTarget(email)}, message)
}
