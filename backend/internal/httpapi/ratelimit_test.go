package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/catalog"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func countingHandler(called *int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		*called++
		w.WriteHeader(http.StatusOK)
	}
}

func testLimit(bucket string, limit, burst int, window time.Duration) *limitSpec {
	return newLimitSpec(bucket, limit, burst, window)
}

func limitedTestHandlers(spec *limitSpec) *handlers {
	return &handlers{
		log:         quietLogger(),
		limiter:     newMemoryLimiter(),
		readLimiter: spec,
	}
}

func TestMemoryLimiterAllowsThenBlocksUntilWindowExpires(t *testing.T) {
	limiter := newMemoryLimiter()
	now := time.Date(2026, time.December, 27, 10, 0, 0, 0, time.UTC)
	limiter.now = func() time.Time { return now }
	spec := testLimit("read", 2, 2, time.Minute)
	targets := []limitTarget{ipTarget("10.0.0.1")}

	if !limiter.allow(context.Background(), spec, targets).Allowed {
		t.Fatal("the first request should pass")
	}
	if !limiter.allow(context.Background(), spec, targets).Allowed {
		t.Fatal("the second request should pass")
	}
	blocked := limiter.allow(context.Background(), spec, targets)
	if blocked.Allowed {
		t.Fatal("the third request should be blocked")
	}
	if blocked.RetryAfter < 1 {
		t.Errorf("RetryAfter = %d, want at least 1", blocked.RetryAfter)
	}

	if !limiter.allow(context.Background(), spec, []limitTarget{ipTarget("10.0.0.2")}).Allowed {
		t.Error("a different IP must have its own budget")
	}

	now = now.Add(time.Minute + time.Second)
	if !limiter.allow(context.Background(), spec, targets).Allowed {
		t.Error("the request should pass once the window has expired")
	}
}

func TestMemoryLimiterDisabled(t *testing.T) {
	limiter := newMemoryLimiter()
	for i := 0; i < 100; i++ {
		if !limiter.allow(context.Background(), nil, []limitTarget{ipTarget("10.0.0.1")}).Allowed {
			t.Fatal("a disabled limiter must allow everything")
		}
	}
}

func TestMemoryLimiterBurstIsSeparateFromRate(t *testing.T) {
	limiter := newMemoryLimiter()
	now := time.Date(2026, time.December, 27, 10, 0, 0, 0, time.UTC)
	limiter.now = func() time.Time { return now }
	spec := testLimit("login", 20, 2, time.Hour)
	targets := []limitTarget{ipTarget("10.0.0.1")}

	for i := 0; i < 2; i++ {
		if !limiter.allow(context.Background(), spec, targets).Allowed {
			t.Fatalf("request %d should pass", i+1)
		}
	}
	blocked := limiter.allow(context.Background(), spec, targets)
	if blocked.Allowed {
		t.Fatal("the burst should block the third request in a second")
	}
	if blocked.RetryAfter > 1 {
		t.Errorf("RetryAfter = %d, want the burst window of one second", blocked.RetryAfter)
	}

	now = now.Add(2 * time.Second)
	if !limiter.allow(context.Background(), spec, targets).Allowed {
		t.Error("after the burst second the request should pass again")
	}
}

func TestMemoryLimiterRequiresEveryTarget(t *testing.T) {
	limiter := newMemoryLimiter()
	spec := testLimit("login", 2, 2, time.Hour)

	if !limiter.allow(context.Background(), spec, []limitTarget{ipTarget("10.0.0.1"), emailTarget("Ann@Example.com")}).Allowed {
		t.Fatal("the first request should pass")
	}
	if !limiter.allow(context.Background(), spec, []limitTarget{ipTarget("10.0.0.2"), emailTarget("ann@example.com")}).Allowed {
		t.Fatal("the second request from another IP should pass")
	}
	if limiter.allow(context.Background(), spec, []limitTarget{ipTarget("10.0.0.3"), emailTarget("ann@example.com")}).Allowed {
		t.Fatal("the email bucket should block even from a new IP")
	}
}

func TestReadEndpointLimitsByIP(t *testing.T) {
	h := limitedTestHandlers(testLimit("read", 2, 2, time.Second))

	called := 0
	handler := h.publicRead(countingHandler(&called))

	codes := make([]int, 0, 4)
	for i := 0; i < 4; i++ {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
		codes = append(codes, rec.Code)
	}

	if codes[0] != http.StatusOK || codes[1] != http.StatusOK {
		t.Errorf("first two should pass, got %v", codes)
	}
	if codes[2] != http.StatusTooManyRequests || codes[3] != http.StatusTooManyRequests {
		t.Errorf("later requests should be limited, got %v", codes)
	}
	if called != 2 {
		t.Errorf("handler called %d times, want 2", called)
	}
}

func TestLimitedResponseHasRetryAfterAndCORS(t *testing.T) {
	h := limitedTestHandlers(testLimit("read", 1, 1, 10*time.Minute))
	handler := h.publicRead(func(w http.ResponseWriter, r *http.Request) {})

	first := httptest.NewRecorder()
	handler(first, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	if got := first.Header().Get("RateLimit-Limit"); got != "1" {
		t.Errorf("RateLimit-Limit = %q, want 1", got)
	}
	if got := first.Header().Get("RateLimit-Remaining"); got != "0" {
		t.Errorf("RateLimit-Remaining = %q, want 0", got)
	}
	if got := first.Header().Get("RateLimit-Reset"); got == "" {
		t.Error("RateLimit-Reset is missing")
	}

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "600" {
		t.Errorf("Retry-After = %q, want 600 (the remaining window)", got)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("CORS header must still be present on a limited response")
	}
	if got := rec.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(got, "Retry-After") {
		t.Errorf("Access-Control-Expose-Headers = %q, want Retry-After exposed", got)
	}
	if got := rec.Header().Get("RateLimit-Remaining"); got != "0" {
		t.Errorf("RateLimit-Remaining on a refusal = %q, want 0", got)
	}
}

func TestRateLimitMessagesDifferByEndpoint(t *testing.T) {
	h := &handlers{
		log:            quietLogger(),
		limiter:        newMemoryLimiter(),
		readLimiter:    testLimit("read", 1, 1, time.Hour),
		suggestLimiter: testLimit("suggest", 1, 1, time.Hour),
	}

	readHandler := h.publicRead(func(w http.ResponseWriter, r *http.Request) {})
	readHandler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	readRec := httptest.NewRecorder()
	readHandler(readRec, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))

	writeHandler := h.publicWrite(func(w http.ResponseWriter, r *http.Request) {})
	writeHandler(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v1/suggest", nil))
	writeRec := httptest.NewRecorder()
	writeHandler(writeRec, httptest.NewRequest(http.MethodPost, "/api/v1/suggest", nil))

	readBody := readRec.Body.String()
	writeBody := writeRec.Body.String()
	if readBody == writeBody {
		t.Errorf("both endpoints returned the same message: %q", readBody)
	}
	if !strings.Contains(writeBody, "suggestion") {
		t.Errorf("the write message should mention suggestions, got %q", writeBody)
	}
}

func TestReadEndpointBypassesLimitForInternalToken(t *testing.T) {
	h := &handlers{
		log:           quietLogger(),
		limiter:       newMemoryLimiter(),
		readLimiter:   testLimit("read", 1, 1, time.Second),
		internalToken: "s3cret",
	}

	called := 0
	handler := h.publicRead(countingHandler(&called))

	for i := 0; i < 20; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil)
		req.Header.Set("X-Internal-Token", "s3cret")
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("internal request %d got %d, want 200", i, rec.Code)
		}
	}
	if called != 20 {
		t.Errorf("handler called %d times, want 20", called)
	}
}

func TestWriteEndpointDoesNotBypassForInternalToken(t *testing.T) {
	h := &handlers{
		log:            quietLogger(),
		limiter:        newMemoryLimiter(),
		suggestLimiter: testLimit("suggest", 1, 1, time.Hour),
		internalToken:  "s3cret",
	}

	called := 0
	handler := h.publicWrite(countingHandler(&called))

	pass, limited := 0, 0
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/suggest", nil)
		req.Header.Set("X-Internal-Token", "s3cret")
		rec := httptest.NewRecorder()
		handler(rec, req)
		switch rec.Code {
		case http.StatusOK:
			pass++
		case http.StatusTooManyRequests:
			limited++
		}
	}

	if pass != 1 || limited != 4 {
		t.Errorf("pass = %d, limited = %d, want 1 and 4", pass, limited)
	}
}

func TestWriteEndpointUsesForwardedClientIP(t *testing.T) {
	h := &handlers{
		log:            quietLogger(),
		limiter:        newMemoryLimiter(),
		suggestLimiter: testLimit("suggest", 1, 1, time.Hour),
		internalToken:  "s3cret",
	}

	called := 0
	handler := h.publicWrite(countingHandler(&called))

	for _, forwarded := range []string{"203.0.113.7", "203.0.113.8", "203.0.113.9"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/suggest", nil)
		req.Header.Set("X-Internal-Token", "s3cret")
		req.Header.Set("X-Forwarded-For", forwarded)
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("client %s got %d, want 200 (each IP has its own budget)", forwarded, rec.Code)
		}
	}
}

func TestForwardedHeaderIgnoredWithoutInternalToken(t *testing.T) {
	h := &handlers{
		log:            quietLogger(),
		limiter:        newMemoryLimiter(),
		suggestLimiter: testLimit("suggest", 1, 1, time.Hour),
		internalToken:  "s3cret",
	}

	called := 0
	handler := h.publicWrite(countingHandler(&called))

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/suggest", nil)
		req.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('0'+i)))
		rec := httptest.NewRecorder()
		handler(rec, req)
	}

	if called != 1 {
		t.Errorf("handler called %d times, want 1: spoofed X-Forwarded-For must be ignored", called)
	}
}

func TestPreflightIsNotCounted(t *testing.T) {
	h := limitedTestHandlers(testLimit("read", 1, 1, time.Hour))

	called := 0
	handler := h.publicRead(countingHandler(&called))

	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodOptions, "/api/v1/vendors", nil))

		if rec.Code != http.StatusNoContent {
			t.Fatalf("preflight got %d, want 204", rec.Code)
		}
		if rec.Header().Get("Access-Control-Allow-Methods") != "GET, POST, DELETE, OPTIONS" {
			t.Errorf("Allow-Methods = %q", rec.Header().Get("Access-Control-Allow-Methods"))
		}
	}

	if called != 0 {
		t.Errorf("preflight must not reach the handler, got %d calls", called)
	}

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("the first real request should still pass, got %d", rec.Code)
	}
}

func TestReadSetsCacheControl(t *testing.T) {
	h := limitedTestHandlers(testLimit("read", 1, 1, time.Hour))
	handler := h.publicRead(func(w http.ResponseWriter, r *http.Request) {})

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))

	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=300" {
		t.Errorf("Cache-Control = %q", got)
	}
}

func TestWriteSetsNoCacheControl(t *testing.T) {
	h := &handlers{
		log:            quietLogger(),
		limiter:        newMemoryLimiter(),
		suggestLimiter: testLimit("suggest", 1, 1, time.Hour),
	}
	handler := h.publicWrite(func(w http.ResponseWriter, r *http.Request) {})

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/v1/suggest", nil))

	if got := rec.Header().Get("Cache-Control"); got != "" {
		t.Errorf("a POST response must not be cached, got %q", got)
	}
}

func TestRemoteIP(t *testing.T) {
	cases := map[string]string{
		"10.0.0.1:54321": "10.0.0.1",
		"[::1]:8080":     "::1",
		"no-port":        "no-port",
	}
	for in, want := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = in
		if got := remoteIP(req); got != want {
			t.Errorf("remoteIP(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRateKeyHashesEmailsAndSeparatesKinds(t *testing.T) {
	emailKey := rateKey("login", "email", "ann@example.com", false)
	if strings.Contains(emailKey, "ann@example.com") {
		t.Errorf("the email must not appear raw in the key: %q", emailKey)
	}
	if !strings.HasPrefix(emailKey, "downradar:ratelimit:login:email:") {
		t.Errorf("key = %q, want the shared prefix and bucket", emailKey)
	}
	if !strings.HasSuffix(emailKey, ":rate") {
		t.Errorf("key = %q, want the rate suffix", emailKey)
	}
	if burstKey := rateKey("login", "email", "ann@example.com", true); !strings.HasSuffix(burstKey, ":burst") {
		t.Errorf("burst key = %q, want the burst suffix", burstKey)
	}
	if ipKey := rateKey("login", "ip", "203.0.113.7", false); !strings.HasPrefix(ipKey, "downradar:ratelimit:login:ip:203.0.113.7:") {
		t.Errorf("ip key = %q", ipKey)
	}
}

type errorLimiter struct{}

func (errorLimiter) allow(context.Context, *limitSpec, []limitTarget) limiterDecision {
	return limiterDecision{Err: errors.New("redis is down")}
}

func TestFallbackLimiterUsesMemoryWhenRedisFails(t *testing.T) {
	memory := newMemoryLimiter()
	f := newFallbackLimiter(errorLimiter{}, memory, quietLogger())
	spec := testLimit("read", 2, 2, time.Hour)
	targets := []limitTarget{ipTarget("10.0.0.1")}

	if !f.allow(context.Background(), spec, targets).Allowed {
		t.Fatal("first request should pass through the memory fallback")
	}
	if !f.allow(context.Background(), spec, targets).Allowed {
		t.Fatal("second request should pass through the memory fallback")
	}
	if f.allow(context.Background(), spec, targets).Allowed {
		t.Fatal("third request should be blocked by the memory fallback")
	}
}

func TestLoginEnforcesEmailBucketBesideIP(t *testing.T) {
	st, _ := testRouter(t)
	email := uniqueEmail()

	limited := NewRouter(st, quietLogger(), Options{
		Catalog:             catalog.Catalog{},
		RateLimitPerMinute:  60000,
		RateLimitBurst:      1000,
		LoginPerHour:        2,
		LoginBurst:          2,
		SessionCookieSecure: false,
	})

	post := func(from string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"email":"`+email+`","password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = from + ":1234"
		rec := httptest.NewRecorder()
		limited.ServeHTTP(rec, req)
		return rec
	}

	if rec := post("203.0.113.10"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("first attempt = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	if rec := post("203.0.113.11"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("second attempt from another IP = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	rec := post("203.0.113.12")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third attempt for the same email = %d, want 429: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("a limited login response has no Retry-After header")
	}
}

func TestPasswordEnforcesAccountBucketBesideIP(t *testing.T) {
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.PasswordPerHour = 2
		opts.PasswordBurst = 2
	})

	hash, err := auth.HashPassword("the old password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	email := uniqueEmail()
	user, err := st.CreateUser(context.Background(), email, "Password Person", "subscriber", hash)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { dropUser(t, st, email) })
	cookie := sessionFor(t, st, user)

	post := func(from string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password",
			strings.NewReader(`{"currentPassword":"wrong","newPassword":"a good password"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", cookie)
		req.RemoteAddr = from + ":1234"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	if rec := post("203.0.113.20"); rec.Code != http.StatusForbidden {
		t.Fatalf("first change = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := post("203.0.113.21"); rec.Code != http.StatusForbidden {
		t.Fatalf("second change from another IP = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	rec := post("203.0.113.22")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third change for the same account = %d, want 429: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("a limited password response has no Retry-After header")
	}
}

func TestRedisBackedReadUnblocksWhenTheKeyExpires(t *testing.T) {
	client := testRedis(t)
	spec := testLimit("read", 1, 100, 150*time.Millisecond)
	h := &handlers{
		log:         quietLogger(),
		limiter:     &redisLimiter{client: client},
		readLimiter: spec,
	}
	handler := h.publicRead(func(w http.ResponseWriter, r *http.Request) {})

	key := rateKey("read", "ip", "192.0.2.1", false)
	t.Cleanup(func() {
		_ = client.Del(context.Background(), key, rateKey("read", "ip", "192.0.2.1", true)).Err()
	})

	first := httptest.NewRecorder()
	handler(first, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	if first.Code != http.StatusOK {
		t.Fatalf("first request = %d, want 200", first.Code)
	}
	blocked := httptest.NewRecorder()
	handler(blocked, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("second request = %d, want 429", blocked.Code)
	}
	if blocked.Header().Get("Retry-After") == "" {
		t.Error("a limited response has no Retry-After header")
	}

	time.Sleep(200 * time.Millisecond)
	after := httptest.NewRecorder()
	handler(after, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	if after.Code != http.StatusOK {
		t.Fatalf("request after the TTL expired = %d, want 200", after.Code)
	}
}

func TestUnavailableRedisKeepsMemoryLimits(t *testing.T) {
	h := &handlers{
		log:         quietLogger(),
		limiter:     newFallbackLimiter(errorLimiter{}, newMemoryLimiter(), quietLogger()),
		readLimiter: testLimit("read", 1, 100, time.Hour),
	}
	handler := h.publicRead(func(w http.ResponseWriter, r *http.Request) {})

	first := httptest.NewRecorder()
	handler(first, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	if first.Code != http.StatusOK {
		t.Fatalf("first request = %d, want 200", first.Code)
	}
	blocked := httptest.NewRecorder()
	handler(blocked, httptest.NewRequest(http.MethodGet, "/api/v1/vendors", nil))
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("second request = %d, want 429 from the memory fallback", blocked.Code)
	}
}

func TestRedisRateLimitUsesTTLAsUnblock(t *testing.T) {
	client := testRedis(t)
	ctx := context.Background()
	limiter := &redisLimiter{client: client}
	spec := testLimit("test", 2, 100, 150*time.Millisecond)
	targets := []limitTarget{ipTarget("203.0.113.55")}
	key := rateKey("test", "ip", "203.0.113.55", false)
	t.Cleanup(func() {
		_ = client.Del(context.Background(), key, rateKey("test", "ip", "203.0.113.55", true)).Err()
	})

	for i := 0; i < 2; i++ {
		decision := limiter.allow(ctx, spec, targets)
		if !decision.Allowed {
			t.Fatalf("request %d = %+v, want allowed", i+1, decision)
		}
	}
	blocked := limiter.allow(ctx, spec, targets)
	if blocked.Allowed {
		t.Fatal("the third request should be blocked")
	}
	if blocked.RetryAfter < 1 {
		t.Errorf("RetryAfter = %d, want at least 1", blocked.RetryAfter)
	}

	ttl, err := client.PTTL(ctx, key).Result()
	if err != nil {
		t.Fatalf("PTTL: %v", err)
	}
	if ttl <= 0 || ttl > 150*time.Millisecond {
		t.Errorf("TTL = %v, want a positive expiry within the 150ms window", ttl)
	}

	time.Sleep(200 * time.Millisecond)
	if decision := limiter.allow(ctx, spec, targets); !decision.Allowed {
		t.Fatalf("after the TTL expired = %+v, want allowed without a manual clear", decision)
	}
}

func TestRedisRateLimitDoesNotExtendWindow(t *testing.T) {
	client := testRedis(t)
	ctx := context.Background()
	limiter := &redisLimiter{client: client}
	spec := testLimit("test", 1, 100, 250*time.Millisecond)
	targets := []limitTarget{ipTarget("203.0.113.56")}
	key := rateKey("test", "ip", "203.0.113.56", false)
	t.Cleanup(func() {
		_ = client.Del(context.Background(), key, rateKey("test", "ip", "203.0.113.56", true)).Err()
	})

	if !limiter.allow(ctx, spec, targets).Allowed {
		t.Fatal("the first request should pass")
	}
	firstTTL, err := client.PTTL(ctx, key).Result()
	if err != nil {
		t.Fatalf("PTTL: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if limiter.allow(ctx, spec, targets).Allowed {
		t.Fatal("the second request should be blocked")
	}
	secondTTL, err := client.PTTL(ctx, key).Result()
	if err != nil {
		t.Fatalf("PTTL: %v", err)
	}
	if secondTTL > firstTTL {
		t.Errorf("TTL grew from %v to %v; the window must not be extended by a blocked request", firstTTL, secondTTL)
	}
}

func TestRedisRateLimitIsAtomicUnderConcurrency(t *testing.T) {
	client := testRedis(t)
	ctx := context.Background()
	limiter := &redisLimiter{client: client}
	spec := testLimit("test", 5, 100, time.Minute)
	targets := []limitTarget{ipTarget("203.0.113.57")}
	key := rateKey("test", "ip", "203.0.113.57", false)
	burstKey := rateKey("test", "ip", "203.0.113.57", true)
	t.Cleanup(func() {
		_ = client.Del(context.Background(), key, burstKey).Err()
	})

	const requests = 30
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if limiter.allow(ctx, spec, targets).Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if allowed != 5 {
		t.Errorf("allowed = %d, want exactly 5", allowed)
	}
}

func TestRedisRateLimitIsolatesTargetsAndBuckets(t *testing.T) {
	client := testRedis(t)
	ctx := context.Background()
	limiter := &redisLimiter{client: client}
	spec := testLimit("test", 1, 100, time.Minute)
	otherBucket := testLimit("other", 1, 100, time.Minute)
	keyA := rateKey("test", "email", "a@example.com", false)
	keyB := rateKey("test", "email", "b@example.com", false)
	keyOther := rateKey("other", "email", "a@example.com", false)
	t.Cleanup(func() {
		_ = client.Del(context.Background(),
			keyA, rateKey("test", "email", "a@example.com", true),
			keyB, rateKey("test", "email", "b@example.com", true),
			keyOther, rateKey("other", "email", "a@example.com", true)).Err()
	})

	if !limiter.allow(ctx, spec, []limitTarget{emailTarget("a@example.com")}).Allowed {
		t.Fatal("the first address should pass")
	}
	if limiter.allow(ctx, spec, []limitTarget{emailTarget("a@example.com")}).Allowed {
		t.Fatal("the same address should be blocked")
	}
	if !limiter.allow(ctx, spec, []limitTarget{emailTarget("b@example.com")}).Allowed {
		t.Fatal("another address should have its own budget")
	}
	if !limiter.allow(ctx, otherBucket, []limitTarget{emailTarget("a@example.com")}).Allowed {
		t.Fatal("another bucket should have its own key")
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
