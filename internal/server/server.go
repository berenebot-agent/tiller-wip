package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tiller-router/tiller-router/internal/auth"
	"github.com/tiller-router/tiller-router/internal/config"
	"github.com/tiller-router/tiller-router/internal/database"
	"github.com/tiller-router/tiller-router/internal/hostedauth"
	"github.com/tiller-router/tiller-router/internal/hostednet"
	"github.com/tiller-router/tiller-router/internal/identity"
	"github.com/tiller-router/tiller-router/internal/mailer"
	"github.com/tiller-router/tiller-router/internal/mailoutbox"
	"github.com/tiller-router/tiller-router/internal/providerquota"
	"github.com/tiller-router/tiller-router/internal/providers"
	"github.com/tiller-router/tiller-router/internal/providers/oauth"
	"github.com/tiller-router/tiller-router/internal/store"
	"github.com/tiller-router/tiller-router/internal/telemetry"
	buildversion "github.com/tiller-router/tiller-router/internal/version"
	webassets "github.com/tiller-router/tiller-router/internal/web"
)

const (
	sessionCookie         = "tiller_admin_session"
	userSessionCookie     = "__Host-tiller_session"
	platformSessionCookie = "__Host-tiller_platform_session"
)

type Server struct {
	config config.Config
	db     *database.DB
	// store is the single boundary for tenant-table SQL. Handlers obtain an
	// account-scoped handle via s.scope(r) or s.store.For(accountID).
	store *store.Store
	// secretCipher is the resolved recoverable-secret cipher. nil means the
	// passthrough default; it is reported as "disabled" to the admin status
	// API. Locked is reported when the cipher holds no usable key.
	secretCipher store.SecretCipher
	clients      *auth.ClientAuthenticator
	sessions     *auth.SessionStore
	// tokens authenticates management API tokens (`mt-tr-`, local mode only).
	// It is a separate credential family from clients: a client key can never
	// reach the admin surface and a management token can never reach /v1.
	tokens            *auth.ManagementTokenAuthenticator
	identity          *identity.Store
	authClient        *http.Client
	googleVerifier    *hostedauth.GoogleVerifier
	turnstileVerifier *hostedauth.TurnstileVerifier
	streams           streamRegistry
	googleFlows       *hostedauth.FlowStore
	googlePending     *hostedauth.PendingSignupStore
	googleReauthMu    sync.Mutex
	googleReauth      map[[32]byte]time.Time
	// linkAuth is a purpose-scoped variant of googleReauth: a short-lived,
	// single-use "this session proved a factor recently" grant that authorises
	// starting the Google account-link flow without re-typing the password. It
	// is keyed by sha256(raw session token) | purpose so a grant minted for
	// linking can never be spent on unlink, email change, or deletion, and
	// vice versa. Cleared for a session when a successful password
	// reauthentication happens, matching reauthenticateSensitive's behaviour.
	linkAuthMu sync.Mutex
	linkAuth   map[[32]byte]time.Time
	// passkeyReauth is the passkey analogue of googleReauth: a short-lived,
	// single-use grant that this session completed a passkey assertion
	// recently. It lets a passkey-only (or password-less-at-the-moment)
	// account confirm sensitive operations without a password. Keyed by
	// sha256(raw session token).
	passkeyReauthMu sync.Mutex
	passkeyReauth   map[[32]byte]time.Time
	mailer          *mailer.Manager
	// outbox is the durable transactional-mail queue. It is nil in local mode,
	// where identity flows never enqueue.
	outbox *mailoutbox.Outbox
	// adminAccount resolves the account owned by an authenticated admin
	// session. Nil means the single implicit local account (Phase 1); Phase 3
	// wires hosted users in here. Tests inject a non-local account.
	adminAccount func(auth.Session) string
	// secretHasher is the token hasher used when generating client keys
	// (bcrypt in production; a fast hasher in tests).
	secretHasher auth.SecretHasher
	providers    *providers.Manager
	// quota polls subscription/quota endpoints for display. It is best-effort:
	// nil is tolerated by every reader.
	quota         *providerquota.Poller
	oauthFlows    *oauth.FlowStore
	oauthDeviceMu sync.Mutex
	oauthDevices  map[string]*oauthDeviceState
	// oauthPending marks a hosted redirect-callback flow that has started but not
	// yet completed, so status polling reports "pending" instead of a stale
	// pre-existing token. Guarded by oauthDeviceMu; entries expire after
	// oauthPendingTTL so an abandoned flow cannot pin the status forever.
	oauthPending map[string]time.Time
	logger       *slog.Logger
	assets       http.Handler
	// notifyClient is a dedicated HTTP client for best-effort outbound webhook
	// notifications. It has a short timeout so a slow webhook can never
	// materially delay an inference request.
	notifyClient *http.Client
	umamiEvents  chan umamiPageLoad
	// notifyCooldownMu guards notifyLastSent, the in-memory successful-delivery
	// times and suppression deadlines used to throttle events, plus in-flight
	// reservations that prevent concurrent duplicate delivery.
	notifyCooldownMu sync.Mutex
	notifyLastSent   map[string]notificationCooldownEntry
	notifyInFlight   map[string]bool
	// notifyAdmitted counts webhook deliveries currently in flight across all
	// accounts, and notifyAdmittedByAccount counts them per account. They bound
	// concurrent outbound work: the per-event cooldown only limits repeats of
	// one key, so without an aggregate bound a burst of distinct events (for
	// example client-key churn, which is exempt from the cooldown) could start
	// unbounded deliveries against a slow endpoint.
	notifyAdmitted          int
	notifyAdmittedByAccount map[string]int
	// notifBudget is the rolling hourly per-account delivery budget
	// (hostedHourlyNotificationBudget). Nil outside hosted mode: local mode is
	// a single trusted operator and keeps unthrottled admin events.
	notifBudget *notificationBudget
	// bodyReads bounds concurrent inbound request-body reads so a slow-upload
	// flood cannot park unbounded buffers/goroutines before admission applies.
	// It carries a per-account share. preAuthBodyReads is the separate, much
	// smaller gate for bodies read before authentication.
	bodyReads         bodyReadGate
	preAuthBodyReads  bodyReadGate
	authBodyReads     bodyReadGate
	platformBodyReads bodyReadGate
	// testNotificationLimiter gates the manual test-delivery endpoint
	// in hosted mode so a tenant cannot hammer arbitrary public HTTPS
	// webhooks. Keyed by account id.
	testNotificationLimiter *loginLimiter
	// loginLimiter throttles failed admin login attempts to blunt brute force.
	loginLimiter *loginLimiter
	// providerRefreshLimiter caps user-triggered provider discovery per account.
	providerRefreshLimiter *loginLimiter
	// setupLimiter throttles the unauthenticated first-run setup endpoint so a
	// flood cannot force unbounded argon2id hashing before an admin exists.
	setupLimiter *loginLimiter
	// wizardEnabled reports whether the local-mode onboarding wizard may be
	// offered. It is false when environment credentials are set: those
	// installs skip onboarding entirely, preserving the pre-first-run
	// experience.
	wizardEnabled         bool
	userLoginIPLimiter    *loginLimiter
	userLoginEmailLimiter *loginLimiter
	// emailChangeLimiter caps confirmation and warning mail generated by one account.
	emailChangeLimiter *loginLimiter
	// signupEmailLimiter bounds signup/verification mail per address (HMAC-keyed
	// like the login limiter) so rotating IPs cannot make the platform mail
	// arbitrary mailboxes faster than the provider's own spend tolerates.
	signupEmailLimiter   *loginLimiter
	signupLimiter        *loginLimiter
	recoveryIPLimiter    *loginLimiter
	recoveryEmailLimiter *loginLimiter
	// passkeyBeginLimiter charges every (unauthenticated) passkey ceremony
	// begin against a per-IP fixed window so a ceremony flood cannot churn the
	// process-wide challenge store. It is separate from the login-failure
	// limiter because begins are expected events, not failures: sharing the
	// 8-failure lockout would sign a legitimate user out of their own retries.
	passkeyBeginLimiter   *loginLimiter
	authRateLimitHashKey  [32]byte
	clientSelectorLimiter *loginLimiter
	clientAddressLimiter  *loginLimiter
	// managementToken{Selector,Address}Limiter throttle failed management-token
	// authentication. They are separate from the client-key limiters so a
	// token-guessing flood cannot lock inference keys out (and vice versa).
	managementTokenSelectorLimiter *loginLimiter
	managementTokenAddressLimiter  *loginLimiter
	managementRoutes               []managementRoute // token-reachable routes, recorded by handleManage
	dashboardLimiter               *windowLimiter    // per-account console request budget
	dashboardHeavyLimiter          *windowLimiter    // per-account budget for whole-table endpoints
	dashboardLiveLimiter           *windowLimiter    // per-account live-stream concurrency
	reauthLimiter                  *loginLimiter     // per-user failed password re-authentication
	oauthStartLimiter              *loginLimiter
	oauthCallbackLimiter           *loginLimiter
	backgroundCtx                  context.Context
	// lastOutcome holds the most recent request outcome per real model, keyed
	// by account + provider_model_id. It lives in RAM (never persisted) so it
	// is cleared on restart. Written on each routed request; read by the admin
	// usage endpoint to drive the per-target resolution dots.
	lastOutcomeMu sync.RWMutex
	lastOutcome   map[string]lastOutcome
	// live is the SSE hub that pushes outcome deltas and usage snapshots to
	// connected admin tabs. Lazily started on first subscriber, stopped at zero.
	liveHub  *liveHub
	inflight *inflightTracker
	// cooldown holds the in-memory per-target fallback cooldown state keyed by
	// account + provider_model_id. It lives in RAM only and is cleared on
	// restart.
	cooldown *cooldownStore
	// usageAggMu guards the map of per-account cached DB-derived usage
	// aggregates; each entry carries its own mutex so accounts do not block
	// each other. The live in-memory state (last outcomes, cooldowns,
	// in-flight) is never cached, so it stays fresh even while the expensive
	// request_logs scans are reused.
	usageAggMu sync.Mutex
	usageAgg   map[string]*usageAggEntry
	// usageCacheTTL is the minimum reuse window for a computed usage aggregate.
	// Zero disables caching (tests use this for determinism). The effective
	// window is derived from the cost of the recompute and is never shorter
	// than this; see usageAggregateTTLFor.
	usageCacheTTL time.Duration
	// Local Activity storage snapshots and in-flight refreshes by account.
	activityStorageMu sync.Mutex
	activityStorage   map[string]*activityStorageCache
	// sseKeepalive overrides the streaming keepalive interval. Zero uses the
	// production default (sseKeepaliveInterval); tests set it short so the
	// silence path is exercised without waiting.
	sseKeepalive time.Duration
	// logWriter batch-writes Activity rows off the request path. It is nil
	// until StartBackground runs; while nil, writeLog writes synchronously so
	// tests and direct Server construction stay deterministic.
	logWriter          *logWriter
	platformSettingsMu sync.Mutex
	// platformAnalytics is the in-memory cache of the operator-configured
	// analytics integration. It feeds the per-response CSP so the script origin
	// is allow-listed without a database read on every request. Guarded by
	// platformAnalyticsMu and refreshed at boot and whenever settings are saved.
	platformAnalyticsMu sync.RWMutex
	platformAnalytics   store.PlatformAnalyticsSettings
	umamiDestination    umamiDestination
	platformNoIndex     atomic.Bool
	// telemetry is the opt-in QuollCall integration (nil when not injected);
	// telemetryCounters always exists so the proxy path records unconditionally.
	telemetry         *telemetry.Manager
	telemetryCounters *telemetry.Counters
	// feedbackLimiter bounds feedback submissions per person.
	feedbackLimiter *windowLimiter
}

// secretsLocked reports whether the recoverable-secret cipher is in the locked
// state.
func (s *Server) secretsLocked() bool {
	return s.secretCipher != nil && s.secretCipher.Locked()
}

// keepaliveInterval returns the streaming keepalive cadence, honouring the
// test override when set.
func (s *Server) keepaliveInterval() time.Duration {
	if s.sseKeepalive > 0 {
		return s.sseKeepalive
	}
	return sseKeepaliveInterval
}

// lastOutcome is the most recent request result for a single real model.
type lastOutcome struct {
	At        string `json:"at"`         // RFC3339Nano timestamp; empty = never
	Status    int    `json:"status"`     // HTTP status of the last request
	IsSuccess bool   `json:"is_success"` // whether that status was 2xx
	// Result is the explicit outcome kind: "success", "failed" or "skipped".
	// Empty on legacy entries recorded before this field existed.
	Result string `json:"result,omitempty"`
	// FailureClass names why a failed/skipped attempt did not serve.
	FailureClass string `json:"failure_class,omitempty"`
	// Degrading reports whether this outcome should affect the target's
	// main-page health. A genuine upstream failure is degrading even when a
	// later fallback rescues the request: target health is per-target, while
	// request health is separate. Skipped targets (never called) and
	// client-caused failures are non-degrading. The live graph still sees
	// every attempt's explicit outcome.
	Degrading bool `json:"degrading"`
}

type contextKey string

const (
	adminSessionKey    contextKey = "admin-session"
	userSessionKey     contextKey = "user-session"
	platformSessionKey contextKey = "platform-session"
	userKey            contextKey = "user"
	clientKey          contextKey = "client"
	// managementTokenKey carries the verified management-token principal for a
	// request authenticated with a bearer `mt-tr-` token.
	managementTokenKey contextKey = "management-token"
	// accountKey carries the verified AccountID for the request. It is set by
	// the authentication middleware from the authenticated principal only —
	// never from request input.
	accountKey contextKey = "account"
)

type serverOption func(*serverOptions)

type serverOptions struct {
	// tokenHasher hashes high-entropy machine tokens (client API keys, admin
	// session tokens). credentialHasher hashes the low-entropy admin credential
	// fingerprint, which keeps the memory-hard KDF.
	tokenHasher      auth.SecretHasher
	credentialHasher auth.SecretHasher
	passwordHasher   auth.SecretHasher
	// adminAccount overrides the account owned by an admin session. Unexported
	// so only in-package tests can inject a non-local admin principal; Phase 1
	// production always owns the implicit local account.
	adminAccount func(auth.Session) string
	// cipher encrypts recoverable tenant secrets. nil means the passthrough
	// default (tests and hash-only paths). Production injects the resolved
	// master-key cipher via WithSecretCipher.
	cipher store.SecretCipher
	// telemetry is the process's telemetry manager (WithTelemetry).
	telemetry *telemetry.Manager
}

// WithSecretCipher injects the resolved master-key cipher used to encrypt and
// decrypt provider credentials, OAuth tokens, and secret settings. It is
// exported because the composition root (cmd/tiller-router) resolves the key
// from config and the data directory before constructing the server.
func WithSecretCipher(c store.SecretCipher) serverOption {
	return func(o *serverOptions) {
		if c != nil {
			o.cipher = c
		}
	}
}

// withAdminAccount injects an admin-principal account resolver. Unexported so
// only in-package tests can use it.
func withAdminAccount(fn func(auth.Session) string) serverOption {
	return func(o *serverOptions) {
		o.adminAccount = fn
	}
}

// withSecretHasher sets a single SecretHasher for both token hashing and the
// admin credential fingerprint. Unexported so only in-package tests can use it;
// production uses the tiered defaults (bcrypt tokens, argon2id credential).
func withSecretHasher(h auth.SecretHasher) serverOption {
	return func(o *serverOptions) {
		o.tokenHasher = h
		o.credentialHasher = h
		o.passwordHasher = h
	}
}

func New(cfg config.Config, db *database.DB, logger *slog.Logger, opts ...serverOption) (*Server, error) {
	options := serverOptions{tokenHasher: auth.BcryptHasher{}, credentialHasher: auth.Argon2Hasher{}, passwordHasher: auth.Argon2Hasher{}}
	for _, opt := range opts {
		opt(&options)
	}
	if cfg.Mode == config.ModeHosted && len(cfg.TrustedProxies) == 0 {
		return nil, errors.New("TILLER_TRUSTED_PROXY is required in hosted mode and must identify the direct reverse proxy")
	}
	var authRateLimitHashKey [32]byte
	if cfg.Mode == config.ModeHosted {
		if _, err := rand.Read(authRateLimitHashKey[:]); err != nil {
			return nil, fmt.Errorf("initialize auth rate-limit key: %w", err)
		}
	}
	clients, err := auth.NewClientAuthenticatorWithHasher(db.SQL, options.tokenHasher)
	if err != nil {
		return nil, err
	}
	tokens, err := auth.NewManagementTokenAuthenticatorWithHasher(db.SQL, options.tokenHasher)
	if err != nil {
		return nil, err
	}
	var sessions *auth.SessionStore
	if cfg.Mode != config.ModeHosted {
		sessions, err = auth.NewSessionStoreTiered(db.SQL, cfg.TillerUser, cfg.TillerUserPassword, cfg.AdminSessionTTL, options.tokenHasher, options.credentialHasher)
		if err != nil {
			return nil, err
		}
	}
	// Configured TTLs are optional: a zero value (e.g. a test config literal)
	// leaves the auth package defaults in place.
	clients.SetCacheTTL(cfg.ClientKeyCacheTTL)
	if sessions != nil {
		sessions.SetCacheTTL(cfg.SessionCacheTTL)
	}
	registry := providers.NewRegistry()
	if cfg.Mode == config.ModeHosted {
		registry = providers.NewHostedRegistry()
	}
	if cfg.ModelsDevEnabled {
		registry.LoadModelsDevCache(filepath.Join(cfg.DataDir, providers.ModelsDevCacheFile()))
	}
	storeOpts := []store.Option{store.WithActivityDB(db.Activity), store.WithLimitEnforcement(cfg.Mode == config.ModeHosted)}
	if options.cipher != nil {
		storeOpts = append(storeOpts, store.WithCipher(options.cipher))
	}
	st := store.New(db.SQL, storeOpts...)
	identityStore, err := identity.New(db.SQL, options.passwordHasher, options.tokenHasher, options.credentialHasher, cfg.UserSessionTTL)
	if err != nil {
		return nil, err
	}
	identityStore.SetPlatformSessionTTL(cfg.PlatformSessionTTL)
	if cfg.Mode == config.ModeHosted {
		outcome, err := identityStore.BootstrapHostedCustomer(context.Background(), cfg.TillerUser, cfg.TillerUserPassword, db.FreshInstall)
		if err != nil {
			return nil, fmt.Errorf("hosted bootstrap: %w", err)
		}
		// A fresh hosted install never creates a customer from the environment,
		// so the customer credentials are not provisioning input. Two ways to
		// arrive here: normally database.Open has already recorded the completed
		// bootstrap (so the store reports "skipped"), and any other composition
		// reports "fresh". Warn on both. Without this an operator who set those
		// variables sees only "Invalid email or password" at the login screen,
		// which points at the password rather than the configuration.
		fresh := db.FreshInstall || outcome == identity.HostedBootstrapFresh
		if fresh && (cfg.TillerUser != "" || cfg.TillerUserPassword != "") && logger != nil {
			logger.Warn("ignoring TILLER_USERNAME/TILLER_PASSWORD: a fresh hosted install creates no customer; create one through signup or an invitation. These variables are one-time migration input for an existing local database only")
		}
		if outcome == identity.HostedBootstrapMigrated && logger != nil {
			logger.Info("converted the existing local account into a verified hosted customer")
		}
		if err := identityStore.SyncPlatformCredential(cfg.TillerPlatformAdminUser, cfg.TillerPlatformAdminPassword); err != nil {
			return nil, err
		}
	}
	// Passkeys need a stable public HTTPS origin known at boot. Hosted mode
	// always has one (TILLER_PUBLIC_URL is required); local mode opts in by
	// setting it. When it is unset in local mode the passkey routes report 501
	// and an INFO line explains how to enable them.
	if cfg.PublicURL != "" {
		if rp, rerr := webauthnConfigFor(cfg.PublicURL); rerr != nil {
			return nil, fmt.Errorf("webauthn: %w", rerr)
		} else if err := identityStore.ConfigureWebAuthn(rp); err != nil {
			return nil, err
		}
	} else if cfg.Mode != config.ModeHosted && logger != nil {
		logger.Info("passkeys are unavailable: set TILLER_PUBLIC_URL to enable WebAuthn sign-in")
	}
	// Local mode materialises a single operator users row so credentials live in
	// the shared users table and passkeys have a user to bind to. The local
	// session boundary (admin_sessions) is unchanged. When no credential exists
	// yet (first-run, no env admin), the row is created later by the setup
	// endpoint once the operator claims the instance.
	if cfg.Mode != config.ModeHosted && sessions != nil {
		if username, hash := sessions.StoredCredential(); hash != "" {
			if _, err := identityStore.EnsureLocalOperator(context.Background(), username, "", hash); err != nil && !errors.Is(err, identity.ErrLocalOperatorExists) {
				return nil, fmt.Errorf("local operator: %w", err)
			} else if errors.Is(err, identity.ErrLocalOperatorExists) {
				// The row already exists; keep both its synthetic username/email
				// and its credential hash aligned with the boot-synced
				// environment/stored credential. Updating only the hash would
				// leave the email bound to the old username, so a changed
				// TILLER_USERNAME would reject the new username before the
				// password was ever checked.
				if uerr := identityStore.SyncLocalOperatorCredentials(context.Background(), username, hash); uerr != nil {
					return nil, fmt.Errorf("local operator sync: %w", uerr)
				}
			}
		}
	}
	if cfg.Mail.Configured() {
		if err := st.SeedPlatformMailSettings(context.Background(), platformMailSettings(cfg.Mail)); err != nil && !errors.Is(err, store.ErrSecretsLocked) {
			return nil, err
		}
	}
	mailManager, err := mailer.NewManager(mailer.Config{})
	if err != nil {
		return nil, err
	}
	if saved, loadErr := st.GetPlatformMailSettings(context.Background()); loadErr == nil && saved.Provider != "" {
		if err := mailManager.Update(mailer.Config{Provider: saved.Provider, From: saved.From, FromName: saved.FromName, ResendAPIKey: saved.ResendAPIKey, BrevoAPIKey: saved.BrevoAPIKey, SMTPHost: saved.SMTPHost, SMTPPort: parseMailPort(saved.SMTPPort), SMTPUsername: saved.SMTPUsername, SMTPPassword: saved.SMTPPassword, SMTPMode: saved.SMTPMode}); err != nil {
			return nil, err
		}
	}
	var outbox *mailoutbox.Outbox
	var mailCipher mailoutbox.Cipher
	if options.cipher != nil {
		mailCipher = options.cipher
	}
	if cfg.Mode == config.ModeHosted {
		deadLetter := func(ctx context.Context, row mailoutbox.DeadLetter) {
			if err := st.RecordPlatformAudit(ctx, store.AuditEvent{Event: "platform.mail_dead_letter", ActorType: "platform", TargetType: "mail", TargetID: row.ID, Metadata: map[string]string{"type": row.Type, "attempts": strconv.Itoa(row.Attempts)}}); err != nil && logger != nil {
				logger.Error("mail dead-letter audit write failed", "error_class", fmt.Sprintf("%T", err))
			}
		}
		outbox = mailoutbox.New(db.SQL, mailManager, cfg.PublicURL, mailCipher, logger, deadLetter)
		identityStore.SetMailQueue(outbox)
	}
	notifyClient := &http.Client{Timeout: notificationTimeout}
	authClient := &http.Client{Timeout: 10 * time.Second}
	if cfg.Mode == config.ModeHosted {
		notifyClient = hostednet.NewClient(notificationTimeout)
		authClient = hostednet.NewClient(10 * time.Second)
	}
	siteDir := ""
	if cfg.Mode == config.ModeHosted && cfg.CustomSiteEnabled {
		siteDir = filepath.Join(cfg.DataDir, "site")
	}
	assets, err := webassets.HandlerWithSite(siteDir, logger)
	if err != nil {
		return nil, fmt.Errorf("load custom site: %w", err)
	}
	if siteDir != "" {
		shadowed, scanErr := webassets.ShadowedCustomAssets(siteDir)
		if scanErr != nil {
			if logger != nil {
				logger.Warn("custom site scan failed", "error_class", fmt.Sprintf("%T", scanErr))
			}
		} else if logger != nil {
			for _, p := range shadowed {
				logger.Warn("custom site asset is shadowed by a reserved application path and will not be served", "path", p)
			}
		}
	}
	s := &Server{config: cfg, db: db, store: st, secretCipher: options.cipher, clients: clients, tokens: tokens, sessions: sessions, identity: identityStore, authClient: authClient, googleVerifier: hostedauth.NewGoogleVerifier(authClient), turnstileVerifier: hostedauth.NewTurnstileVerifier(authClient), googleFlows: hostedauth.NewFlowStore(), googlePending: hostedauth.NewPendingSignupStore(), googleReauth: map[[32]byte]time.Time{}, linkAuth: map[[32]byte]time.Time{}, passkeyReauth: map[[32]byte]time.Time{}, mailer: mailManager, outbox: outbox, adminAccount: options.adminAccount, secretHasher: options.tokenHasher, providers: providers.NewManager(st, registry, logger), oauthFlows: oauth.NewFlowStore(nil), oauthDevices: map[string]*oauthDeviceState{}, oauthPending: map[string]time.Time{}, logger: logger, assets: assets, notifyClient: notifyClient, notifyLastSent: map[string]notificationCooldownEntry{}, notifyInFlight: map[string]bool{}, notifyAdmittedByAccount: map[string]int{}, notifBudget: budgetFor(cfg.Mode), testNotificationLimiter: newLoginLimiter(1, hostedTestNotificationCooldown, hostedTestNotificationCooldown), loginLimiter: newLoginLimiter(5, 15*time.Minute, 15*time.Minute), providerRefreshLimiter: newLoginLimiter(10, 10*time.Minute, 10*time.Minute), setupLimiter: newLoginLimiter(20, time.Minute, time.Minute), wizardEnabled: cfg.Mode != config.ModeHosted && cfg.TillerUser == "" && cfg.TillerUserPassword == "", userLoginIPLimiter: newLoginLimiter(8, 15*time.Minute, 15*time.Minute), userLoginEmailLimiter: newLoginLimiter(8, 15*time.Minute, 15*time.Minute), emailChangeLimiter: newLoginLimiter(3, time.Hour, time.Hour), signupLimiter: newLoginLimiter(20, time.Hour, time.Hour), signupEmailLimiter: newLoginLimiter(5, time.Hour, time.Hour), recoveryIPLimiter: newLoginLimiter(5, time.Hour, time.Hour), recoveryEmailLimiter: newLoginLimiter(5, time.Hour, time.Hour), authRateLimitHashKey: authRateLimitHashKey, clientSelectorLimiter: newLoginLimiter(20, time.Minute, time.Minute), clientAddressLimiter: newLoginLimiter(40, time.Minute, time.Minute), managementTokenSelectorLimiter: newLoginLimiter(20, time.Minute, time.Minute), managementTokenAddressLimiter: newLoginLimiter(40, time.Minute, time.Minute), dashboardLimiter: newWindowLimiter(consoleBudget(cfg), time.Minute), dashboardHeavyLimiter: newWindowLimiter(dashboardHeavyRequestsPerMinute, time.Minute), dashboardLiveLimiter: newWindowLimiter(dashboardLiveConcurrency, time.Minute), reauthLimiter: newLoginLimiter(reauthMaxFailures, reauthFailureWindow, reauthLockout), oauthStartLimiter: newLoginLimiter(10, time.Minute, time.Minute), oauthCallbackLimiter: newLoginLimiter(10, time.Minute, time.Minute), passkeyBeginLimiter: newLoginLimiter(30, time.Minute, time.Minute), backgroundCtx: context.Background(), lastOutcome: map[string]lastOutcome{}, liveHub: &liveHub{outcomeCh: make(chan outcomeEvent, liveOutcomeBuffer), activityCh: make(chan activityEvent, liveOutcomeBuffer), timings: liveTimings{debounce: liveDebounceInterval, idle: liveIdleInterval, sessionCheck: liveSessionCheckInterval}}, inflight: &inflightTracker{clientStates: map[string]inflightState{}, targetStates: map[string]inflightState{}}, cooldown: newCooldownStore(), bodyReads: bodyReadGate{max: maxConcurrentBodyReads, perKey: maxConcurrentBodyReadsPerAccount}, preAuthBodyReads: bodyReadGate{max: maxConcurrentPreAuthBodyReads}, authBodyReads: bodyReadGate{max: maxConcurrentAuthBodyReads}, platformBodyReads: bodyReadGate{max: maxConcurrentPlatformBodyReads}, usageAgg: map[string]*usageAggEntry{}, usageCacheTTL: usageAggregateTTL}
	s.telemetry = options.telemetry
	s.telemetryCounters = options.telemetry.Counters()
	if s.telemetryCounters == nil {
		s.telemetryCounters = new(telemetry.Counters)
	}
	s.feedbackLimiter = newWindowLimiter(feedbackPerHour, time.Hour)
	s.inflight.emit = s.liveHub.emitActivity
	s.liveHub.snapshot = s.buildUsageSnapshot
	s.quota = providerquota.NewPoller(s.providers.Registry().HTTPClient(), s.hydrateQuotaCredential)
	if s.setupRequired() && logger != nil {
		logger.Warn("local instance is unconfigured: complete the setup page to claim it as administrator before exposing this instance; alternatively set TILLER_USERNAME and TILLER_PASSWORD as an automated/recovery bootstrap")
	}
	if cfg.Mode == config.ModeHosted {
		if err := s.SeedLegalDocuments(context.Background()); err != nil && logger != nil {
			logger.Warn("legal document seed failed", "error_class", fmt.Sprintf("%T", err))
		}
		if analytics, loadErr := st.GetPlatformAnalyticsSettings(context.Background()); loadErr == nil {
			s.setPlatformAnalytics(analytics)
		} else if logger != nil {
			logger.Warn("analytics settings load failed", "error_class", fmt.Sprintf("%T", loadErr))
		}
		if preventSearchIndexing, loadErr := st.GetPlatformPreventSearchIndexing(context.Background()); loadErr == nil {
			s.setPlatformPreventSearchIndexing(preventSearchIndexing)
		} else if logger != nil {
			logger.Warn("search indexing setting load failed", "error_class", fmt.Sprintf("%T", loadErr))
		}
	} else if cfg.AdminAPIKey != "" {
		if err := s.seedManagementToken(cfg.AdminAPIKey); err != nil {
			return nil, fmt.Errorf("seed management API token: %w", err)
		}
		if logger != nil {
			logger.Info("seeded the management API boot token from TILLER_ADMIN_API_KEY; rotate it by changing the value and restarting")
		}
	} else {
		// Configuration is authoritative: removing both key sources revokes
		// the persisted environment credential before requests are served.
		if _, err := s.scopeFor(database.LocalAccountID).DeleteManagementToken(context.Background(), bootManagementTokenID); err != nil {
			return nil, fmt.Errorf("remove unconfigured management API token: %w", err)
		}
	}
	return s, nil
}
func (s *Server) StartBackground(ctx context.Context) {
	s.backgroundCtx = ctx
	if s.config.Mode == config.ModeHosted {
		s.umamiEvents = make(chan umamiPageLoad, 64)
		client := hostednet.NewClient(3 * time.Second)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		go s.sendUmamiPageLoads(ctx, client)
	}
	if err := s.storeHandle().ReconcileActivityCleanup(ctx); err != nil && s.logger != nil {
		s.logger.Warn("activity cleanup reconciliation failed", "error_class", fmt.Sprintf("%T", err))
	}
	s.providers.StartScheduler(ctx)
	if s.config.ModelsDevEnabled {
		s.providers.Registry().StartModelsDevRefresh(ctx, filepath.Join(s.config.DataDir, providers.ModelsDevCacheFile()))
	}
	s.clients.StartSweeper(ctx)
	s.tokens.StartSweeper(ctx)
	if s.sessions != nil {
		s.sessions.StartSweeper(ctx)
	}
	if s.identity != nil {
		s.identity.StartSweeper(ctx)
	}
	if s.outbox != nil {
		s.outbox.Start(ctx)
	}
	go s.startLogPruner(ctx)
	s.startLogWriter(ctx)
	go s.startActivityMaintenance(ctx)
	go s.startAuditMaintenance(ctx)
	go s.startMaintenanceScheduler(ctx)
}

// startLogWriter launches the asynchronous Activity writer. It runs only in
// the real deployment (StartBackground); tests that need deterministic reads
// keep the synchronous write path.
func (s *Server) startLogWriter(_ context.Context) {
	w := newLogWriter(s.scopeFor, s.logger)
	s.logWriter = w
	w.start(context.Background())
}

func (s *Server) flushActivity(ctx context.Context) error {
	if s.logWriter == nil {
		return nil
	}
	return s.logWriter.flush(ctx)
}

func (s *Server) finalizeActivityCleanup(ctx context.Context, accountID, clientKeyID string) error {
	cleanupStore := s.storeHandle()
	firstErr := cleanupStore.DeleteActivityRows(ctx, accountID, clientKeyID)
	if s.logWriter != nil {
		if err := s.logWriter.discardAndDrain(ctx, accountID, clientKeyID); err != nil {
			return err
		}
	}
	secondErr := cleanupStore.DeleteActivityRows(ctx, accountID, clientKeyID)
	if secondErr == nil {
		return cleanupStore.RetireActivityCleanup(accountID, clientKeyID)
	}
	if errors.Is(firstErr, store.ErrActivityUnavailable) || errors.Is(secondErr, store.ErrActivityUnavailable) {
		return nil
	}
	return secondErr
}

func (s *Server) StopBackground(ctx context.Context) error {
	if s.logWriter == nil {
		return nil
	}
	return s.logWriter.stop(ctx)
}

func (s *Server) startLogPruner(ctx context.Context) {
	s.pruneRequestLogs(ctx) // run once at startup
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pruneRequestLogs(ctx)
		}
	}
}

// registerPlatformRoutes mounts the platform console API. With
// TILLER_PLATFORM_PORT unset it lives on the main handler; with it set, only
// PlatformHandler mounts it and the main listener answers 404.
func (s *Server) registerPlatformRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/platform/session", s.platformLogin)
	mux.HandleFunc("GET /api/platform/session/probe", s.platformLoginProbe)
	mux.Handle("GET /api/platform/session", s.requirePlatform(http.HandlerFunc(s.platformSessionStatus)))
	mux.Handle("DELETE /api/platform/session", s.requirePlatform(http.HandlerFunc(s.platformLogout)))
	mux.Handle("GET /api/platform/stats", s.requirePlatform(http.HandlerFunc(s.platformStats)))
	mux.Handle("GET /api/platform/settings", s.requirePlatform(http.HandlerFunc(s.platformSettings)))
	mux.Handle("PUT /api/platform/settings", s.requirePlatform(http.HandlerFunc(s.updatePlatformSettings)))
	mux.Handle("GET /api/platform/plans", s.requirePlatform(http.HandlerFunc(s.writePlatformPlans)))
	mux.Handle("PUT /api/platform/signup-plan", s.requirePlatform(http.HandlerFunc(s.writeSignupPlan)))
	mux.Handle("POST /api/platform/plans", s.requirePlatform(http.HandlerFunc(s.writePlatformPlanCreate)))
	mux.Handle("PUT /api/platform/plans/{name}", s.requirePlatform(http.HandlerFunc(s.writePlatformPlanUpdate)))
	mux.Handle("DELETE /api/platform/plans/{name}", s.requirePlatform(http.HandlerFunc(s.writePlatformPlanDelete)))
	mux.Handle("POST /api/platform/accounts/{id}/plan", s.requirePlatform(http.HandlerFunc(s.writeAccountPlanAssign)))
	mux.Handle("GET /api/platform/legal", s.requirePlatform(http.HandlerFunc(s.writePlatformLegalDocs)))
	mux.Handle("PUT /api/platform/legal/{slug}", s.requirePlatform(http.HandlerFunc(s.writePlatformLegalUpdate)))
	mux.Handle("GET /api/platform/users", s.requirePlatform(http.HandlerFunc(s.platformUsers)))
	mux.Handle("GET /api/platform/audit", s.requirePlatform(http.HandlerFunc(s.platformAudit)))
	mux.Handle("GET /api/platform/mail/queue", s.requirePlatform(http.HandlerFunc(s.platformMailQueue)))
	mux.Handle("POST /api/platform/accounts/{id}/suspend", s.requirePlatform(http.HandlerFunc(s.suspendAccount)))
	mux.Handle("POST /api/platform/accounts/{id}/unsuspend", s.requirePlatform(http.HandlerFunc(s.unsuspendAccount)))
	mux.Handle("POST /api/platform/accounts/{id}/sessions/revoke", s.requirePlatform(http.HandlerFunc(s.revokeAccountSessions)))
	mux.Handle("DELETE /api/platform/accounts/{id}", s.requirePlatform(http.HandlerFunc(s.deleteAccount)))
	// Hosted installation telemetry belongs to the platform administrator.
	mux.Handle("GET /api/platform/telemetry", s.requirePlatform(http.HandlerFunc(s.telemetryStatus)))
	mux.Handle("POST /api/platform/telemetry/consent", s.requirePlatform(http.HandlerFunc(s.telemetryConsent)))
	// The operator diagnostics are gated by the platform credential, so they are
	// registered only on a mux that serves it. Registering them on the public
	// mux let a console cookie authenticate a customer-origin request, and would
	// have published heap and goroutine dumps on the public listener as soon as
	// DebugPprof was enabled.
	s.registerDebugRoutes(mux)
}

// registerDebugRoutes adds the operator-only diagnostics to the mux that issues
// the credential that opens them: the console listener (or the main mux when
// the console shares it) in hosted mode, and the admin mux in local mode.
func (s *Server) registerDebugRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/admin/debug/memory", s.requireDebugAdmin(http.HandlerFunc(s.debugMemory)))
	if s.config.DebugPprof {
		mux.Handle("GET "+debugPprofPrefix, s.requireDebugAdmin(http.HandlerFunc(s.debugPprof)))
	}
}

type platformListenerContextKey struct{}

// onPlatformListener reports whether the request arrived on the dedicated
// platform listener rather than the main one.
func onPlatformListener(r *http.Request) bool {
	v, _ := r.Context().Value(platformListenerContextKey{}).(bool)
	return v
}

func isPlatformPath(path string) bool {
	return path == "/platform" || strings.HasPrefix(path, "/platform/") || path == "/api/platform" || strings.HasPrefix(path, "/api/platform/")
}

// PlatformHandler serves the platform console for the dedicated listener
// (TILLER_PLATFORM_PORT). It carries only the console API, the shared SPA
// assets, and the runtime and health probes; every request is tagged so
// origin and cookie handling can follow the address the operator actually
// used instead of the public URL.
func (s *Server) PlatformHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/runtime", s.runtime)
	mux.HandleFunc("GET /health/live", s.liveHealth)
	mux.HandleFunc("GET /health/ready", s.ready)
	s.registerPlatformRoutes(mux)
	mux.Handle("/", s.assets)
	tagged := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), platformListenerContextKey{}, true)))
	})
	return s.securityHeaders(s.requestLog(tagged))
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.managementRoutes = nil
	mux.HandleFunc("GET /api/runtime", s.runtime)
	mux.HandleFunc("GET /health/live", s.liveHealth)
	mux.HandleFunc("GET /health/ready", s.ready)
	mux.HandleFunc("GET /health/version", s.versionHealth)
	mux.HandleFunc("GET /security.txt", s.handleSecurityTxt)
	mux.HandleFunc("GET /.well-known/security.txt", s.handleSecurityTxt)
	if s.config.Mode == config.ModeHosted {
		mux.HandleFunc("GET /api/auth/options", s.authOptions)
		mux.HandleFunc("GET /api/analytics/options", s.analyticsOptions)
		// The isolated analytics document. Registered outside the embedded-
		// asset handler so its frame-specific CSP is authoritative.
		mux.HandleFunc("GET "+analyticsFramePath, s.analyticsFrame)
		mux.HandleFunc("POST /api/auth/signup", s.signup)
		mux.HandleFunc("POST /api/auth/login", s.userLogin)
		mux.HandleFunc("POST /api/auth/passkey/begin", s.passkeyLoginBegin)
		mux.HandleFunc("POST /api/auth/passkey/finish", s.passkeyLoginFinish)
		mux.HandleFunc("POST /api/auth/google/start", s.startGoogleSignIn)
		mux.HandleFunc("GET /api/auth/google/callback", s.googleCallback)
		mux.HandleFunc("POST /api/auth/google/gsi", s.completeGoogleGSI)
		mux.HandleFunc("GET /auth/callback", s.completeProviderOAuthRedirect)
		mux.HandleFunc("POST /api/auth/google/signup/complete", s.completeGoogleSignup)
		mux.HandleFunc("GET /api/legal/{slug}", s.legalDoc)
		mux.Handle("GET /api/auth/session", s.requireUser(http.HandlerFunc(s.userSessionStatus)))
		mux.Handle("DELETE /api/auth/session", s.requireUser(http.HandlerFunc(s.userLogout)))
		mux.HandleFunc("POST /api/auth/verify-email", s.verifyEmail)
		mux.HandleFunc("POST /api/auth/verification/resend", s.resendVerification)
		mux.HandleFunc("POST /api/auth/password-reset/request", s.requestPasswordReset)
		mux.HandleFunc("POST /api/auth/password-reset/confirm", s.confirmPasswordReset)
		mux.HandleFunc("POST /api/auth/email-change/confirm", s.confirmEmailChange)
		mux.Handle("GET /api/auth/account", s.requireUser(http.HandlerFunc(s.accountProfile)))
		mux.Handle("GET /api/auth/account/plan", s.requireUser(http.HandlerFunc(s.writeAccountPlan)))
		mux.Handle("GET /api/auth/account/export", s.requireUser(http.HandlerFunc(s.writeAccountExport)))
		mux.Handle("GET /api/auth/onboarding", s.requireUser(http.HandlerFunc(s.writeOnboardingState)))
		mux.Handle("POST /api/auth/onboarding/dismiss", s.requireUser(http.HandlerFunc(s.setOnboardingDismissed)))
		mux.Handle("POST /api/auth/account/password", s.requireUser(http.HandlerFunc(s.changeOwnPassword)))
		mux.Handle("GET /api/auth/account/passkeys", s.requireUser(http.HandlerFunc(s.passkeyList)))
		mux.Handle("POST /api/auth/account/passkeys/register/begin", s.requireUser(http.HandlerFunc(s.passkeyRegisterBegin)))
		mux.Handle("POST /api/auth/account/passkeys/register/finish", s.requireUser(http.HandlerFunc(s.passkeyRegisterFinish)))
		mux.Handle("POST /api/auth/account/passkeys/rename", s.requireUser(http.HandlerFunc(s.passkeyRename)))
		mux.Handle("POST /api/auth/account/passkeys/delete", s.requireUser(http.HandlerFunc(s.passkeyDelete)))
		mux.Handle("POST /api/auth/account/passkeys/password-signin", s.requireUser(http.HandlerFunc(s.setPasswordSignIn)))
		mux.Handle("POST /api/auth/account/passkeys/reauth/begin", s.requireUser(http.HandlerFunc(s.passkeyReauthBegin)))
		mux.Handle("POST /api/auth/account/passkeys/reauth/finish", s.requireUser(http.HandlerFunc(s.passkeyReauthFinish)))
		mux.Handle("POST /api/auth/account/email", s.requireUser(http.HandlerFunc(s.requestOwnEmailChange)))
		mux.Handle("POST /api/auth/google/link/start", s.requireUser(http.HandlerFunc(s.startGoogleLink)))
		mux.Handle("POST /api/auth/google/reauth/start", s.requireUser(http.HandlerFunc(s.startGoogleReauth)))
		mux.Handle("DELETE /api/auth/account/google", s.requireUser(http.HandlerFunc(s.unlinkGoogle)))
		mux.Handle("POST /api/auth/account/sessions/revoke-all", s.requireUser(http.HandlerFunc(s.revokeOwnSessions)))
		mux.Handle("DELETE /api/auth/account", s.requireUser(http.HandlerFunc(s.deleteOwnAccount)))
		if s.config.PlatformPort == 0 {
			s.registerPlatformRoutes(mux)
		}
	} else {
		mux.HandleFunc("POST /api/admin/session", s.login)
		mux.Handle("GET /api/admin/session", s.requireAdmin(http.HandlerFunc(s.sessionStatus)))
		mux.Handle("DELETE /api/admin/session", s.requireAdmin(http.HandlerFunc(s.logout)))
		mux.Handle("GET /api/admin/activity/storage", s.requireAdmin(http.HandlerFunc(s.getActivityStorage)))
		mux.Handle("DELETE /api/admin/activity/storage/{category}", s.requireAdmin(http.HandlerFunc(s.clearActivityStorage)))
		// First-run bootstrap: the route exists only while the instance has no
		// credential at all. Once configured it 404s, so it can never act as a
		// backdoor. It owns its own same-origin/rate-limit/one-shot write.
		mux.HandleFunc("POST /api/admin/setup", s.setup)
		// First-run onboarding wizard state. Unlike hosted, these are behind
		// requireAdmin because local mode is single-operator; the wizard
		// itself is the same dialog as hosted.
		mux.Handle("GET /api/auth/onboarding", s.requireAdmin(http.HandlerFunc(s.writeOnboardingState)))
		mux.Handle("POST /api/auth/onboarding/dismiss", s.requireAdmin(http.HandlerFunc(s.setOnboardingDismissed)))
		// Local operator account view (identity + passkeys) for the Settings →
		// Account panel. Reuses the hosted AccountProfile shape against the
		// single local operator user.
		mux.Handle("GET /api/admin/account", s.requireAdminUser(http.HandlerFunc(s.localAccountProfile)))
		// Passkeys are available in local mode when TILLER_PUBLIC_URL is set
		// (the routes 501 otherwise). Login is unauthenticated; management is
		// behind requireAdminUser, which resolves the single local operator.
		mux.HandleFunc("POST /api/auth/passkey/begin", s.passkeyLoginBegin)
		mux.HandleFunc("POST /api/auth/passkey/finish", s.passkeyLoginFinish)
		mux.Handle("GET /api/auth/account/passkeys", s.requireAdminUser(http.HandlerFunc(s.passkeyList)))
		mux.Handle("POST /api/auth/account/passkeys/register/begin", s.requireAdminUser(http.HandlerFunc(s.passkeyRegisterBegin)))
		mux.Handle("POST /api/auth/account/passkeys/register/finish", s.requireAdminUser(http.HandlerFunc(s.passkeyRegisterFinish)))
		mux.Handle("POST /api/auth/account/passkeys/rename", s.requireAdminUser(http.HandlerFunc(s.passkeyRename)))
		mux.Handle("POST /api/auth/account/passkeys/delete", s.requireAdminUser(http.HandlerFunc(s.passkeyDelete)))
		mux.Handle("POST /api/auth/account/passkeys/password-signin", s.requireAdminUser(http.HandlerFunc(s.setPasswordSignIn)))
		mux.Handle("POST /api/auth/account/passkeys/reauth/begin", s.requireAdminUser(http.HandlerFunc(s.passkeyReauthBegin)))
		mux.Handle("POST /api/auth/account/passkeys/reauth/finish", s.requireAdminUser(http.HandlerFunc(s.passkeyReauthFinish)))
		// Local mode has no separate console listener, so the operator-only
		// diagnostics live on the admin mux.
		s.registerDebugRoutes(mux)
	}
	if s.config.Mode == config.ModeHosted {
		mux.Handle("GET /api/admin/audit", s.requireUser(http.HandlerFunc(s.accountAudit)))
	} else {
		mux.Handle("GET /api/admin/backup/export", s.requireAdmin(http.HandlerFunc(s.exportBackup)))
		// Self-hosted installation telemetry: the administrator's browser
		// session only (never a management token). Hosted mode has no such
		// route, so tenants cannot read or change platform telemetry.
		mux.Handle("GET /api/admin/telemetry", s.requireAdmin(http.HandlerFunc(s.telemetryStatus)))
		mux.Handle("POST /api/admin/telemetry/consent", s.requireAdmin(http.HandlerFunc(s.telemetryConsent)))
	}
	// Feedback: any signed-in console user, local or hosted tenant.
	mux.Handle("GET /api/admin/feedback", s.requireAdmin(http.HandlerFunc(s.feedbackInfo)))
	mux.Handle("POST /api/admin/feedback", s.requireAdmin(http.HandlerFunc(s.feedbackSubmit)))
	{
		// Management API token lifecycle (local and hosted; hosted adds step-up,
		// expiry, tier and count limits in the handlers). Cookie-only by design: an API token
		// can never list, mint, re-scope, rotate, or revoke tokens, including
		// itself. The self endpoint is the one token-accessible route with no
		// scope requirement (read-only introspection).
		mux.Handle("GET /api/admin/api-tokens", s.requireAdmin(http.HandlerFunc(s.listManagementTokens)))
		mux.Handle("POST /api/admin/api-tokens", s.requireAdmin(http.HandlerFunc(s.createManagementToken)))
		mux.Handle("POST /api/admin/api-tokens/revoke-all", s.requireAdmin(http.HandlerFunc(s.revokeAllManagementTokens)))
		mux.Handle("GET /api/admin/api-tokens/self", s.requireManage("", 0, http.HandlerFunc(s.managementTokenSelf)))
		mux.Handle("PATCH /api/admin/api-tokens/{id}", s.requireAdmin(http.HandlerFunc(s.updateManagementToken)))
		mux.Handle("DELETE /api/admin/api-tokens/{id}", s.requireAdmin(http.HandlerFunc(s.deleteManagementToken)))
		mux.Handle("POST /api/admin/api-tokens/{id}/rotate", s.requireAdmin(http.HandlerFunc(s.rotateManagementToken)))
	}
	{
		// Public usage guide for the management API (local and hosted), served
		// at the API base itself so a copied "API path" always lands somewhere
		// useful (HTML for humans, markdown for agents that request
		// text/markdown). It carries no secrets and is generated from the
		// registered routes, so it cannot drift from what the server enforces.
		mux.HandleFunc("GET /api", s.managementGuide)
		mux.HandleFunc("GET /api/admin", s.managementGuide)
		// Machine-readable discovery and OpenAPI for host SDKs, agents and
		// embedding probes.
		mux.HandleFunc("GET /api.json", s.managementDiscovery)
		mux.HandleFunc("GET /api/openapi.json", s.managementOpenAPI)
	}
	// Resource-management surface. requireManage accepts the browser admin
	// session (with CSRF) or a management API token with the required scope
	// (local mode). Identity, backup-export, debug, setup, and the live SSE
	// route stay plain requireAdmin: management tokens can never reach them.
	s.handleManage(mux, "GET /api/admin/provider-types", "providers", auth.ScopeRead, http.HandlerFunc(s.providerTypes))
	s.handleManage(mux, "GET /api/admin/providers", "providers", auth.ScopeRead, http.HandlerFunc(s.listProviders))
	s.handleManage(mux, "POST /api/admin/providers", "providers", auth.ScopeWrite, http.HandlerFunc(s.createProvider))
	s.handleManage(mux, "PATCH /api/admin/providers/{id}", "providers", auth.ScopeWrite, http.HandlerFunc(s.updateProvider))
	s.handleManage(mux, "DELETE /api/admin/providers/{id}", "providers", auth.ScopeDelete, http.HandlerFunc(s.deleteProvider))
	s.handleManage(mux, "PUT /api/admin/providers/{id}/credential", "providers", auth.ScopeWrite, http.HandlerFunc(s.replaceProviderCredential))
	s.handleManage(mux, "POST /api/admin/providers/{id}/oauth/start", "providers", auth.ScopeWrite, http.HandlerFunc(s.startProviderOAuth))
	s.handleManage(mux, "POST /api/admin/providers/{id}/oauth/callback", "providers", auth.ScopeWrite, http.HandlerFunc(s.completeProviderOAuth))
	s.handleManage(mux, "GET /api/admin/providers/{id}/oauth/status", "providers", auth.ScopeRead, http.HandlerFunc(s.providerOAuthStatus))
	s.handleManage(mux, "DELETE /api/admin/providers/{id}/oauth", "providers", auth.ScopeDelete, http.HandlerFunc(s.disconnectProviderOAuth))

	s.handleManage(mux, "POST /api/admin/providers/{id}/refresh", "providers", auth.ScopeWrite, http.HandlerFunc(s.refreshProvider))
	s.handleManage(mux, "POST /api/admin/providers/{id}/models", "providers", auth.ScopeWrite, http.HandlerFunc(s.addManualModel))
	s.handleManage(mux, "GET /api/admin/providers/{id}/models", "providers", auth.ScopeRead, http.HandlerFunc(s.listProviderModels))
	s.handleManage(mux, "GET /api/admin/providers/{id}/models/lookup", "providers", auth.ScopeRead, http.HandlerFunc(s.lookupManualModel))
	s.handleManage(mux, "DELETE /api/admin/models/{id}", "providers", auth.ScopeDelete, http.HandlerFunc(s.deleteManualModel))
	s.handleManage(mux, "GET /api/admin/models", "providers", auth.ScopeRead, http.HandlerFunc(s.listAllModels))
	s.handleManage(mux, "GET /api/admin/virtual-groups", "virtual", auth.ScopeRead, http.HandlerFunc(s.listVirtualGroups))
	s.handleManage(mux, "POST /api/admin/virtual-groups", "virtual", auth.ScopeWrite, http.HandlerFunc(s.createVirtualGroup))
	s.handleManage(mux, "PATCH /api/admin/virtual-groups/{id}", "virtual", auth.ScopeWrite, http.HandlerFunc(s.updateVirtualGroup))
	s.handleManage(mux, "DELETE /api/admin/virtual-groups/{id}", "virtual", auth.ScopeDelete, http.HandlerFunc(s.deleteVirtualGroup))
	s.handleManage(mux, "GET /api/admin/virtual-models", "virtual", auth.ScopeRead, http.HandlerFunc(s.listVirtualModels))
	s.handleManage(mux, "POST /api/admin/virtual-models", "virtual", auth.ScopeWrite, http.HandlerFunc(s.createVirtualModel))
	s.handleManage(mux, "PATCH /api/admin/virtual-models/{id}", "virtual", auth.ScopeWrite, http.HandlerFunc(s.updateVirtualModel))
	s.handleManage(mux, "DELETE /api/admin/virtual-models/{id}", "virtual", auth.ScopeDelete, http.HandlerFunc(s.deleteVirtualModel))
	s.handleManage(mux, "GET /api/admin/client-keys", "client_keys", auth.ScopeRead, http.HandlerFunc(s.listClientKeys))
	s.handleManage(mux, "POST /api/admin/client-keys", "client_keys", auth.ScopeWrite, http.HandlerFunc(s.createClientKey))
	s.handleManage(mux, "PATCH /api/admin/client-keys/{id}", "client_keys", auth.ScopeWrite, http.HandlerFunc(s.updateClientKey))
	s.handleManage(mux, "DELETE /api/admin/client-keys/{id}", "client_keys", auth.ScopeDelete, http.HandlerFunc(s.deleteClientKey))
	s.handleManage(mux, "POST /api/admin/client-keys/{id}/rotate", "client_keys", auth.ScopeWrite, http.HandlerFunc(s.rotateClientKey))
	s.handleManage(mux, "GET /api/admin/client-keys/{id}/permissions", "client_keys", auth.ScopeRead, http.HandlerFunc(s.getPermissions))
	s.handleManage(mux, "PUT /api/admin/client-keys/{id}/permissions", "client_keys", auth.ScopeWrite, http.HandlerFunc(s.updatePermissions))
	s.handleManage(mux, "GET /api/admin/catalogue-templates", "client_keys", auth.ScopeRead, http.HandlerFunc(s.listTemplates))
	s.handleManage(mux, "POST /api/admin/catalogue-templates", "client_keys", auth.ScopeWrite, http.HandlerFunc(s.createTemplate))
	s.handleManage(mux, "GET /api/admin/catalogue-templates/{id}", "client_keys", auth.ScopeRead, http.HandlerFunc(s.getTemplate))
	s.handleManage(mux, "PATCH /api/admin/catalogue-templates/{id}", "client_keys", auth.ScopeWrite, http.HandlerFunc(s.updateTemplate))
	s.handleManage(mux, "DELETE /api/admin/catalogue-templates/{id}", "client_keys", auth.ScopeDelete, http.HandlerFunc(s.deleteTemplate))
	s.handleManage(mux, "GET /api/admin/catalogue-templates/{id}/permissions", "client_keys", auth.ScopeRead, http.HandlerFunc(s.getTemplatePermissions))
	s.handleManage(mux, "PUT /api/admin/catalogue-templates/{id}/permissions", "client_keys", auth.ScopeWrite, http.HandlerFunc(s.updateTemplatePermissions))
	s.handleManage(mux, "GET /api/admin/client-keys/{id}/activity", "monitoring", auth.ScopeRead, http.HandlerFunc(s.listActivity))
	s.handleManage(mux, "GET /api/admin/client-keys/{id}/activity/export", "monitoring", auth.ScopeRead, http.HandlerFunc(s.exportClientActivityCSV))
	s.handleManage(mux, "DELETE /api/admin/client-keys/{id}/activity", "monitoring", auth.ScopeDelete, http.HandlerFunc(s.clearActivity))
	s.handleManage(mux, "GET /api/admin/virtual-models/{id}/activity", "monitoring", auth.ScopeRead, http.HandlerFunc(s.listVirtualActivity))
	s.handleManage(mux, "GET /api/admin/virtual-models/{id}/activity/export", "monitoring", auth.ScopeRead, http.HandlerFunc(s.exportVirtualActivityCSV))
	s.handleManage(mux, "GET /api/admin/models/{id}/activity", "monitoring", auth.ScopeRead, http.HandlerFunc(s.listRealModelActivity))
	s.handleManage(mux, "GET /api/admin/models/{id}/activity/export", "monitoring", auth.ScopeRead, http.HandlerFunc(s.exportRealModelActivityCSV))
	s.handleManage(mux, "GET /api/admin/settings", "settings", auth.ScopeRead, http.HandlerFunc(s.getSettings))
	s.handleManage(mux, "PUT /api/admin/settings", "settings", auth.ScopeWrite, http.HandlerFunc(s.updateSettings))
	s.handleManage(mux, "POST /api/admin/notifications/test", "settings", auth.ScopeWrite, http.HandlerFunc(s.sendTestNotification))
	s.handleManage(mux, "GET /api/admin/usage", "monitoring", auth.ScopeRead, http.HandlerFunc(s.usage))
	s.handleManage(mux, "GET /api/admin/quota", "monitoring", auth.ScopeRead, http.HandlerFunc(s.quotaEndpoint))
	mux.Handle("GET /api/admin/clients-view", s.requireAdmin(http.HandlerFunc(s.clientsView)))
	mux.Handle("GET /api/admin/live", s.requireAdmin(http.HandlerFunc(s.live)))
	mux.Handle("GET /api/admin/live/requests", s.requireAdmin(http.HandlerFunc(s.liveRequests)))
	mux.Handle("POST /api/admin/live/requests/reconcile", s.requireAdmin(http.HandlerFunc(s.reconcileLiveRequests)))
	s.handleManage(mux, "GET /api/admin/activity", "monitoring", auth.ScopeRead, http.HandlerFunc(s.listGlobalActivity))
	s.handleManage(mux, "GET /api/admin/activity/export", "monitoring", auth.ScopeRead, http.HandlerFunc(s.exportGlobalActivityCSV))
	s.handleManage(mux, "GET /api/admin/activity/{id}/attempts", "monitoring", auth.ScopeRead, http.HandlerFunc(s.listRequestAttempts))
	s.handleManage(mux, "GET /api/admin/activity/{id}/bodies", "monitoring", auth.ScopeRead, http.HandlerFunc(s.getActivityBodies))
	s.handleManage(mux, "GET /api/admin/cooldown", "monitoring", auth.ScopeRead, http.HandlerFunc(s.cooldownStatus))
	s.handleManage(mux, "DELETE /api/admin/cooldown", "monitoring", auth.ScopeDelete, http.HandlerFunc(s.clearCooldown))
	s.handleManage(mux, "GET /api/admin/health", "monitoring", auth.ScopeRead, http.HandlerFunc(s.adminHealth))
	mux.Handle("GET /v1/models", s.requireClient(http.HandlerFunc(s.clientModels), false))
	mux.Handle("GET /v1/models/{model...}", s.requireClient(http.HandlerFunc(s.clientModel), false))
	mux.Handle("POST /v1/chat/completions", s.requireClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.proxy(w, r, providers.ProtocolChat) }), false))
	mux.Handle("POST /v1/responses", s.requireClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.proxy(w, r, providers.ProtocolResponses) }), false))
	mux.Handle("POST /v1/messages", s.requireClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.proxy(w, r, providers.ProtocolMessages) }), true))
	if s.config.Mode == config.ModeHosted {
		mux.HandleFunc("/", s.countHostedPage)
	} else {
		mux.Handle("/", s.assets)
	}
	var handler http.Handler = mux
	if s.config.Mode == config.ModeHosted && s.config.PlatformPort != 0 {
		// The console has its own listener; make sure the SPA route and any
		// stray platform path cannot be served here.
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isPlatformPath(r.URL.Path) {
				http.NotFound(w, r)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}
	return s.securityHeaders(s.requestLog(handler))
}

func (s *Server) liveHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "live"})
}
func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Ready(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

// versionHealth is deliberately public and contains only non-sensitive build
// metadata, like the other health endpoints.
func (s *Server) versionHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"version": buildversion.Version, "commit": buildversion.Commit})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.requireSameOrigin(w, r) {
		return
	}
	key := clientIP(r, s.config.TrustedProxies)
	if s.loginLimiter.locked(key) {
		adminError(w, http.StatusTooManyRequests, "rate_limited", "Too many failed login attempts. Try again later.")
		return
	}
	var input struct{ Username, Password string }
	if err := s.decodeAuthJSON(w, r, &input, authRequestMaxBytes); err != nil {
		respondDecodeError(w, err)
		return
	}
	// The operator credential lives in the local operator's users row (unified
	// with hosted storage). The environment credentials are synced into it at
	// boot (env wins, invalidating sessions), and the first-run wizard writes it
	// directly, so the stored row is the single source of truth.
	operator, err := s.identity.AuthenticateLocalOperator(r.Context(), input.Username, input.Password)
	if err != nil {
		// An install that predates the operator row (or one whose row cannot be
		// resolved) still has the legacy credential fingerprint; fall back so no
		// existing login breaks.
		if s.sessions.VerifyCredential(input.Username, input.Password) {
			operator, err = s.reconcileLocalOperator(r.Context(), input.Username, input.Password)
		}
	}
	if err != nil || operator.ID == "" {
		if s.loginLimiter.recordFailure(key) {
			adminError(w, http.StatusTooManyRequests, "rate_limited", "Too many failed login attempts. Try again later.")
			return
		}
		adminError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid administrator credentials.")
		return
	}
	s.loginLimiter.success(key)
	session, err := s.sessions.Create()
	if err != nil {
		adminError(w, 500, "internal_error", "Could not create session.")
		return
	}
	s.setSessionCookie(w, r, session.Token, session.ExpiresAt)
	username := s.adminUsername()
	s.notifyAdminEvent(database.LocalAccountID, eventAdminLogin, fmt.Sprintf("User: %s\nIP: %s", username, clientIP(r, s.config.TrustedProxies)))
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "username": username, "csrf_token": session.CSRFToken, "expires_at": session.ExpiresAt.UTC()})
}

// webauthnConfigFor derives the relying-party configuration from the public
// HTTPS origin. The RP id is the host with any port removed (WebAuthn scopes a
// credential to a registrable domain); the origin is the exact PublicURL.
func webauthnConfigFor(publicURL string) (identity.WebAuthnConfig, error) {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" {
		return identity.WebAuthnConfig{}, errors.New("invalid public URL")
	}
	rpID := u.Hostname()
	if rpID == "" {
		return identity.WebAuthnConfig{}, errors.New("public URL has no hostname")
	}
	return identity.WebAuthnConfig{RPDisplayName: "Tiller", RPID: rpID, Origins: []string{"https://" + u.Host}}, nil
}

// reconcileLocalOperator lazily creates the local operator users row for an
// install that authenticated against the legacy credential fingerprint but has
// no operator row yet (e.g. an in-place upgrade that predates the unified
// storage). The stored hash is reused, so the credential is unchanged. The
// password argument is only used if no stored hash is available.
func (s *Server) reconcileLocalOperator(ctx context.Context, username, password string) (identity.User, error) {
	if _, hash := s.sessions.StoredCredential(); hash != "" {
		return s.identity.EnsureLocalOperator(ctx, username, "", hash)
	}
	return s.identity.EnsureLocalOperator(ctx, username, password, "")
}

// adminUsername is the operator identity shown in the UI and login
// notifications. Environment credentials win while they are set; otherwise the
// username persisted by the first-run wizard is used, so identity survives a
// restart with no environment configured.
func (s *Server) adminUsername() string {
	if s.config.TillerUser != "" {
		return s.config.TillerUser
	}
	if s.sessions != nil {
		if stored := s.sessions.AdminUsername(); stored != "" {
			return stored
		}
	}
	return "admin"
}

// setSessionCookie writes the admin session cookie. Refreshing it on every
// authenticated request keeps the browser cookie's MaxAge in sync with the
// server-side sliding expiry, so active use extends the session across browser
// reopen rather than the cookie expiring 30 days after login.
//
// CodeQL: the conditional Secure flag below is an accepted, intentional local
// HTTP-compatibility decision (CWE-614), not an oversight. This cookie is the
// standalone/local-mode authentication boundary, and plain-HTTP LAN
// deployments are deliberately supported, so Secure=true unconditionally would
// break login there. Secure is set when the request is actually secure —
// direct TLS, or X-Forwarded-Proto=https from a configured TrustedProxies peer
// (see secureRequest) — or when TILLER_ADMIN_COOKIE_SECURE=true forces it.
// Hosted authentication does not use this cookie: __Host-tiller_session,
// __Host-tiller_platform_session and the hosted Google cookies always set
// Secure=true unconditionally.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: s.secureRequest(r) || s.config.AdminCookieSecure, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: int(time.Until(expires).Seconds())})
}

func (s *Server) sessionStatus(w http.ResponseWriter, r *http.Request) {
	session := r.Context().Value(adminSessionKey).(auth.Session)
	writeJSON(w, 200, map[string]any{"authenticated": true, "username": s.adminUsername(), "csrf_token": session.CSRFToken, "expires_at": session.ExpiresAt.UTC()})
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.Delete(cookie.Value)
	}
	// The Secure flag must match setSessionCookie so the browser also clears a
	// Secure cookie; see setSessionCookie for why it is conditional (accepted
	// CWE-614 local HTTP-compatibility decision).
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: s.secureRequest(r) || s.config.AdminCookieSecure, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	if s.config.Mode == config.ModeHosted {
		return s.requireUser(next)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			adminError(w, 401, "unauthorized", "Authentication required.")
			return
		}
		session, ok := s.sessions.Get(cookie.Value)
		if !ok {
			adminError(w, 401, "unauthorized", "Authentication required.")
			return
		}
		// Refresh the cookie so the browser tracks the sliding session expiry.
		s.setSessionCookie(w, r, cookie.Value, session.ExpiresAt)
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.sessions.CheckCSRF(session, r.Header.Get("X-CSRF-Token")) {
			adminError(w, 403, "csrf_failed", "A valid CSRF token is required.")
			return
		}
		// Phase 1 local mode: the env-admin session owns the single implicit
		// local account. Hosted mode (Phase 3) will resolve the account owned by
		// the authenticated user instead; an injected resolver (tests) stands in.
		accountID := database.LocalAccountID
		if s.adminAccount != nil {
			accountID = s.adminAccount(session)
		}
		ctx := context.WithValue(r.Context(), adminSessionKey, session)
		ctx = context.WithValue(ctx, accountKey, accountID)
		stampRequestPrincipal(r, "admin", accountID)
		release, ok := s.chargeDashboardBudget(w, r, accountID)
		if !ok {
			return
		}
		defer release()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireManage wraps a resource-management route so it accepts either the
// browser admin session (cookie + CSRF, exactly as before) or a management API
// token (`Authorization: Bearer mt-tr-…`, local mode only).
//
// The two authentication paths are exclusive:
//   - no Authorization header: the existing cookie path runs unchanged,
//     including CSRF and same-origin checks;
//   - an Authorization header: the token path runs exclusively. An invalid,
//     expired, or disabled token is terminal — it never falls back to cookie
//     authentication, and the token path never reads or refreshes cookies.
//     CSRF is skipped because a bearer credential is not browser-ambient: an
//     attacker cannot set the header without already holding the token.
//
// area is the required resource area and tier the Scope* constant. An empty
// area means the route requires a valid token but no scope grant (used only by
// the self-introspection endpoint).
//
// Hosted mode accepts the same two principals: the cookie path is requireUser
// (via requireAdmin) and the token path is account-scoped by the token row.
func (s *Server) requireManage(area string, tier int, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Any Authorization header selects the token path, even a non-Bearer
		// one: a request must never silently downgrade to cookie auth.
		if _, present := r.Header["Authorization"]; !present {
			// The cookie path is requireAdmin, which already charges the account
			// budget. Charging here as well would silently halve the allowance for
			// every management route.
			s.requireAdmin(next).ServeHTTP(w, r)
			return
		}
		s.requireManagementToken(w, r, area, tier, next)
	})
}

// requireManagementToken is the bearer-only half of requireManage. It is
// reachable only when an Authorization header was present.
func (s *Server) requireManagementToken(w http.ResponseWriter, r *http.Request, area string, tier int, next http.Handler) {
	raw := bearerToken(r.Header.Get("Authorization"))
	selector, _, parsed := auth.ParseManagementToken(raw)
	address := s.requestClientIP(r)
	unauthorized := func(code, message string) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="tiller-management"`)
		adminError(w, 401, code, message)
	}
	if !parsed || s.managementTokenSelectorLimiter.locked(selector) || s.managementTokenAddressLimiter.locked(address) {
		unauthorized("invalid_api_token", "Invalid API token.")
		return
	}
	identity, err := s.tokens.AuthenticateContext(r.Context(), raw)
	switch {
	case errors.Is(err, auth.ErrManagementTokenExpired):
		unauthorized("token_expired", "This API token has expired.")
		return
	case errors.Is(err, auth.ErrManagementTokenInvalid):
		locked := s.managementTokenSelectorLimiter.recordFailure(selector)
		locked = s.managementTokenAddressLimiter.recordFailure(address) || locked
		if locked {
			w.Header().Set("Retry-After", "60")
			adminError(w, http.StatusTooManyRequests, "authentication_rate_limited", "Too many failed authentication attempts. Try again later.")
			return
		}
		unauthorized("invalid_api_token", "Invalid API token.")
		return
	case err != nil:
		w.Header().Set("Retry-After", "1")
		adminError(w, http.StatusTooManyRequests, "rate_limited", "Authentication temporarily unavailable.")
		return
	}
	s.managementTokenSelectorLimiter.success(selector)
	s.managementTokenAddressLimiter.success(address)
	release, ok := s.chargeDashboardBudget(w, r, identity.AccountID)
	if !ok {
		return
	}
	defer release()
	if area != "" && !identity.Allows(area, tier) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{
			"code":     "insufficient_scope",
			"message":  "This API token does not have the required access.",
			"required": area + ":" + managementTierName(tier),
		}})
		return
	}
	ctx := context.WithValue(r.Context(), managementTokenKey, identity)
	ctx = context.WithValue(ctx, accountKey, identity.AccountID)
	stampRequestPrincipal(r, "api_token", identity.AccountID)
	next.ServeHTTP(w, r.WithContext(ctx))
}

// managementTierName names a scope tier for the insufficient_scope error.
func managementTierName(tier int) string {
	switch tier {
	case auth.ScopeRead:
		return "read"
	case auth.ScopeWrite:
		return "write"
	case auth.ScopeDelete:
		return "delete"
	default:
		return "none"
	}
}

// requireAdminUser resolves the authenticated administrator to the identity
// User the hosted passkey handlers expect and injects it as userKey, then calls
// next. In hosted mode it is requireUser (which already sets userKey). In local
// mode the admin session owns the single local operator user; this bridges the
// two so the shared passkey-management handlers work unchanged. It reports 404
// when no operator user exists (an install that has not completed setup).
func (s *Server) requireAdminUser(next http.Handler) http.Handler {
	if s.config.Mode == config.ModeHosted {
		return s.requireUser(next)
	}
	return s.requireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := s.identity.LocalOperatorUser(r.Context())
		if err != nil {
			adminError(w, http.StatusConflict, "operator_not_ready", "The local operator identity is not set up yet.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	}))
}

// scope returns the account-scoped store handle for the request. The account
// is taken from the verified principal attached by the auth middleware.
//
// In local mode a request that reaches a handler without a principal is a
// routing bug, but there is exactly one implicit account, so it falls back to
// the local account id. Hosted mode must never do that: a missing principal
// there would silently resolve to the local account and cross the tenant
// boundary, so it fails closed to an empty (never-matching) account instead.
func (s *Server) scope(r *http.Request) *store.Scope {
	accountID, _ := r.Context().Value(accountKey).(string)
	if accountID == "" {
		if s.config.Mode == config.ModeHosted {
			if s.logger != nil {
				s.logger.Warn("hosted request reached handler without a verified account principal")
			}
			return s.storeHandle().For("")
		}
		accountID = database.LocalAccountID
	}
	return s.storeHandle().For(accountID)
}

// scopeFor returns an account-scoped handle for background work that runs
// outside a request context.
func (s *Server) scopeFor(accountID string) *store.Scope {
	return s.storeHandle().For(accountID)
}

// storeHandle returns the configured tenant store, or a thin wrapper over the
// server's DB when a Server was constructed directly (tests). Production always
// goes through New, which sets store.
func (s *Server) storeHandle() *store.Store {
	if s.store == nil {
		opts := []store.Option{store.WithActivityDB(s.db.Activity)}
		if s.secretCipher != nil {
			opts = append(opts, store.WithCipher(s.secretCipher))
		}
		return store.New(s.db.SQL, opts...)
	}
	return s.store
}

func (s *Server) requireClient(next http.Handler, anthropic bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := bearerToken(r.Header.Get("Authorization"))
		if raw == "" && anthropic {
			raw = r.Header.Get("x-api-key")
		}
		selector, _, parsed := auth.ParseKey(raw)
		address := s.requestClientIP(r)
		if !parsed || s.clientSelectorLimiter.locked(selector) || s.clientAddressLimiter.locked(address) {
			inferenceError(w, 401, "authentication_error", "invalid_api_key", "Invalid API key.", anthropic)
			return
		}
		identity, ok, available := s.clients.AuthenticateContext(r.Context(), raw)
		if !available {
			w.Header().Set("Retry-After", "1")
			inferenceError(w, http.StatusTooManyRequests, "rate_limited", "authentication_temporarily_unavailable", "Authentication temporarily unavailable.", anthropic)
			return
		}
		if !ok {
			locked := s.clientSelectorLimiter.recordFailure(selector)
			locked = s.clientAddressLimiter.recordFailure(address) || locked
			if locked {
				w.Header().Set("Retry-After", "60")
				inferenceError(w, http.StatusTooManyRequests, "rate_limited", "authentication_rate_limited", "Too many failed authentication attempts. Try again later.", anthropic)
				return
			}
			inferenceError(w, 401, "authentication_error", "invalid_api_key", "Invalid API key.", anthropic)
			return
		}
		s.clientSelectorLimiter.success(selector)
		s.clientAddressLimiter.success(address)
		ctx := context.WithValue(r.Context(), clientKey, identity)
		ctx = context.WithValue(ctx, accountKey, identity.AccountID)
		stampRequestPrincipal(r, "client", identity.AccountID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// secureRequest reports whether the request arrived over a secure channel so
// the admin session cookie can be marked Secure. A direct TLS connection is
// always secure. When behind a reverse proxy, X-Forwarded-Proto is only trusted
// if the direct peer is within the configured trusted-proxy CIDR, so a client
// cannot force Secure-cookie semantics on a plaintext connection by spoofing the
// header.
func (s *Server) secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if len(s.config.TrustedProxies) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !trustedProxyContains(s.config.TrustedProxies, addr) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

// sameOriginRequest is the browser-binding check for the JSON auth endpoints.
// A cross-site form/script cannot set Origin to the target's own origin, so a
// present Origin must match the origin the request was served from: the
// configured PublicURL in hosted mode, otherwise the request's own
// scheme://Host. A missing Origin is allowed for non-browser clients (they
// still must send a JSON content type); a present Sec-Fetch-Site of
// "same-origin" or "none" is also accepted.
//
// One narrow local-mode exception: behind an HTTPS-terminating reverse proxy
// (NPM/Caddy) the browser Origin is https://Host while this server sees plain
// HTTP with the Host preserved. That scheme-only mismatch is accepted only
// when Fetch Metadata explicitly reports Sec-Fetch-Site: same-origin and the
// Origin is a clean serialized origin (no credentials, path, query, or
// fragment) whose host and port exactly match the request Host. No forwarded
// header is trusted for this, and there is no fallback when Fetch Metadata is
// absent. Hosted mode (including the dedicated platform listener) is
// unchanged.
func (s *Server) sameOriginRequest(r *http.Request) bool {
	site := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
	if site != "" {
		if !strings.EqualFold(site, "same-origin") && !strings.EqualFold(site, "none") {
			return false
		}
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	if s.config.Mode == config.ModeHosted && !onPlatformListener(r) {
		publicURL, err := url.Parse(s.config.PublicURL)
		if err != nil || publicURL.Host == "" {
			return false
		}
		return strings.EqualFold(parsed.Scheme, publicURL.Scheme) && strings.EqualFold(parsed.Host, publicURL.Host)
	}
	scheme := "http"
	if s.secureRequest(r) {
		scheme = "https"
	}
	if strings.EqualFold(parsed.Scheme, scheme) && strings.EqualFold(parsed.Host, r.Host) {
		return true
	}
	if s.config.Mode != config.ModeHosted && scheme == "http" && strings.EqualFold(parsed.Scheme, "https") && strings.EqualFold(site, "same-origin") && parsed.User == nil && parsed.Opaque == "" && parsed.Path == "" && parsed.RawQuery == "" && !parsed.ForceQuery && parsed.Fragment == "" {
		return strings.EqualFold(parsed.Host, r.Host)
	}
	return false
}

// tenantKey joins an account id with a tenant-variable cache/state key so a
// value for one account can never be served to another.
func tenantKey(accountID, id string) string {
	return accountID + "\x00" + id
}

// rowAccountID resolves the account for a log row, defaulting a row that was
// built without one (older code path or a unit test) to the implicit local
// account.
func rowAccountID(row *logRow) string {
	if row == nil || row.accountID == "" {
		return database.LocalAccountID
	}
	return row.accountID
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// requestClientIP returns the client address suitable for forwarding to an
// anonymous provider. Forwarded headers are accepted only from the configured
// trusted proxy; otherwise the direct peer address is used. Resolution always
// goes through the canonical clientIP walker.
//
// X-Real-IP is deliberately NOT consulted. The peer check proves only that the
// request arrived through the proxy -- it cannot prove the proxy authored the
// header. A proxy that does not overwrite an inbound X-Real-IP therefore lets a
// client choose this value, and it keys the client-address authentication
// limiter in requireClient. The X-Forwarded-For walk is safe because the
// reference proxy appends to it and the walker discards client-injected
// leftmost hops.
func (s *Server) requestClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if host == "" {
		return ""
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || !trustedProxyContains(s.config.TrustedProxies, peer) {
		return host
	}
	return clientIP(r, s.config.TrustedProxies)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		csp := "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
		if s.config.Mode == config.ModeHosted {
			// HSTS is hosted-only: the local appliance serves plain HTTP on the
			// LAN by design, so it must never advertise an HTTPS-only policy.
			// No includeSubDomains — an operator may run unrelated services on
			// sibling subdomains and this app cannot vouch for them.
			// (../docs/pre_saas_release_review.md TR-008.)
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
			if s.platformPreventSearchIndexing() {
				w.Header().Set("X-Robots-Tag", "noindex, nofollow")
			}
			csp = "default-src 'self'; script-src 'self' https://challenges.cloudflare.com https://accounts.google.com; style-src 'self' 'unsafe-inline' https://accounts.google.com; img-src 'self' data: https://*.googleusercontent.com; connect-src 'self' https://challenges.cloudflare.com https://accounts.google.com; frame-src 'self' https://challenges.cloudflare.com https://accounts.google.com; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
			// The operator's analytics origin is deliberately NOT added to this
			// document's policy. Third-party analytics runs in the
			// /analytics-frame.html sandboxed iframe, which receives its own
			// policy (see analyticsFrameCSP). Widening this document instead
			// would give any code running here -- including a compromised vendor
			// script -- a credential-bearing connect-src to the API, which is the
			// entire point of isolating it in a frame.
		}
		w.Header().Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

// requestInfo carries per-request authenticated attribution from the auth
// middleware out to the request log line. requestLog wraps the mux OUTSIDE the
// auth middleware, so the log line cannot see the context values the
// middleware sets; a pointer stashed in the context closes that gap (the
// middleware mutates, the tail reads). The account id is the pseudonymous
// account UUID — never an email, client key name, or credential.
// (../docs/pre_saas_release_review.md TR-014.)
type requestInfo struct {
	// AccountID is the verified principal's account, set by the auth
	// middleware. Empty for unauthenticated paths.
	accountID string
	// principalKind names the authenticated plane for the log line:
	// "admin", "user", "platform", or "client".
	principalKind string
}

// requestInfoKey is a value-type context key so requests can carry their own
// info struct without colliding with package-level identity keys.
type requestInfoKey struct{}

// requestInfoContext installs the requestInfo the middleware can mutate and
// the request log can read after the handler returns.
func requestInfoContext(ctx context.Context) (context.Context, *requestInfo) {
	info := &requestInfo{}
	return context.WithValue(ctx, requestInfoKey{}, info), info
}

// stampRequestInfo resolves the caller's requestInfo and records the
// principal. The first stamp wins: only one auth middleware wraps a given
// route (requireAdmin delegates to requireUser in hosted mode, but then
// requireUser is the one that runs).
func stampRequestPrincipal(r *http.Request, kind, accountID string) {
	if info, ok := r.Context().Value(requestInfoKey{}).(*requestInfo); ok && info.accountID == "" {
		info.accountID, info.principalKind = accountID, kind
	}
}

func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		with, info := requestInfoContext(r.Context())
		next.ServeHTTP(w, r.WithContext(with))
		if strings.HasPrefix(r.URL.Path, "/health/") {
			return
		}
		// The account id is a generated UUID, not user-identifying by itself;
		// it exists to correlate a request line with the account it served.
		args := []any{"method", r.Method, "path", r.URL.Path, "duration_ms", time.Since(start).Milliseconds()}
		if info.accountID != "" {
			args = append(args, "account_id", info.accountID, "principal", info.principalKind)
		}
		s.logger.Info("http request", args...)
	})
}

// adminRequestMaxBytes bounds a console write body. These endpoints carry
// configuration documents (a provider, a virtual model, a legal page), so 4 MiB
// is generous; it is deliberately far below the old 32 MiB, which let a modest
// burst of admin requests hold hundreds of megabytes of unread bodies.
const adminRequestMaxBytes = 4 << 20

// decodeJSON decodes a console write body under the inbound admission gate.
//
// Every JSON endpoint that can carry a large body funnels through here, which is
// where the gate belongs: applying it per route is what left the management
// writes outside it. The gate is the same inference gate, keyed per account, so
// a tenant's body reads are bounded without touching another tenant's or the
// inference path's capacity.
func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	key := bodyGateKey(r)
	if !s.bodyReads.acquire(key) {
		return errBodyReadBusy
	}
	defer s.bodyReads.release(key)
	return decodeJSONBody(w, r, target, adminRequestMaxBytes, false)
}

// bodyGateKey is the admission key for one request body: the account when the
// request is authenticated, otherwise one shared key for console and platform
// writes, which are not account-scoped.
func bodyGateKey(r *http.Request) string {
	if accountID, _ := r.Context().Value(accountKey).(string); accountID != "" {
		return accountID
	}
	return "console"
}

// decodeAdminJSONLimit is decodeJSON with an explicit byte cap, for console
// writes whose body is smaller than the admin default. It acquires the same
// admission gate and inherits the same read deadline, so no console write can
// sit outside them just because it wants a tighter cap.
func (s *Server) decodeAdminJSONLimit(w http.ResponseWriter, r *http.Request, target any, maxBytes int64) error {
	key := bodyGateKey(r)
	if !s.bodyReads.acquire(key) {
		return errBodyReadBusy
	}
	defer s.bodyReads.release(key)
	return decodeJSONBody(w, r, target, maxBytes, false)
}

// decodeAuthJSON decodes an authentication-surface body (login, signup,
// password reset, email change, passkey management, platform login) under an
// admission gate. An authenticated request charges its account's share of the
// inference gate; an unauthenticated one charges a separate auth pool, so
// anonymous traffic can neither park unbounded bodies nor consume the capacity
// inference depends on.
//
// Auth endpoints require a JSON content type: without it a cross-site HTML form
// can post an enctype=text/plain body that is still valid JSON ("JSON CSRF").
// decodeJSON intentionally does not impose that, so admin/provider endpoints
// keep their broader accepted types.
func (s *Server) decodeAuthJSON(w http.ResponseWriter, r *http.Request, target any, maxBytes int64) error {
	if !jsonContentType(r.Header.Get("Content-Type")) {
		return errors.New("request body must be valid JSON")
	}
	// Three separate planes, in order: the operator console, a tenant account,
	// then anonymous auth traffic. The console is authenticated without an
	// account, so without its own pool an anonymous flood on the public
	// listener would refuse the operator's writes.
	gate, key := &s.authBodyReads, ""
	switch {
	case onPlatformListener(r):
		gate, key = &s.platformBodyReads, ""
	case r.Context().Value(accountKey) != nil:
		if accountID, _ := r.Context().Value(accountKey).(string); accountID != "" {
			gate, key = &s.bodyReads, accountID
		}
	}
	if !gate.acquire(key) {
		return errBodyReadBusy
	}
	defer gate.release(key)
	return decodeJSONBody(w, r, target, maxBytes, true)
}

// jsonContentType reports whether a Content-Type header names application/json,
// ignoring any parameters such as "; charset=utf-8".
func jsonContentType(value string) bool {
	mediaType := strings.TrimSpace(strings.SplitN(value, ";", 2)[0])
	return strings.EqualFold(mediaType, "application/json")
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, target any, maxBytes int64, requireSingleValue bool) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	// Bound the body read so an incomplete body cannot hold a connection
	// indefinitely. This affects every JSON endpoint, including the
	// unauthenticated auth routes, whose rate limiters are only charged after a
	// completed decode. The deadline is per read and resets on progress, so a
	// slow but progressing upload is unaffected.
	var decodeErr error
	readErr := withBodyReadDeadline(w, func() error {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(target); err != nil {
			// A read-deadline timeout is a stalled upload, not malformed JSON:
			// surface it so the caller can answer 408 rather than 400.
			if isTimeoutError(err) {
				return err
			}
			decodeErr = errors.New("request body must be valid JSON")
			return nil
		}
		if requireSingleValue {
			var trailing any
			if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
				decodeErr = errors.New("request body must contain one JSON value")
				return nil
			}
		}
		return nil
	})
	if readErr != nil && isTimeoutError(readErr) {
		return errBodyReadTimeout
	}
	return decodeErr
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func adminError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": message}})
}
func inferenceError(w http.ResponseWriter, status int, errType, code, message string, anthropic bool) {
	if st, msg, ok := limitErrorDetail(code); ok {
		status, message = st, msg
	}
	if anthropic {
		writeJSON(w, status, map[string]any{"type": "error", "error": map[string]any{"type": errType, "message": message, "code": code}})
		return
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"type": errType, "code": code, "message": message}})
}
func bearerToken(header string) string {
	parts := strings.Fields(header)
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

func pagination(r *http.Request) (limit, offset int, search string) {
	limit = 50
	if _, err := fmt.Sscanf(r.URL.Query().Get("limit"), "%d", &limit); err != nil || limit < 1 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if _, err := fmt.Sscanf(r.URL.Query().Get("offset"), "%d", &offset); err != nil || offset < 0 {
		offset = 0
	}
	// Cap offset so a huge skip cannot force the database to walk the whole
	// table. A client that needs to page deeper than this should refine its
	// search or use the activity export.
	const maxOffset = 10000
	if offset > maxOffset {
		offset = maxOffset
	}
	search = strings.TrimSpace(r.URL.Query().Get("search"))
	return
}

// backupContentType returns a safe Content-Type for a backup download.
// mime.TypeByExtension can return an empty string for some extensions (e.g.
// ".db" is not always registered), so fall back to a generic binary type
// rather than leaving the header blank.
func backupContentType(ext string) string {
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func scanBool(v int) bool { return v != 0 }

func (s *Server) exportBackup(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(s.config.DataDir, "backups")
	path, err := s.db.Backup(r.Context(), dir)
	if err != nil {
		adminError(w, 500, "backup_failed", "Could not create a consistent backup.")
		return
	}
	defer os.Remove(path)
	w.Header().Set("Content-Type", backupContentType(".db"))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(path)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tiller-Secret-Material", "provider-credentials")
	http.ServeFile(w, r, path)
}
