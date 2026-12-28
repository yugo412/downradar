package healthcheck

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeSender struct {
	to      string
	subject string
	body    string
	err     error
}

func (f *fakeSender) Send(ctx context.Context, to, subject, body string) error {
	f.to = to
	f.subject = subject
	f.body = body
	return f.err
}

type fakePinger struct {
	calls int
	err   error
}

func (f *fakePinger) Ping(ctx context.Context) error {
	f.calls++
	return f.err
}

func TestSMTPCheckDeliversARealMessageToTheCaller(t *testing.T) {
	sender := &fakeSender{}

	check := SMTPCheck(context.Background(), sender, "ann@downradar.test", "Ann")

	if check.State != Pass {
		t.Fatalf("state = %q, want pass: %s", check.State, check.Detail)
	}
	if sender.to != "ann@downradar.test" {
		t.Errorf("to = %q, want the staff address", sender.to)
	}
	if !strings.Contains(sender.subject, "Healthcheck") {
		t.Errorf("subject = %q, want a healthcheck subject", sender.subject)
	}
	if !strings.Contains(sender.body, "Hello Ann") {
		t.Errorf("body = %q, want the staff member greeted by name", sender.body)
	}
	if !strings.Contains(check.Detail, "ann@downradar.test") {
		t.Errorf("detail = %q, want the address the message went to", check.Detail)
	}
}

func TestSMTPCheckReportsAMissingServerAndAFailedDelivery(t *testing.T) {
	missing := SMTPCheck(context.Background(), nil, "ann@downradar.test", "Ann")
	if missing.State != Fail || !strings.Contains(missing.Detail, "SMTP_ADDR") {
		t.Errorf("without a sender: %+v, want fail naming SMTP_ADDR", missing)
	}

	failed := SMTPCheck(context.Background(), &fakeSender{err: errors.New("dial tcp: connection refused")},
		"ann@downradar.test", "Ann")
	if failed.State != Fail {
		t.Fatalf("state = %q, want fail", failed.State)
	}
	if !strings.Contains(failed.Detail, "connection refused") {
		t.Errorf("detail = %q, want the delivery error", failed.Detail)
	}
}

func TestRedisCheckPingsAndReportsTheAnswer(t *testing.T) {
	pinger := &fakePinger{}
	check := RedisCheck(context.Background(), pinger)
	if check.State != Pass || pinger.calls != 1 {
		t.Fatalf("check = %+v, calls = %d, want one pass", check, pinger.calls)
	}

	down := RedisCheck(context.Background(), &fakePinger{err: errors.New("dial tcp: no route to host")})
	if down.State != Fail || !strings.Contains(down.Detail, "no route to host") {
		t.Errorf("check = %+v, want fail with the dial error", down)
	}

	missing := RedisCheck(context.Background(), nil)
	if missing.State != Fail || !strings.Contains(missing.Detail, "REDIS_URL") {
		t.Errorf("check = %+v, want fail naming REDIS_URL", missing)
	}
}

func TestEnvCheckListsNamesWithoutValues(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL": "postgres://user:secret@db/downradar",
		"REDIS_URL":    "redis://:secret@cache:6379/0",
		"APP_KEY":      "a-key-that-must-not-leak",
		"PUBLIC_URL":   "https://downradar.info",
		"SMTP_ADDR":    "smtp.example.com:587",
	}

	check, variables := EnvCheck(func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})

	if check.State != Fail {
		t.Fatalf("state = %q, want fail while required variables are missing", check.State)
	}
	if !strings.Contains(check.Detail, "INTERNAL_TOKEN") {
		t.Errorf("detail = %q, want the missing variable named", check.Detail)
	}

	byName := map[string]Variable{}
	for _, v := range variables {
		byName[v.Name] = v
		if strings.Contains(v.Name, "secret") || strings.Contains(v.Name, "a-key") {
			t.Errorf("variable list carries a value: %+v", v)
		}
	}
	if !byName["DATABASE_URL"].Set || !byName["DATABASE_URL"].Required {
		t.Errorf("DATABASE_URL = %+v, want set and required", byName["DATABASE_URL"])
	}
	if byName["OPENAI_API_KEY"].Set || byName["OPENAI_API_KEY"].Required {
		t.Errorf("OPENAI_API_KEY = %+v, want unset and optional", byName["OPENAI_API_KEY"])
	}
}

func TestEnvCheckPassesWhenEveryRequiredVariableIsSet(t *testing.T) {
	values := map[string]string{
		"DATABASE_URL":   "postgres://db",
		"REDIS_URL":      "redis://cache",
		"APP_KEY":        "key",
		"PUBLIC_URL":     "https://downradar.info",
		"INTERNAL_TOKEN": "token",
		"SMTP_ADDR":      "smtp.example.com:587",
	}

	check, _ := EnvCheck(func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})

	if check.State != Pass {
		t.Fatalf("state = %q, want pass: %s", check.State, check.Detail)
	}
}
