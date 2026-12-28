// Package healthcheck runs the live checks behind the staff tools page: one real
// test message over SMTP, a ping of the cache the api keeps shared state in, and
// a reading of which variables the deployment sets. A value never leaves this
// package, only whether one is there.
package healthcheck

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"downradar.info/backend/internal/mail"
)

// State is what one check found. Both are results of a run, not errors the page
// failed on: a down dependency is the answer somebody opened the page for.
type State string

const (
	Pass State = "pass"
	Fail State = "fail"
)

// Check is one card on the page: what was tried, whether it worked, and the
// sentence under it.
type Check struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	State  State  `json:"state"`
	Detail string `json:"detail"`
}

// Variable is one environment variable, named and never read out. Required
// means the site cannot do its job without it; the rest switch a feature on.
type Variable struct {
	Name     string `json:"name"`
	Group    string `json:"group"`
	Required bool   `json:"required"`
	Set      bool   `json:"set"`
}

// Report is one run of the page. The variables travel beside the checks so the
// list can be grouped without asking the api a second time.
type Report struct {
	RanAt     time.Time  `json:"ranAt"`
	Checks    []Check    `json:"checks"`
	Variables []Variable `json:"variables"`
}

// Sender delivers one message. The SMTP transport is the real one; tests pass a
// fake, so a delivery can be checked without a server.
type Sender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// Pinger answers whether the cache is reachable. The real one dials REDIS_URL;
// tests pass a fake.
type Pinger interface {
	Ping(ctx context.Context) error
}

// SMTPCheck delivers one real message to the address of the staff member who
// ran the check, which proves the connection and the credentials in one go. A
// nil sender is a missing SMTP_ADDR rather than a broken page.
func SMTPCheck(ctx context.Context, sender Sender, to, name string) Check {
	check := Check{ID: "smtp", Label: "SMTP"}

	if sender == nil {
		check.State = Fail
		check.Detail = "SMTP_ADDR is not set, so the site sends no mail."
		return check
	}

	body, err := mail.Render("healthcheck", struct{ Name string }{Name: name})
	if err != nil {
		check.State = Fail
		check.Detail = "The test message could not be written: " + err.Error()
		return check
	}

	if err := sender.Send(ctx, to, "Healthcheck: SMTP delivery test", body); err != nil {
		check.State = Fail
		check.Detail = "The test message could not be delivered: " + err.Error()
		return check
	}

	check.State = Pass
	check.Detail = "A test message was delivered to " + to + "."
	return check
}

// RedisCheck pings the cache with a deadline of its own: one that does not
// answer soon is down as far as somebody waiting on the page is concerned.
func RedisCheck(ctx context.Context, pinger Pinger) Check {
	check := Check{ID: "redis", Label: "Redis"}

	if pinger == nil {
		check.State = Fail
		check.Detail = "REDIS_URL is not set, so shared counters fall back to memory."
		return check
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	if err := pinger.Ping(ctx); err != nil {
		check.State = Fail
		check.Detail = "Redis did not answer: " + err.Error()
		return check
	}

	check.State = Pass
	check.Detail = "Redis answered PING."
	return check
}

// Redis dials the address the deployment gave on every run, so a check made
// after the cache comes back says so even when the api started without it.
type Redis struct {
	URL string
}

func (r Redis) Ping(ctx context.Context) error {
	opts, err := redis.ParseURL(r.URL)
	if err != nil {
		// The address may carry a password, so the parse error is not repeated.
		return errors.New("REDIS_URL is not a valid address")
	}
	opts.DialTimeout = 2 * time.Second
	opts.ReadTimeout = 2 * time.Second
	opts.WriteTimeout = 2 * time.Second

	client := redis.NewClient(opts)
	defer func() { _ = client.Close() }()

	return client.Ping(ctx).Err()
}

// EnvCheck reads the variables the site knows and reports whether each is set.
// It is given a lookup rather than reading the environment itself, so a test can
// describe a deployment without changing its own.
func EnvCheck(lookup func(string) (string, bool)) (Check, []Variable) {
	variables := make([]Variable, 0, len(knownVariables))
	missing := make([]string, 0, 4)

	for _, known := range knownVariables {
		value, ok := lookup(known.name)
		set := ok && strings.TrimSpace(value) != ""
		variables = append(variables, Variable{
			Name:     known.name,
			Group:    known.group,
			Required: known.required,
			Set:      set,
		})
		if known.required && !set {
			missing = append(missing, known.name)
		}
	}

	check := Check{ID: "env", Label: "Environment"}
	if len(missing) == 0 {
		check.State = Pass
		check.Detail = "Every required variable is set."
		return check, variables
	}

	check.State = Fail
	check.Detail = "Required and missing: " + strings.Join(missing, ", ") + "."
	return check, variables
}

// knownVariable is one entry of the list, in the order the page shows it.
type knownVariable struct {
	name     string
	group    string
	required bool
}

// The variables a deployment is judged on, grouped by what they turn on. Rate
// limits and polling cadence keep their defaults and are left out rather than
// filling the page with knobs nobody looks for here.
var knownVariables = []knownVariable{
	{"DATABASE_URL", "Core", true},
	{"REDIS_URL", "Core", true},
	{"APP_KEY", "Core", true},
	{"PUBLIC_URL", "Core", true},
	{"INTERNAL_TOKEN", "Core", true},
	{"SESSION_COOKIE", "Core", false},
	{"SESSION_COOKIE_SECURE", "Core", false},
	{"LOG_LEVEL", "Core", false},

	{"SMTP_ADDR", "Mail", true},
	{"SMTP_USER", "Mail", false},
	{"SMTP_PASSWORD", "Mail", false},
	{"MAIL_FROM", "Mail", false},
	{"CONTACT_EMAIL", "Mail", false},

	{"GITHUB_CLIENT_ID", "Sign in", false},
	{"GITHUB_CLIENT_SECRET", "Sign in", false},
	{"GOOGLE_CLIENT_ID", "Sign in", false},
	{"GOOGLE_CLIENT_SECRET", "Sign in", false},

	{"SLACK_CLIENT_ID", "Channels", false},
	{"SLACK_CLIENT_SECRET", "Channels", false},
	{"DISCORD_CLIENT_ID", "Channels", false},
	{"DISCORD_CLIENT_SECRET", "Channels", false},
	{"TELEGRAM_API_BASE", "Channels", false},

	{"ALERT_SEND_INTERVAL", "Alerts", false},
	{"ALERT_LIMIT_PER_SUBSCRIBER", "Alerts", false},

	{"SUMMARY_ENABLED", "Summaries", false},
	{"OPENAI_API_KEY", "Summaries", false},
	{"OPENAI_MODEL", "Summaries", false},
	{"OPENAI_BASE_URL", "Summaries", false},
	{"OPENAI_TIMEOUT", "Summaries", false},

	{"POLL_INTERVAL", "Polling", false},
	{"ACTIVE_INTERVAL", "Polling", false},
	{"POLL_CONCURRENCY", "Polling", false},
}
