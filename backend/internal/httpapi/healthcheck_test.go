package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/healthcheck"
)

type healthPinger struct {
	err   error
	calls int
}

func (p *healthPinger) Ping(ctx context.Context) error {
	p.calls++
	return p.err
}

type failingMail struct {
	err error
}

func (m *failingMail) Send(ctx context.Context, to, subject, body string) error {
	return m.err
}

type healthReport struct {
	Checks []healthcheck.Check    `json:"checks"`
	Vars   []healthcheck.Variable `json:"variables"`
}

func decodeHealth(t *testing.T, body []byte) healthReport {
	t.Helper()

	var report healthReport
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode: %v: %s", err, body)
	}
	return report
}

func checkByID(t *testing.T, report healthReport, id string) healthcheck.Check {
	t.Helper()

	for _, c := range report.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no %s check in %+v", id, report.Checks)
	return healthcheck.Check{}
}

func TestHealthcheckIsStaffOnly(t *testing.T) {
	st, router, _ := testRouterWithMail(t)

	subscriber := testUser(t, st, auth.RoleSubscriber)
	moderator := testUser(t, st, auth.RoleModerator)

	if rec := call(t, router, http.MethodPost, "/api/v1/staff/healthcheck", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("guest status = %d, want 401", rec.Code)
	}
	if rec := call(t, router, http.MethodPost, "/api/v1/staff/healthcheck", "", sessionFor(t, st, subscriber)); rec.Code != http.StatusForbidden {
		t.Errorf("subscriber status = %d, want 403", rec.Code)
	}
	if rec := call(t, router, http.MethodPost, "/api/v1/staff/healthcheck", "", sessionFor(t, st, moderator)); rec.Code != http.StatusOK {
		t.Errorf("moderator status = %d, want 200", rec.Code)
	}
}

func TestHealthcheckSendsOneRealMessageAndPingsRedis(t *testing.T) {
	pinger := &healthPinger{}
	st, router, spy := testRouterWithOptions(t, func(opts *Options) {
		opts.HealthRedis = pinger
	})

	moderator := testUser(t, st, auth.RoleModerator)
	rec := call(t, router, http.MethodPost, "/api/v1/staff/healthcheck", "",
		sessionFor(t, st, moderator))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	report := decodeHealth(t, rec.Body.Bytes())
	if smtp := checkByID(t, report, "smtp"); smtp.State != healthcheck.Pass {
		t.Errorf("smtp = %+v, want pass", smtp)
	}
	if redis := checkByID(t, report, "redis"); redis.State != healthcheck.Pass {
		t.Errorf("redis = %+v, want pass", redis)
	}
	if pinger.calls != 1 {
		t.Errorf("ping calls = %d, want one", pinger.calls)
	}

	sent := spy.sent()
	if len(sent) != 1 {
		t.Fatalf("messages = %d, want one delivery test", len(sent))
	}
	if sent[0].to != moderator.Email {
		t.Errorf("to = %q, want the caller %q", sent[0].to, moderator.Email)
	}
	if !strings.Contains(sent[0].body, "healthcheck") {
		t.Errorf("body = %q, want the healthcheck template", sent[0].body)
	}
}

func TestHealthcheckReportsFailuresWithoutLeakingValues(t *testing.T) {
	pinger := &healthPinger{err: errors.New("connection refused")}
	st, router, _ := testRouterWithOptions(t, func(opts *Options) {
		opts.HealthMailer = &failingMail{err: errors.New("535 authentication failed")}
		opts.HealthRedis = pinger
	})

	t.Setenv("APP_KEY", "super-secret-value-that-must-not-leak")
	t.Setenv("REDIS_URL", "redis://:hunter2@cache:6379/0")

	admin := testUser(t, st, auth.RoleAdmin)
	rec := call(t, router, http.MethodPost, "/api/v1/staff/healthcheck", "",
		sessionFor(t, st, admin))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	report := decodeHealth(t, rec.Body.Bytes())
	if smtp := checkByID(t, report, "smtp"); smtp.State != healthcheck.Fail ||
		!strings.Contains(smtp.Detail, "authentication failed") {
		t.Errorf("smtp = %+v, want fail with the server answer", smtp)
	}
	if redis := checkByID(t, report, "redis"); redis.State != healthcheck.Fail ||
		!strings.Contains(redis.Detail, "connection refused") {
		t.Errorf("redis = %+v, want fail with the dial error", redis)
	}

	body := rec.Body.String()
	for _, secret := range []string{"super-secret-value-that-must-not-leak", "hunter2"} {
		if strings.Contains(body, secret) {
			t.Errorf("response carries the value of a variable: %s", body)
		}
	}
}
