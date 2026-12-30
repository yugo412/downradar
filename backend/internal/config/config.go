package config

import (
	"os"
	"strconv"
	"time"
)

type Config struct {
	DatabaseURL             string
	RedisURL                string
	HTTPAddr                string
	ServicesFile            string
	PollConcurrency         int
	PollTick                time.Duration
	PollInterval            time.Duration
	ActiveInterval          time.Duration
	PollFailureThreshold    int
	PollFailureCounterTTL   time.Duration
	MonitorConcurrency      int
	MonitorTick             time.Duration
	RequestTimeout          time.Duration
	RateLimitPerMinute      int
	RateLimitBurst          int
	RateLimitWindow         time.Duration
	SuggestPerHour          int
	SuggestBurst            int
	SuggestWindow           time.Duration
	LoginPerHour            int
	LoginBurst              int
	LoginWindow             time.Duration
	LinkPerHour             int
	LinkBurst               int
	LinkWindow              time.Duration
	PasswordPerHour         int
	PasswordBurst           int
	PasswordWindow          time.Duration
	SessionCookie           string
	SessionTTL              time.Duration
	SessionCookieSecure     bool
	InternalToken           string
	RawPayloadDays          int
	RawPayloadMinInterval   time.Duration
	PollRunDays             int
	SMTPAddr                string
	SMTPUser                string
	SMTPPassword            string
	MailFrom                string
	TelegramAPIBase         string
	PublicURL               string
	GitHubClientID          string
	GitHubClientSecret      string
	GoogleClientID          string
	GoogleClientSecret      string
	SlackClientID           string
	SlackClientSecret       string
	DiscordClientID         string
	DiscordClientSecret     string
	ContactEmail            string
	AlertPerHour            int
	AlertBurst              int
	AlertWindow             time.Duration
	AlertTestPerHour        int
	AlertTestBurst          int
	AlertTestWindow         time.Duration
	AccountPerHour          int
	AccountBurst            int
	AccountWindow           time.Duration
	ContactPerHour          int
	ContactBurst            int
	ContactWindow           time.Duration
	AlertLimitPerSubscriber int
	MonitorLimitPerAccount  int
	MonitorComponentLimit   int
	AppKey                  string
	VAPIDPublicKey          string
	VAPIDPrivateKey         string
	VAPIDSubject            string
	AlertSendInterval       time.Duration
	SummaryEnabled          bool
	OpenAIAPIKey            string
	OpenAIModel             string
	OpenAIBaseURL           string
	OpenAITimeout           time.Duration
	LogLevel                string
}

func Load() Config {
	return Config{
		DatabaseURL:             env("DATABASE_URL", "postgres://downradar:downradar@localhost:5433/downradar?sslmode=disable"),
		RedisURL:                env("REDIS_URL", "redis://localhost:6380/0"),
		HTTPAddr:                env("HTTP_ADDR", ":8080"),
		ServicesFile:            env("SERVICES_FILE", "services.yaml"),
		PollConcurrency:         envInt("POLL_CONCURRENCY", 8),
		PollTick:                envDuration("POLL_TICK", 5*time.Second),
		PollInterval:            envDuration("POLL_INTERVAL", 15*time.Minute),
		ActiveInterval:          envDuration("ACTIVE_INTERVAL", 5*time.Minute),
		PollFailureThreshold:    envInt("POLL_FAILURE_THRESHOLD", 3),
		PollFailureCounterTTL:   envDuration("POLL_FAILURE_COUNTER_TTL", 48*time.Hour),
		MonitorConcurrency:      envInt("MONITOR_CONCURRENCY", 4),
		MonitorTick:             envDuration("MONITOR_TICK", 5*time.Second),
		RequestTimeout:          envDuration("REQUEST_TIMEOUT", 20*time.Second),
		RateLimitPerMinute:      envInt("RATE_LIMIT_PER_MINUTE", 120),
		RateLimitBurst:          envInt("RATE_LIMIT_BURST", 30),
		RateLimitWindow:         envDuration("RATE_LIMIT_WINDOW", time.Minute),
		SuggestPerHour:          envInt("SUGGEST_RATE_LIMIT_PER_HOUR", 6),
		SuggestBurst:            envInt("SUGGEST_RATE_LIMIT_BURST", 5),
		SuggestWindow:           envDuration("SUGGEST_RATE_LIMIT_WINDOW", time.Hour),
		LoginPerHour:            envInt("LOGIN_RATE_LIMIT_PER_HOUR", 20),
		LoginBurst:              envInt("LOGIN_RATE_LIMIT_BURST", 5),
		LoginWindow:             envDuration("LOGIN_RATE_LIMIT_WINDOW", time.Hour),
		LinkPerHour:             envInt("LINK_RATE_LIMIT_PER_HOUR", 6),
		LinkBurst:               envInt("LINK_RATE_LIMIT_BURST", 5),
		LinkWindow:              envDuration("LINK_RATE_LIMIT_WINDOW", time.Hour),
		PasswordPerHour:         envInt("PASSWORD_RATE_LIMIT_PER_HOUR", 20),
		PasswordBurst:           envInt("PASSWORD_RATE_LIMIT_BURST", 5),
		PasswordWindow:          envDuration("PASSWORD_RATE_LIMIT_WINDOW", time.Hour),
		SessionCookie:           env("SESSION_COOKIE", "dr_session"),
		SessionTTL:              envDuration("SESSION_TTL", 30*24*time.Hour),
		SessionCookieSecure:     envBool("SESSION_COOKIE_SECURE", true),
		InternalToken:           env("INTERNAL_TOKEN", ""),
		RawPayloadDays:          envInt("RAW_PAYLOAD_RETENTION_DAYS", 7),
		RawPayloadMinInterval:   envDuration("RAW_PAYLOAD_MIN_INTERVAL", time.Hour),
		PollRunDays:             envInt("POLL_RUN_RETENTION_DAYS", 30),
		SMTPAddr:                env("SMTP_ADDR", ""),
		SMTPUser:                env("SMTP_USER", ""),
		SMTPPassword:            env("SMTP_PASSWORD", ""),
		MailFrom:                env("MAIL_FROM", "DownRadar <alerts@downradar.info>"),
		TelegramAPIBase:         env("TELEGRAM_API_BASE", "https://api.telegram.org"),
		PublicURL:               env("PUBLIC_URL", "http://localhost:3000"),
		GitHubClientID:          env("GITHUB_CLIENT_ID", ""),
		GitHubClientSecret:      env("GITHUB_CLIENT_SECRET", ""),
		GoogleClientID:          env("GOOGLE_CLIENT_ID", ""),
		GoogleClientSecret:      env("GOOGLE_CLIENT_SECRET", ""),
		SlackClientID:           env("SLACK_CLIENT_ID", ""),
		SlackClientSecret:       env("SLACK_CLIENT_SECRET", ""),
		DiscordClientID:         env("DISCORD_CLIENT_ID", ""),
		DiscordClientSecret:     env("DISCORD_CLIENT_SECRET", ""),
		ContactEmail:            env("CONTACT_EMAIL", "support@downradar.info"),
		AlertPerHour:            envInt("ALERT_RATE_LIMIT_PER_HOUR", 6),
		AlertBurst:              envInt("ALERT_RATE_LIMIT_BURST", 5),
		AlertWindow:             envDuration("ALERT_RATE_LIMIT_WINDOW", time.Hour),
		AlertTestPerHour:        envInt("ALERT_TEST_RATE_LIMIT_PER_HOUR", 60),
		AlertTestBurst:          envInt("ALERT_TEST_RATE_LIMIT_BURST", 10),
		AlertTestWindow:         envDuration("ALERT_TEST_RATE_LIMIT_WINDOW", time.Hour),
		AlertLimitPerSubscriber: envInt("ALERT_LIMIT_PER_SUBSCRIBER", 10),
		MonitorLimitPerAccount:  envInt("MONITOR_LIMIT_PER_ACCOUNT", 5),
		MonitorComponentLimit:   envInt("MONITOR_COMPONENT_LIMIT", 10),
		AppKey:                  env("APP_KEY", ""),
		VAPIDPublicKey:          env("VAPID_PUBLIC_KEY", ""),
		VAPIDPrivateKey:         env("VAPID_PRIVATE_KEY", ""),
		VAPIDSubject:            env("VAPID_SUBJECT", "mailto:alerts@downradar.info"),
		AccountPerHour:          envInt("ACCOUNT_RATE_LIMIT_PER_HOUR", 5),
		AccountBurst:            envInt("ACCOUNT_RATE_LIMIT_BURST", 10),
		AccountWindow:           envDuration("ACCOUNT_RATE_LIMIT_WINDOW", time.Hour),
		ContactPerHour:          envInt("CONTACT_RATE_LIMIT_PER_HOUR", 6),
		ContactBurst:            envInt("CONTACT_RATE_LIMIT_BURST", 5),
		ContactWindow:           envDuration("CONTACT_RATE_LIMIT_WINDOW", time.Hour),
		AlertSendInterval:       envDuration("ALERT_SEND_INTERVAL", 30*time.Second),
		SummaryEnabled:          envBool("SUMMARY_ENABLED", true),
		OpenAIAPIKey:            env("OPENAI_API_KEY", ""),
		OpenAIModel:             env("OPENAI_MODEL", ""),
		OpenAIBaseURL:           env("OPENAI_BASE_URL", ""),
		OpenAITimeout:           envDuration("OPENAI_TIMEOUT", 0),
		LogLevel:                env("LOG_LEVEL", "info"),
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}
