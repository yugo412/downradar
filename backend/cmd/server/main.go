package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"downradar.info/backend/internal/account"
	_ "downradar.info/backend/internal/adapters/all"
	"downradar.info/backend/internal/catalog"
	"downradar.info/backend/internal/checks"
	"downradar.info/backend/internal/config"
	"downradar.info/backend/internal/contact"
	"downradar.info/backend/internal/discord"
	"downradar.info/backend/internal/failures"
	"downradar.info/backend/internal/healthcheck"
	"downradar.info/backend/internal/httpapi"
	"downradar.info/backend/internal/live"
	"downradar.info/backend/internal/mail"
	"downradar.info/backend/internal/monitors"
	"downradar.info/backend/internal/notify"
	"downradar.info/backend/internal/oauth"
	"downradar.info/backend/internal/outbound"
	"downradar.info/backend/internal/poller"
	"downradar.info/backend/internal/slack"
	"downradar.info/backend/internal/store"
	"downradar.info/backend/internal/summary"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := config.Load()

	level := slog.LevelInfo
	if cfg.LogLevel == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cat, err := catalog.Load(cfg.ServicesFile)
	if err != nil {
		return err
	}
	log.Info("profiles loaded",
		"profiles", len(cat.Profiles), "detect", len(cat.Detect), "file", cfg.ServicesFile)

	if cfg.SMTPAddr != "" && cfg.AppKey == "" {
		return errors.New("APP_KEY is required while alerts are enabled")
	}

	st, err := store.New(ctx, cfg.DatabaseURL, store.Options{
		RawPayloadMinInterval: cfg.RawPayloadMinInterval,
		DefaultPollInterval:   cfg.PollInterval,
		DefaultActiveInterval: cfg.ActiveInterval,
		DefaultLimits: map[string]int{
			store.LimitAlert:            cfg.AlertLimitPerSubscriber,
			store.LimitMonitor:          cfg.MonitorLimitPerAccount,
			store.LimitMonitorComponent: cfg.MonitorComponentLimit,
		},
		AppKey:           cfg.AppKey,
		DisableSummaries: !cfg.SummaryEnabled,
	})
	if err != nil {
		return err
	}
	defer st.Close()

	if err := st.Migrate(ctx); err != nil {
		return err
	}
	log.Info("migrations applied")

	// A bulk check is a background job. One left running by the previous
	// process cannot continue, so close it as interrupted; its unprocessed
	// services are still proposed and can be selected again.
	if interrupted, err := st.InterruptRunningBulkChecks(ctx); err != nil {
		return err
	} else if interrupted > 0 {
		log.Info("interrupted unfinished bulk check jobs", "count", interrupted)
	}

	if cfg.AppKey != "" {
		if err := st.SealLegacySettings(ctx); err != nil {
			return err
		}
		log.Info("channel settings sealed")
	}

	go func() {
		started := time.Now()
		if err := st.BackfillStatusRollups(ctx, 60, time.Now().UTC()); err != nil {
			if ctx.Err() == nil {
				log.Error("status rollup backfill failed", "error", err)
			}
			return
		}
		log.Info("status rollup backfill complete", "days", 60, "took", time.Since(started))
	}()

	redisClient := openRedis(ctx, cfg, log)
	if redisClient != nil {
		defer func() { _ = redisClient.Close() }()
	}

	// The healthcheck page dials the cache itself rather than reusing this
	// client, so a run made after Redis comes back can say so.
	var healthRedis healthcheck.Pinger
	if cfg.RedisURL != "" {
		healthRedis = healthcheck.Redis{URL: cfg.RedisURL}
	}

	p := poller.New(st, cat, cfg.PollConcurrency, cfg.PollTick, log)
	p.WithFailureTracker(newFailureTracker(cfg, redisClient, log))

	// One feed per process carries every polling result to the pages that are
	// open. The hub only fans out what the pollers publish; a database write and
	// the event that follows it are separate steps and the page re-reads its
	// rows either way, so a missed event costs freshness, not correctness.
	liveHub := live.New(log)
	p.WithLive(liveHub)
	// Every notice path (poller, notifier, admin broadcast) goes through the
	// store, so the hook here tells the affected accounts' open sockets that
	// their feed changed without carrying any private content.
	st.OnNotificationCreated(func(ev store.NotificationCreated) {
		liveHub.PublishNotification(ev.ID, ev.UserIDs)
	})
	if summaries := newSummaryGenerator(cfg, st, log); summaries != nil {
		p.WithSummarizer(summaries)
		go summaries.Run(ctx)
		log.Info("generated summaries are on", "model", cfg.OpenAIModel)
	} else if !cfg.SummaryEnabled {
		log.Info("generated summaries are off: SUMMARY_ENABLED is false")
	} else {
		log.Warn("generated summaries are off: OPENAI_API_KEY, OPENAI_MODEL, OPENAI_BASE_URL and OPENAI_TIMEOUT must all be set")
	}
	go p.Run(ctx)

	monitorChecks := checks.DefaultRegistry(outbound.NewClient(outbound.Options{}))
	monitorRunner := monitors.New(st, monitorChecks, cfg.MonitorConcurrency, cfg.MonitorTick, log)
	monitorRunner.WithLive(liveHub)
	go monitorRunner.Run(ctx)

	var accountMailer *account.Mailer
	var contactMailer *contact.Mailer
	var notifier *notify.Notifier
	var healthMailer healthcheck.Sender
	if cfg.SMTPAddr != "" {
		sender := mail.NewSMTP(cfg.SMTPAddr, cfg.MailFrom, cfg.SMTPUser, cfg.SMTPPassword, 0)
		healthMailer = sender
		accountMailer = account.New(sender, cfg.PublicURL)
		contactMailer = contact.New(sender, cfg.ContactEmail)

		notifier = notify.New(st, sender, cfg.PublicURL, cfg.AlertSendInterval, log).
			WithTelegram(cfg.TelegramAPIBase).
			WithVAPID(cfg.VAPIDPublicKey, cfg.VAPIDPrivateKey, cfg.VAPIDSubject)
		if notifier.PushEnabled() {
			log.Info("web push is on", "subject", cfg.VAPIDSubject)
		} else {
			log.Warn("web push is off: VAPID_PUBLIC_KEY and VAPID_PRIVATE_KEY must both be set")
		}
		go notifier.Run(ctx)
	} else {
		log.Warn("mail is off: SMTP_ADDR is not set, so no email is sent, alerts cannot be subscribed to, the contact form is refused, and no account can be made from the site")
	}

	go runCron(ctx, st, cfg, log, liveHub)

	// Signing in with a provider is off until both halves of its credentials are
	// set, the way mail is off without SMTP_ADDR: the screens do not offer the
	// button and the routes say the provider is not configured.
	providers := map[string]oauth.Provider{}
	if cfg.GitHubClientID != "" && cfg.GitHubClientSecret != "" {
		providers["github"] = oauth.NewGitHub(cfg.GitHubClientID, cfg.GitHubClientSecret)
	} else {
		log.Warn("sign in with github is off: GITHUB_CLIENT_ID or GITHUB_CLIENT_SECRET is not set")
	}
	if cfg.GoogleClientID != "" && cfg.GoogleClientSecret != "" {
		providers["google"] = oauth.NewGoogle(cfg.GoogleClientID, cfg.GoogleClientSecret)
	} else {
		log.Warn("sign in with google is off: GOOGLE_CLIENT_ID or GOOGLE_CLIENT_SECRET is not set")
	}

	// Adding a Slack channel in one click is the site's own Slack app. Without
	// both halves of its credentials the page keeps the manual webhook path and
	// does not offer the button.
	var slackApp *slack.App
	if cfg.SlackClientID != "" && cfg.SlackClientSecret != "" {
		slackApp = slack.NewApp(cfg.SlackClientID, cfg.SlackClientSecret)
	} else {
		log.Warn("adding to slack is off: SLACK_CLIENT_ID or SLACK_CLIENT_SECRET is not set")
	}

	// Adding a Discord channel in one click is the site's own Discord app. The
	// webhook.incoming scope makes a channel webhook, so no bot is installed.
	var discordApp *discord.App
	if cfg.DiscordClientID != "" && cfg.DiscordClientSecret != "" {
		discordApp = discord.NewApp(cfg.DiscordClientID, cfg.DiscordClientSecret)
	} else {
		log.Warn("adding to discord is off: DISCORD_CLIENT_ID or DISCORD_CLIENT_SECRET is not set")
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpapi.NewRouter(st, log, httpapi.Options{
			RateLimitPerMinute:      cfg.RateLimitPerMinute,
			RateLimitBurst:          cfg.RateLimitBurst,
			RateLimitWindow:         cfg.RateLimitWindow,
			SuggestPerHour:          cfg.SuggestPerHour,
			SuggestBurst:            cfg.SuggestBurst,
			SuggestWindow:           cfg.SuggestWindow,
			AlertPerHour:            cfg.AlertPerHour,
			AlertBurst:              cfg.AlertBurst,
			AlertWindow:             cfg.AlertWindow,
			AlertTestPerHour:        cfg.AlertTestPerHour,
			AlertTestBurst:          cfg.AlertTestBurst,
			AlertTestWindow:         cfg.AlertTestWindow,
			AlertLimitPerSubscriber: cfg.AlertLimitPerSubscriber,
			AccountPerHour:          cfg.AccountPerHour,
			AccountBurst:            cfg.AccountBurst,
			AccountWindow:           cfg.AccountWindow,
			ContactPerHour:          cfg.ContactPerHour,
			ContactBurst:            cfg.ContactBurst,
			ContactWindow:           cfg.ContactWindow,
			LoginPerHour:            cfg.LoginPerHour,
			LoginBurst:              cfg.LoginBurst,
			LoginWindow:             cfg.LoginWindow,
			LinkPerHour:             cfg.LinkPerHour,
			LinkBurst:               cfg.LinkBurst,
			LinkWindow:              cfg.LinkWindow,
			PasswordPerHour:         cfg.PasswordPerHour,
			PasswordBurst:           cfg.PasswordBurst,
			PasswordWindow:          cfg.PasswordWindow,
			InternalToken:           cfg.InternalToken,
			Redis:                   redisClient,
			Catalog:                 cat,
			AccountMailer:           accountMailer,
			ContactMailer:           contactMailer,
			Notifier:                notifier,
			Live:                    liveHub,
			SessionCookie:           cfg.SessionCookie,
			SessionTTL:              cfg.SessionTTL,
			SessionCookieSecure:     cfg.SessionCookieSecure,
			Providers:               providers,
			Slack:                   slackApp,
			Discord:                 discordApp,
			PublicURL:               cfg.PublicURL,
			HealthMailer:            healthMailer,
			HealthRedis:             healthRedis,
			AlertsEnabled:           cfg.SMTPAddr != "",
			// Telegram is offered only while the sender loop above can drain what
			// it writes: a chat accepted but never sent is what the site refuses.
			// The bot is the subscriber's, so nothing about it is configured here.
			TelegramEnabled: cfg.SMTPAddr != "",
			// Web Push needs the sender loop and stable VAPID keys. Missing keys
			// leave the channel unoffered rather than failing at send time.
			PushEnabled:   cfg.SMTPAddr != "" && notifier != nil && notifier.PushEnabled(),
			PushPublicKey: cfg.VAPIDPublicKey,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("http api listening", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info("shutdown signal received, stopping gracefully")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func newSummaryGenerator(cfg config.Config, st *store.Store, log *slog.Logger) *summary.Generator {
	if !cfg.SummaryEnabled || !summaryConfigured(cfg) {
		return nil
	}
	return summary.New(st, summary.Config{
		APIKey:  cfg.OpenAIAPIKey,
		BaseURL: cfg.OpenAIBaseURL,
		Model:   cfg.OpenAIModel,
		Timeout: cfg.OpenAITimeout,
	}, log)
}

func summaryConfigured(cfg config.Config) bool {
	return cfg.OpenAIAPIKey != "" &&
		cfg.OpenAIModel != "" &&
		cfg.OpenAIBaseURL != "" &&
		cfg.OpenAITimeout > 0
}

// openRedis dials the service named by REDIS_URL and checks that it answers.
// Redis holds ephemeral state, so the api still starts without it and the
// caller gets nil rather than a failed start.
func openRedis(ctx context.Context, cfg config.Config, log *slog.Logger) *redis.Client {
	if cfg.RedisURL == "" {
		log.Warn("redis is off: REDIS_URL is not set")
		return nil
	}
	opts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		log.Warn("redis is off: REDIS_URL is invalid", "error", err)
		return nil
	}
	opts.DialTimeout = 2 * time.Second
	opts.ReadTimeout = time.Second
	opts.WriteTimeout = time.Second
	client := redis.NewClient(opts)

	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		log.Warn("redis did not answer", "addr", opts.Addr, "error", err)
		_ = client.Close()
		return nil
	}
	log.Info("redis connected", "addr", opts.Addr)
	return client
}

// newFailureTracker prefers Redis so the streak survives a restart, and keeps
// the same threshold in memory when Redis is not configured or not answering.
func newFailureTracker(cfg config.Config, client *redis.Client, log *slog.Logger) failures.Tracker {
	memory := failures.NewMemory(cfg.PollFailureThreshold, cfg.PollFailureCounterTTL)
	if client == nil {
		log.Warn("redis is off, so consecutive poll failures are counted in memory")
		return memory
	}
	redisTracker := failures.NewRedis(client, failures.RedisOptions{
		Threshold: cfg.PollFailureThreshold,
		TTL:       cfg.PollFailureCounterTTL,
	})
	return failures.NewFallback(redisTracker, memory, log)
}
