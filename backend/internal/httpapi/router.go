package httpapi

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"

	"downradar.info/backend/internal/account"
	"downradar.info/backend/internal/auth"
	"downradar.info/backend/internal/catalog"
	"downradar.info/backend/internal/contact"
	"downradar.info/backend/internal/detect"
	"downradar.info/backend/internal/healthcheck"
	"downradar.info/backend/internal/live"
	statusmcp "downradar.info/backend/internal/mcp"
	"downradar.info/backend/internal/notify"
	"downradar.info/backend/internal/oauth"
	"downradar.info/backend/internal/store"
)

type handlers struct {
	store           *store.Store
	log             *slog.Logger
	catalog         catalog.Catalog
	detector        *detect.Detector
	accountMailer   *account.Mailer
	contactMailer   *contact.Mailer
	notifier        *notify.Notifier
	live            *live.Hub
	providers       map[string]oauth.Provider
	slack           SlackApp
	discord         DiscordApp
	publicURL       string
	limiter         limiter
	readLimiter     *limitSpec
	suggestLimiter  *limitSpec
	alertLimiter    *limitSpec
	testLimiter     *limitSpec
	accountLimiter  *limitSpec
	contactLimiter  *limitSpec
	loginLimiter    *limitSpec
	linkLimiter     *limitSpec
	passwordLimiter *limitSpec
	internalToken   string
	sessionCookie   string
	sessionTTL      time.Duration
	sessionSecure   bool
	alertsEnabled   bool
	telegramEnabled bool
	pushEnabled     bool
	pushPublicKey   string
	healthMailer    healthcheck.Sender
	healthRedis     healthcheck.Pinger
	alertLimit      int
	dummyHash       string
	// detectionTimeout bounds one profile-detection run, and bulkWorkers is the
	// size of the worker pool a bulk check job starts. Both have production
	// defaults; tests may lower them.
	detectionTimeout time.Duration
	bulkWorkers      int
}

type Options struct {
	RateLimitPerMinute      int
	RateLimitBurst          int
	RateLimitWindow         time.Duration
	SuggestPerHour          int
	SuggestBurst            int
	SuggestWindow           time.Duration
	AlertPerHour            int
	AlertBurst              int
	AlertWindow             time.Duration
	AlertTestPerHour        int
	AlertTestBurst          int
	AlertTestWindow         time.Duration
	AlertLimitPerSubscriber int
	AccountPerHour          int
	AccountBurst            int
	AccountWindow           time.Duration
	ContactPerHour          int
	ContactBurst            int
	ContactWindow           time.Duration
	LoginPerHour            int
	LoginBurst              int
	LoginWindow             time.Duration
	LinkPerHour             int
	LinkBurst               int
	LinkWindow              time.Duration
	PasswordPerHour         int
	PasswordBurst           int
	PasswordWindow          time.Duration
	InternalToken           string
	Catalog                 catalog.Catalog
	// DetectionBudget overrides the per-page detection budget, and
	// BulkCheckWorkers overrides the bulk check worker pool size, for tests.
	DetectionBudget  time.Duration
	BulkCheckWorkers int
	AccountMailer    *account.Mailer
	ContactMailer    *contact.Mailer
	Notifier         *notify.Notifier
	// Live is the feed the pollers publish to. Without a hub the route answers
	// 503 and the pages keep their refresh control.
	Live                *live.Hub
	SessionCookie       string
	SessionTTL          time.Duration
	SessionCookieSecure bool
	AlertsEnabled       bool
	TelegramEnabled     bool
	PushEnabled         bool
	PushPublicKey       string
	// HealthMailer sends the one real delivery the staff healthcheck page
	// tries. It is the SMTP transport the rest of the site uses; nil means
	// SMTP_ADDR is not set, which the check reports as a failure.
	HealthMailer healthcheck.Sender
	// HealthRedis is the cache the api requires. The check dials it on every
	// run; nil means REDIS_URL is not set.
	HealthRedis healthcheck.Pinger
	// Providers is every sign in this deployment has credentials for, keyed by
	// route name. An empty map is a site with no provider sign in, the default.
	// PublicURL is the site's own address, what the provider sends the browser back to.
	Providers map[string]oauth.Provider
	// Redis is the shared store for rate limit counters. Nil or an unavailable
	// server falls back to the in-memory limiter.
	Redis redis.UniversalClient
	// Slack and Discord are the site's own apps, which are what the one click
	// installs use. Without them the page keeps the manual webhook path and does
	// not offer the button.
	Slack     SlackApp
	Discord   DiscordApp
	PublicURL string
}

func NewRouter(st *store.Store, log *slog.Logger, opts Options) http.Handler {
	testBurst := opts.AlertTestBurst
	if testBurst <= 0 {
		testBurst = 10
	}

	rateLimiter := limiter(newMemoryLimiter())
	if opts.Redis != nil {
		rateLimiter = newFallbackLimiter(&redisLimiter{client: opts.Redis}, newMemoryLimiter(), log)
	}

	window := func(value, fallback time.Duration) time.Duration {
		if value <= 0 {
			return fallback
		}
		return value
	}

	cookieName := opts.SessionCookie
	if cookieName == "" {
		cookieName = "dr_session"
	}
	sessionTTL := opts.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = 30 * 24 * time.Hour
	}

	// A subscriber may keep a handful of alerts; guests get one and staff are not
	// capped. Zero means the default rather than no limit, the same way the rate
	// limits above read it.
	alertLimit := opts.AlertLimitPerSubscriber
	if alertLimit <= 0 {
		alertLimit = 10
	}

	// A provider sends the browser back to an address that is registered with
	// it, so the site's own public address has to be known here and not only by
	// the mailer. The default is the dev site.
	publicURL := opts.PublicURL
	if publicURL == "" {
		publicURL = "http://localhost:3000"
	}

	detectBudget := opts.DetectionBudget
	if detectBudget <= 0 {
		detectBudget = detectionBudget
	}
	workers := opts.BulkCheckWorkers
	if workers <= 0 {
		workers = bulkCheckWorkers
	}

	h := &handlers{
		store:            st,
		log:              log,
		catalog:          opts.Catalog,
		detector:         detect.New(opts.Catalog),
		accountMailer:    opts.AccountMailer,
		contactMailer:    opts.ContactMailer,
		notifier:         opts.Notifier,
		live:             opts.Live,
		providers:        opts.Providers,
		slack:            opts.Slack,
		discord:          opts.Discord,
		publicURL:        publicURL,
		limiter:          rateLimiter,
		readLimiter:      newLimitSpec("read", opts.RateLimitPerMinute, opts.RateLimitBurst, window(opts.RateLimitWindow, time.Minute)),
		suggestLimiter:   newLimitSpec("suggest", opts.SuggestPerHour, opts.SuggestBurst, window(opts.SuggestWindow, time.Hour)),
		alertLimiter:     newLimitSpec("alert", opts.AlertPerHour, opts.AlertBurst, window(opts.AlertWindow, time.Hour)),
		testLimiter:      newLimitSpec("alert-test", opts.AlertTestPerHour, testBurst, window(opts.AlertTestWindow, time.Hour)),
		accountLimiter:   newLimitSpec("account", opts.AccountPerHour, opts.AccountBurst, window(opts.AccountWindow, time.Hour)),
		contactLimiter:   newLimitSpec("contact", opts.ContactPerHour, opts.ContactBurst, window(opts.ContactWindow, time.Hour)),
		loginLimiter:     newLimitSpec("login", opts.LoginPerHour, opts.LoginBurst, window(opts.LoginWindow, time.Hour)),
		linkLimiter:      newLimitSpec("link", opts.LinkPerHour, opts.LinkBurst, window(opts.LinkWindow, time.Hour)),
		passwordLimiter:  newLimitSpec("password", opts.PasswordPerHour, opts.PasswordBurst, window(opts.PasswordWindow, time.Hour)),
		internalToken:    opts.InternalToken,
		sessionCookie:    cookieName,
		sessionTTL:       sessionTTL,
		sessionSecure:    opts.SessionCookieSecure,
		alertsEnabled:    opts.AlertsEnabled,
		telegramEnabled:  opts.TelegramEnabled,
		pushEnabled:      opts.PushEnabled,
		pushPublicKey:    opts.PushPublicKey,
		healthMailer:     opts.HealthMailer,
		healthRedis:      opts.HealthRedis,
		alertLimit:       alertLimit,
		dummyHash:        auth.DummyHash(),
		detectionTimeout: detectBudget,
		bulkWorkers:      workers,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.health)
	mux.HandleFunc("GET /api/v1/stats", h.stats)

	// The live feed is one long-lived socket per page, not a stream of requests,
	// so it is outside the read budget. The hub's own cap is what protects the
	// process, and a page that is refused keeps its refresh control.
	mux.HandleFunc("GET /api/v1/live", h.liveEndpoint)

	// MCP is the public catalogue under another shape. It shares the read budget
	// and is deliberately not exempted for the site's own proxy: the caller's
	// address travels with the request, so each connector gets its own bucket.
	mux.HandleFunc("/api/v1/mcp", h.mcpEndpoint(statusmcp.NewHTTPHandler(st, log)))
	mux.HandleFunc("GET /api/v1/vendors", h.publicRead(h.listVendors))
	mux.HandleFunc("OPTIONS /api/v1/vendors", h.publicRead(h.listVendors))
	mux.HandleFunc("GET /api/v1/home", h.publicRead(h.home))
	mux.HandleFunc("GET /api/v1/vendors/{slug}", h.publicRead(h.getVendor))
	mux.HandleFunc("OPTIONS /api/v1/vendors/{slug}", h.publicRead(h.getVendor))
	mux.HandleFunc("GET /api/v1/vendors/{slug}/component-history", h.publicRead(h.componentHistory))
	mux.HandleFunc("GET /api/v1/vendors/{slug}/component-histories", h.publicRead(h.componentHistories))
	mux.HandleFunc("GET /api/v1/vendors/{slug}/status-history", h.publicRead(h.statusHistory))
	mux.HandleFunc("GET /api/v1/vendors/{slug}/component-statuses", h.publicRead(h.componentStatuses))
	// A group is a page a service links to, so it reads in public. Only staff
	// may change one; those routes sit with the other staff endpoints.
	mux.HandleFunc("GET /api/v1/groups", h.publicRead(h.listGroups))
	mux.HandleFunc("GET /api/v1/groups/{slug}", h.publicRead(h.getGroup))
	mux.HandleFunc("OPTIONS /api/v1/groups/{slug}", h.publicRead(h.getGroup))
	mux.HandleFunc("GET /api/v1/changes", h.publicRead(h.recentChanges))
	mux.HandleFunc("OPTIONS /api/v1/changes", h.publicRead(h.recentChanges))
	mux.HandleFunc("POST /api/v1/suggest", h.publicWrite(h.suggest))
	mux.HandleFunc("OPTIONS /api/v1/suggest", h.publicWrite(h.suggest))
	mux.HandleFunc("POST /api/v1/contact", h.publicContact(h.contact))
	mux.HandleFunc("OPTIONS /api/v1/contact", h.publicContact(h.contact))

	// Alerts need no account, so they are public like the catalogue. The bell on
	// a vendor page writes one; the two token endpoints are what the unsubscribe
	// link in the email footer reaches.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts", h.publicAlert(h.subscribeAlert))
	mux.HandleFunc("OPTIONS /api/v1/vendors/{slug}/alerts", h.publicAlert(h.subscribeAlert))
	// A guest push channel is managed with the token from its alert link; these
	// public routes let the browser list, add, remove and test its devices.
	mux.HandleFunc("GET /api/v1/push/guest/{token}/devices", h.publicRead(h.listChannelPushDevices))
	mux.HandleFunc("POST /api/v1/push/guest/{token}/devices", h.publicRead(h.registerChannelPushDevice))
	mux.HandleFunc("DELETE /api/v1/push/guest/{token}/devices/{id}", h.publicRead(h.deleteChannelPushDevice))
	mux.HandleFunc("DELETE /api/v1/push/guest/{token}/devices", h.publicRead(h.deleteChannelPushDeviceByEndpoint))
	mux.HandleFunc("POST /api/v1/push/guest/{token}/test", h.publicRead(h.testChannelPush))
	mux.HandleFunc("GET /api/v1/alerts/{token}", h.publicRead(h.getAlert))
	mux.HandleFunc("DELETE /api/v1/alerts/{token}", h.publicRead(h.unsubscribeAlert))
	mux.HandleFunc("PATCH /api/v1/alerts/{token}", h.publicRead(h.pauseAlert))
	mux.HandleFunc("OPTIONS /api/v1/alerts/{token}", h.publicRead(h.getAlert))

	// The same path for somebody signed in: the bell reads whether an alert is
	// already here, and the modal's button stops it. Both answer for one session
	// only, so neither is cacheable.
	mux.HandleFunc("GET /api/v1/vendors/{slug}/alert", h.publicRead(h.guestAlert))
	mux.HandleFunc("GET /api/v1/vendors/{slug}/alerts", h.requireAuth(h.getUserAlert))
	mux.HandleFunc("DELETE /api/v1/vendors/{slug}/alerts", h.requireAuth(h.deleteUserAlert))

	// A webhook calls somebody else's end, so the page lets them try it with what
	// the page holds rather than what was saved, and shows the answer. Tests have
	// their own budget: a setup screen is expected to be tried more than once.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"You have tried that webhook several times already, please try again later",
			h.testWebhook)))

	// A message to a chat is tried the same way, against the same test budget: it
	// is a message to somebody else's end either way.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/telegram/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"You have tried that chat several times already, please try again later",
			h.testTelegram)))

	// A message to a Slack channel is tried against the same test budget: it is a
	// message to somebody else's end either way.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/slack/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"You have tried that Slack channel several times already, please try again later",
			h.testSlack)))

	// A message to a Discord channel is tried against the same test budget.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/discord/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"You have tried that Discord channel several times already, please try again later",
			h.testDiscord)))

	// A card to a Teams channel is tried against the same test budget.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/teams/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"You have tried that Teams channel several times already, please try again later",
			h.testTeams)))

	// A message to a Lark group is tried against the same test budget.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/lark/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"You have tried that Lark group several times already, please try again later",
			h.testLark)))

	// A notification to an ntfy topic is tried against the same test budget.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/ntfy/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"you have tried that ntfy topic several times already, please try again later",
			h.testNtfy)))

	// Web Push devices belong to the account and are listed and removed from the
	// account's own screens. The test button sends one made-up change to the
	// current device against the same test budget as the other channels.
	mux.HandleFunc("GET /api/v1/push/devices", h.requireAuth(h.listPushDevices))
	mux.HandleFunc("POST /api/v1/push/devices", h.requireAuth(h.registerPushDevice))
	mux.HandleFunc("DELETE /api/v1/push/devices/{id}", h.requireAuth(h.deletePushDevice))
	mux.HandleFunc("DELETE /api/v1/push/devices", h.requireAuth(h.deletePushDeviceByEndpoint))
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/push/test",
		h.requireAuth(h.limitedAccount(h.testLimiter, false,
			"you have tried push notifications several times already, please try again later",
			h.testPush)))

	// Installing the site's Slack app is a navigation, not a call: the browser
	// leaves for Slack and comes back to a fixed address the app has registered.
	// The alert travels in a cookie beside the state, so the callback need not name a vendor.
	mux.HandleFunc("GET /api/v1/vendors/{slug}/alerts/slack/connect",
		h.requireAuth(h.slackConnect))
	mux.HandleFunc("GET /api/v1/slack/callback", h.slackCallback)

	// Installing the site's Discord app follows the same shape, with Discord's
	// webhook.incoming scope making the channel's incoming webhook.
	mux.HandleFunc("GET /api/v1/vendors/{slug}/alerts/discord/connect",
		h.requireAuth(h.discordConnect))
	mux.HandleFunc("GET /api/v1/discord/callback", h.discordCallback)

	// Stopping one way without taking away what it was told, which is how a
	// subscriber makes one of them quiet for a while.
	mux.HandleFunc("POST /api/v1/vendors/{slug}/alerts/pause", h.requireAuth(h.setAlertChannelPaused))

	// The account screen lists everything one person asked to be told about and
	// lets them pause, resume, end or remove it. {id} is the row's own id rather
	// than the token, because the session proves it is theirs.
	mux.HandleFunc("GET /api/v1/auth/alerts", h.requireAuth(h.listUserAlerts))
	mux.HandleFunc("PATCH /api/v1/auth/alerts/{id}", h.requireAuth(h.setUserAlertState))
	mux.HandleFunc("DELETE /api/v1/auth/alerts/{id}", h.requireAuth(h.deleteUserAlertRow))

	// One feed for staff notices and the status changes an account's alerts
	// produce. The feed and its read state belong to the signed in account.
	mux.HandleFunc("GET /api/v1/notifications/stream", h.notificationsStream)
	mux.HandleFunc("GET /api/v1/notifications", h.requireAuth(h.listNotifications))
	mux.HandleFunc("GET /api/v1/notifications/unread", h.requireAuth(h.unreadNotifications))
	mux.HandleFunc("PATCH /api/v1/notifications/{id}", h.requireAuth(h.setNotificationRead))
	mux.HandleFunc("DELETE /api/v1/notifications/{id}", h.requireAuth(h.deleteNotification))
	mux.HandleFunc("POST /api/v1/notifications/read", h.requireAuth(h.markNotificationsRead))
	mux.HandleFunc("DELETE /api/v1/notifications", h.requireAuth(h.clearNotifications))

	// Staff see every alert here, guests included. It is a read only view: there
	// is no route to pause, edit or delete another subscriber's alert.
	mux.HandleFunc("GET /api/v1/staff/alerts", h.requireStaff(h.listStaffAlerts))

	// The profiles page reads what services.yaml declares and how many services
	// run on each profile. Staff only: the picker itself is enough for a subscriber.
	mux.HandleFunc("GET /api/v1/staff/profiles", h.requireStaff(h.listStaffProfiles))

	// Bulk check proposed services runs as a stored background job. The start
	// returns the job at once, and the page polls this job or the active slot.
	mux.HandleFunc("POST /api/v1/staff/services/bulk-check", h.requireStaff(h.startBulkCheck))
	mux.HandleFunc("GET /api/v1/staff/services/bulk-check/active", h.requireStaff(h.activeBulkCheck))
	mux.HandleFunc("GET /api/v1/staff/services/bulk-check/{id}", h.requireStaff(h.getBulkCheck))

	// The healthcheck page reads the live state of what the site depends on. It
	// sends one real message and pings the cache, so the page asks with a POST
	// and only when somebody presses the button.
	mux.HandleFunc("POST /api/v1/staff/healthcheck", h.requireStaff(h.staffHealthcheck))

	// Groups collect services under one product. The reading page is public, but
	// naming, editing and removing a group stay with staff.
	mux.HandleFunc("GET /api/v1/staff/groups", h.requireStaff(h.listGroups))
	mux.HandleFunc("POST /api/v1/staff/groups", h.requireStaff(h.createGroup))
	mux.HandleFunc("PATCH /api/v1/staff/groups/{slug}", h.requireStaff(h.updateGroup))
	mux.HandleFunc("DELETE /api/v1/staff/groups/{slug}", h.requireStaff(h.deleteGroup))

	mux.HandleFunc("POST /api/v1/auth/login",
		h.authEndpoint(h.limited(h.loginLimiter, false,
			"Too many sign in attempts, please try again later", h.login)))

	// Signing in through a provider that knows the visitor: the start redirects,
	// the callback finishes in the same session cookie. Both share the account
	// budget; the provider list is never cached, or a stale copy keeps offering one turned off.
	mux.HandleFunc("GET /api/v1/auth/providers",
		h.authEndpoint(h.limited(h.readLimiter, true,
			"Rate limit exceeded, please try again in a moment", h.authProviders)))
	mux.HandleFunc("GET /api/v1/auth/{provider}",
		h.authEndpoint(h.limited(h.accountLimiter, false,
			"Too many sign in attempts, please try again later", h.startOAuth)))
	mux.HandleFunc("GET /api/v1/auth/{provider}/callback",
		h.authEndpoint(h.limited(h.accountLimiter, false,
			"Too many sign in attempts, please try again later", h.oauthCallback)))

	// A signed in account can see what is linked, connect another provider, or
	// remove one. Linking starts the same provider flow as signing in, but the
	// callback attaches it to this account instead of looking for one.
	mux.HandleFunc("GET /api/v1/auth/logins", h.requireAuth(h.listLogins))
	mux.HandleFunc("GET /api/v1/auth/{provider}/link",
		h.requireAuth(h.limited(h.accountLimiter, false,
			"Too many attempts, please try again later", h.startOAuthLink)))
	mux.HandleFunc("DELETE /api/v1/auth/logins/{provider}",
		h.requireAuth(h.limited(h.accountLimiter, false,
			"Too many attempts, please try again later", h.unlinkLogin)))

	// Accounts made from the site email an address somebody typed, so they get their
	// own budget. A sign in link has its own, separate budget: it puts a message into
	// any inbox somebody types, so it is the one that costs something to abuse.
	mux.HandleFunc("POST /api/v1/auth/link",
		h.authEndpoint(h.limited(h.linkLimiter, false,
			"Too many sign in links, please try again later", h.sendLoginLink)))
	mux.HandleFunc("POST /api/v1/auth/link/session",
		h.authEndpoint(h.limited(h.accountLimiter, false,
			"Too many attempts, please try again later", h.loginWithLink)))

	mux.HandleFunc("POST /api/v1/auth/register",
		h.authEndpoint(h.limited(h.accountLimiter, false,
			"Too many accounts have been asked for, please try again later", h.register)))
	mux.HandleFunc("POST /api/v1/auth/verify",
		h.authEndpoint(h.limited(h.accountLimiter, false,
			"Too many attempts, please try again later", h.verifyEmail)))
	mux.HandleFunc("POST /api/v1/auth/verify/resend",
		h.requireAuth(h.limited(h.accountLimiter, false,
			"Too many attempts, please try again later", h.resendVerification)))
	mux.HandleFunc("POST /api/v1/auth/forgot",
		h.authEndpoint(h.limited(h.accountLimiter, false,
			"Too many attempts, please try again later", h.forgotPassword)))
	mux.HandleFunc("POST /api/v1/auth/reset",
		h.authEndpoint(h.limited(h.accountLimiter, false,
			"Too many attempts, please try again later", h.resetPassword)))
	mux.HandleFunc("POST /api/v1/auth/logout",
		h.authEndpoint(h.limited(h.readLimiter, true,
			"Rate limit exceeded, please try again in a moment", h.logout)))
	mux.HandleFunc("GET /api/v1/auth/me",
		h.authEndpoint(h.limited(h.readLimiter, true,
			"Rate limit exceeded, please try again in a moment", h.me)))

	// The account screens are for every role, so they only ask for a session.
	mux.HandleFunc("PATCH /api/v1/auth/profile", h.requireAuth(h.updateProfile))
	mux.HandleFunc("POST /api/v1/auth/password",
		h.requireAuth(h.limitedAccount(h.passwordLimiter, false,
			"Too many attempts, please try again later", h.changePassword)))
	mux.HandleFunc("DELETE /api/v1/auth/account",
		h.requireAuth(h.limitedAccount(h.passwordLimiter, false,
			"Too many attempts, please try again later", h.deleteAccount)))

	mux.HandleFunc("GET /api/v1/profiles", h.requireAuth(h.listProfiles))
	mux.HandleFunc("POST /api/v1/profiles/detect",
		h.requireAuth(h.limited(h.readLimiter, true,
			"Rate limit exceeded, please try again in a moment", h.detectProfile)))
	mux.HandleFunc("GET /api/v1/categories", h.requireAuth(h.listCategories))

	// A subscriber may read, add and edit their own services; staff keep the
	// address, adapter, endpoint, stage and detection queue. Reads are narrowed to
	// what the caller may see.
	mux.HandleFunc("GET /api/v1/services", h.requireAuth(h.listServices))
	mux.HandleFunc("POST /api/v1/services", h.requireAuth(h.createService))
	mux.HandleFunc("GET /api/v1/services/{slug}", h.requireAuth(h.getService))
	mux.HandleFunc("DELETE /api/v1/services/{slug}", h.requireAuth(h.deleteService))
	mux.HandleFunc("GET /api/v1/services/{slug}/status", h.requireAuth(h.serviceStatus))
	mux.HandleFunc("POST /api/v1/services/{slug}/pin",
		h.requireRole([]string{auth.RoleAdmin}, h.pinService))
	mux.HandleFunc("GET /api/v1/services/{slug}/polls", h.requireAuth(h.pollLog))
	mux.HandleFunc("GET /api/v1/services/{slug}/components", h.requireStaff(h.listComponents))
	mux.HandleFunc("PATCH /api/v1/services/{slug}/components", h.requireStaff(h.setComponentHidden))
	mux.HandleFunc("PATCH /api/v1/services/{slug}", h.requireAuth(h.updateService))
	mux.HandleFunc("POST /api/v1/services/{slug}/detect",
		h.requireStaff(h.limited(h.readLimiter, true,
			"Rate limit exceeded, please try again in a moment", h.retryDetection)))

	// User monitors share the read side with services but are created and
	// changed through these owner-scoped routes. Components are managed one at a
	// time so an edit keeps history and identifiers.
	mux.HandleFunc("POST /api/v1/monitors", h.requireAuth(h.createMonitor))
	mux.HandleFunc("PATCH /api/v1/monitors/{slug}", h.requireAuth(h.updateMonitor))
	mux.HandleFunc("DELETE /api/v1/monitors/{slug}", h.requireAuth(h.deleteMonitor))
	mux.HandleFunc("POST /api/v1/monitors/{slug}/components", h.requireAuth(h.addMonitorComponent))
	mux.HandleFunc("GET /api/v1/monitors/{slug}/components/{sourceId}",
		h.requireAuth(h.getMonitorComponent))
	mux.HandleFunc("GET /api/v1/monitors/{slug}/components/{sourceId}/runs",
		h.requireAuth(h.monitorComponentRuns))
	mux.HandleFunc("PATCH /api/v1/monitors/{slug}/components/{sourceId}",
		h.requireAuth(h.updateMonitorComponent))
	mux.HandleFunc("DELETE /api/v1/monitors/{slug}/components/{sourceId}",
		h.requireAuth(h.deleteMonitorComponent))

	// The dashboard's own list is a read of the caller's rows, not a management
	// screen, so any session can ask for it.
	mux.HandleFunc("GET /api/v1/services/mine", h.requireAuth(h.myServices))

	// Managing people is admin only, moderators included out.
	admins := []string{auth.RoleAdmin}
	mux.HandleFunc("GET /api/v1/users", h.requireRole(admins, h.listUsers))
	mux.HandleFunc("PATCH /api/v1/users/{id}", h.requireRole(admins, h.updateUser))
	mux.HandleFunc("DELETE /api/v1/users/{id}", h.requireRole(admins, h.deleteUser))

	// A broadcast is an admin tool: it writes into every account's existing
	// feed rather than into a delivery list of its own.
	mux.HandleFunc("POST /api/v1/notifications/broadcast", h.requireRole(admins, h.broadcastNotification))

	return recoverer(log, requestLogger(log, securityHeaders(mux)))
}

func (h *handlers) publicRead(next http.HandlerFunc) http.HandlerFunc {
	return h.publicEndpoint(h.readLimiter, true,
		"Rate limit exceeded, please try again in a moment", next)
}

// mcpEndpoint answers every method because the MCP handler owns the protocol
// details, including refusing GET and DELETE in stateless mode. The read budget
// is enforced for proxied callers too, so the site's internal token does not
// turn one connector into an unmetered one.
func (h *handlers) mcpEndpoint(next http.Handler) http.HandlerFunc {
	limited := h.limited(h.readLimiter, false,
		"too many MCP requests, please try again in a moment", next.ServeHTTP)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		limited(w, r)
	}
}

func (h *handlers) publicWrite(next http.HandlerFunc) http.HandlerFunc {
	return h.publicEndpoint(h.suggestLimiter, false,
		"You have sent several suggestions already, please try again later", next)
}

// publicAlert throttles the subscribe endpoint. It is a write that sends email,
// so it gets its own budget rather than sharing the one for suggestions, and the
// site's own proxy is not counted, exactly as the other public endpoints do it.
func (h *handlers) publicAlert(next http.HandlerFunc) http.HandlerFunc {
	return h.publicEndpoint(h.alertLimiter, true,
		"You have subscribed to several alerts already, please try again later", next)
}

// publicContact throttles the contact form. It sends email, so it gets its own
// budget rather than sharing the one for suggestions. Unlike alerts, the site's
// proxy is not skipped: the client IP travels with the request and mail is worth counting.
func (h *handlers) publicContact(next http.HandlerFunc) http.HandlerFunc {
	return h.publicEndpoint(h.contactLimiter, false,
		"You have sent several messages already, please try again later", next)
}

func (h *handlers) publicEndpoint(spec *limitSpec, skipInternal bool, message string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "Retry-After, RateLimit-Limit, RateLimit-Remaining, RateLimit-Reset")
		w.Header().Set("Access-Control-Max-Age", "86400")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if skipInternal && h.isInternal(r) {
			next(w, r)
			return
		}

		if !h.enforceLimit(w, r, spec, []limitTarget{ipTarget(h.clientIP(r))}, message) {
			return
		}

		if r.Method == http.MethodGet {
			w.Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
		}
		next(w, r)
	}
}

func (h *handlers) isInternal(r *http.Request) bool {
	if h.internalToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare(
		[]byte(r.Header.Get("X-Internal-Token")),
		[]byte(h.internalToken),
	) == 1
}

func (h *handlers) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handlers) stats(w http.ResponseWriter, r *http.Request) {
	st, err := h.store.Stats(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handlers) home(w http.ResponseWriter, r *http.Request) {
	limit := 12
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The limit must be a whole number above zero"})
			return
		}
		limit = min(value, 60)
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The offset must be a whole number of zero or more"})
			return
		}
		offset = value
	}
	home, err := h.store.Home(r.Context(), limit, offset)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, home)
}

func (h *handlers) listVendors(w http.ResponseWriter, r *http.Request) {
	vendors, err := h.store.ListVendors(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if vendors == nil {
		vendors = []store.VendorSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"vendors": vendors,
		"count":   len(vendors),
	})
}

func (h *handlers) getVendor(w http.ResponseWriter, r *http.Request) {
	// An alert link lands here, and the reader compares what the message said
	// with what the page shows now. A public cache would answer with a minute
	// old state, so this one response is never stored, on the server or in the
	// browser.
	w.Header().Set("Cache-Control", "no-store")

	// The public endpoint always asks as the public, so a private service is not
	// reachable here no matter who is signed in.
	detail, err := h.store.GetVendor(r.Context(), r.PathValue("slug"), store.Public())
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Vendor not found"})
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	detail.SupportsIncidents = h.serviceSupportsIncidents(detail.Kind, detail.Profile)
	writeJSON(w, http.StatusOK, detail)
}

// recentChanges is the newest changes across the catalogue, which is what a feed
// for the whole site is built from. It is public and cacheable like the rest of
// the catalogue, and the limit is the caller's so a feed asks only for what it carries.
func (h *handlers) recentChanges(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The limit must be a whole number above zero"})
			return
		}
		limit = min(value, 100)
	}

	changes, err := h.store.RecentChanges(r.Context(), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if changes == nil {
		changes = []store.ChangeView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": changes})
}

type suggestRequest struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (h *handlers) suggest(w http.ResponseWriter, r *http.Request) {
	var body suggestRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}

	name := clean(sanitize(body.Name))
	pageURL := clean(sanitize(body.URL))

	if problem := validateSuggestion(name, pageURL); problem != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": problem})
		return
	}

	// A rejected proposal does not block a new one, but anything else does.
	existing, err := h.store.FindVendor(r.Context(), name)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if existing != "" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":      name + " has already been suggested or is already monitored",
			"vendorSlug": existing,
		})
		return
	}

	// A signed in visitor who suggests a service is recorded as its owner, so the
	// review queue shows who asked for it. That is attribution, not a visibility
	// choice: approving the suggestion publishes it to the catalogue.
	var ownerID *int64
	if user, err := h.authenticate(r); err == nil {
		ownerID = &user.ID
	}

	slug, err := h.store.ProposeService(r.Context(), name, pageURL, ownerID)
	if err != nil {
		h.fail(w, r, err)
		return
	}

	h.log.Info("suggestion recorded", "name", name, "slug", slug)
	writeJSON(w, http.StatusCreated, map[string]any{
		"status": string(store.StatusProposed),
		"slug":   slug,
	})
}

func validateSuggestion(name, pageURL string) string {
	if name == "" {
		return "Service name is required"
	}
	if n := utf8.RuneCountInString(name); n < 2 || n > 80 {
		return "Service name must be between 2 and 80 characters"
	}
	if len(pageURL) > 300 {
		return "Url is too long"
	}
	if pageURL != "" {
		u, err := url.Parse(pageURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return "Url must be a full http:// or https:// address"
		}
	}
	return ""
}

func sanitize(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				return ' '
			}
			return -1
		}
		return r
	}, value)
}

func clean(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func (h *handlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	h.log.Error("handler failed", "path", r.URL.Path, "error", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal error"})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController find the underlying writer's flush and
// deadline support through this logging wrapper.
func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

// Hijack passes the connection to the live socket. The wrapper would otherwise
// hide the underlying writer's upgrade path from the WebSocket library.
func (s *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("the response writer cannot be hijacked")
	}
	return hijacker.Hijack()
}

func requestLogger(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Debug("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration", time.Since(start).Round(time.Millisecond))
	})
}

func recoverer(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Error("panic in handler", "path", r.URL.Path, "panic", rec)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}
