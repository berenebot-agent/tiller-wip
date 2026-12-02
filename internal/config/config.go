package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tiller-router/tiller-router/internal/dnsfallback"
)

// Mode is the deployment mode. Local is the default and preserves the
// self-hosted appliance behaviour; hosted enables the multi-tenant user stack.
type Mode string

const (
	ModeLocal  Mode = "local"
	ModeHosted Mode = "hosted"
)

// minPlatformPasswordLen is the shortest accepted hosted platform-admin password.
const minPlatformPasswordLen = 16

// MailBootstrap is the optional mail configuration supplied via environment
// variables. It is used once, as a seed, when the platform has no persisted
// mail configuration; the database is authoritative after that. Secrets here
// are never returned by an API.
type MailBootstrap struct {
	Provider     string // "smtp"
	From         string
	FromName     string // optional display name for the From header
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	SMTPMode     string // "starttls" or "implicit"
}

// Configured reports whether any mail bootstrap setting was supplied.
func (m MailBootstrap) Configured() bool {
	return m.Provider != "" || m.From != "" || m.SMTPHost != ""
}

// DefaultHostedMaxStreamDuration is the per-request time limit in hosted mode.
const DefaultHostedMaxStreamDuration = 10 * time.Minute

type Config struct {
	// Mode selects local (default) or hosted. An unset/empty TILLER_MODE is
	// local, so existing deployments keep their behaviour unchanged.
	Mode Mode
	// PublicURL is the public HTTPS origin used to build verification and
	// password-reset links. It is required in hosted mode and must be an
	// origin only (no path/query/fragment/credentials/wildcard). It is never
	// derived from request headers.
	PublicURL string
	// UserSessionTTL is the sliding lifetime of a hosted customer session.
	UserSessionTTL time.Duration
	// PlatformSessionTTL is the sliding lifetime of a hosted platform-operator
	// session. It is deliberately shorter than the customer default: the
	// operator console is the highest-privilege surface, so a stolen session
	// cookie has a bounded window (../docs/pre_saas_release_review.md TR-010).
	PlatformSessionTTL time.Duration
	// Mail is the optional bootstrap seed for mail delivery.
	Mail MailBootstrap
	// TillerUser and TillerUserPassword are the local operator credential
	// (env TILLER_USERNAME / TILLER_PASSWORD). In hosted mode they are the
	// optional one-time bootstrap credentials that migrate the existing local
	// account into the first hosted customer. The legacy TILLER_ADMIN_USERNAME
	// / TILLER_ADMIN_PASSWORD names are still accepted, with a deprecation
	// warning, so an existing deployment never breaks on rename.
	TillerUser         string
	TillerUserPassword string
	// TillerPlatformAdminUser and TillerPlatformAdminPassword are the hosted
	// platform-console credentials (env TILLER_PLATFORM_ADMIN_USERNAME /
	// TILLER_PLATFORM_ADMIN_PASSWORD). They are environment-only and carry no
	// account authority.
	TillerPlatformAdminUser     string
	TillerPlatformAdminPassword string
	AdminCookieSecure           bool
	// ConsoleRequestsPerMinute overrides the per-account console request budget
	// (env TILLER_CONSOLE_REQUESTS_PER_MINUTE). Zero keeps the built-in default.
	// Self-hosted only: hosted mode rejects it so the budget stays a platform
	// control. It exists for the browser suite, whose back-to-back UI traffic
	// exceeds a budget sized for a person at a console.
	ConsoleRequestsPerMinute int
	AdminSessionTTL          time.Duration
	DataDir                  string
	// TelemetryDeployment is the optional deployment-method label sent with
	// opt-in telemetry (env TILLER_TELEMETRY_DEPLOYMENT; the image sets
	// "docker"). An invalid label is omitted with a warning.
	TelemetryDeployment string
	ListenAddr          string
	TrustedProxies      []netip.Prefix
	// MaxSignups caps the number of hosted accounts that self-service signup
	// can create. 0 means no cap. Set with TILLER_MAX_SIGNUPS. Best-effort: the
	// check precedes account creation, so concurrent signups may slightly overshoot.
	MaxSignups int
	// MaxStreamDuration bounds one inference request end to end, including a
	// streaming response. 0 means no limit. Defaults to 10 minutes in hosted
	// mode and unlimited otherwise. Set with TILLER_MAX_STREAM_DURATION
	// (a Go duration such as "10m"; "0" disables).
	MaxStreamDuration time.Duration
	// PlatformPort, when non-zero (TILLER_PLATFORM_PORT), serves the platform
	// console on its own listener on this port and removes it from the main
	// listener. Zero keeps the console on the main port. Hosted mode only.
	PlatformPort     int
	ModelsDevEnabled bool
	LogLevel         string
	// DNSFallbackServers are tried after supplied DNS servers fail. A nil
	// list disables failover; valid positive/negative replies never fall back.
	DNSFallbackServers []string
	// DebugPprof enables the admin-gated memory/pprof debug endpoints. It is
	// off by default and only turns on when TILLER_DEBUG_PPROF is explicitly
	// true, so a normal deployment never exposes profiling surfaces.
	DebugPprof bool
	// CustomSiteEnabled switches hosted mode from the embedded landing page to
	// the operator-supplied site at <DataDir>/site. Local mode always keeps the
	// embedded admin application at the root.
	CustomSiteEnabled bool
	// ClientKeyCacheTTL is how long a verified client key is trusted by the
	// in-memory auth cache. Verification is immediate on a cache miss and
	// entries renew on use, so this bounds verification cost at scale. Any
	// client-key mutation invalidates the cache regardless of TTL.
	ClientKeyCacheTTL time.Duration
	// SessionCacheTTL is the equivalent in-memory cache window for admin
	// sessions. Session revocation is immediate regardless of TTL.
	SessionCacheTTL time.Duration
	// BackupDir is where scheduled central-database snapshots are written.
	// Defaults to <DataDir>/backups.
	BackupDir string
	// BackupInterval is how often the maintenance pass runs: a core snapshot
	// (verified and pruned) followed by in-place compaction of both databases.
	// Zero disables the whole pass, including compaction.
	BackupInterval time.Duration
	// BackupRetention is how long snapshots are kept before pruning. Off-host
	// copies are the operator's responsibility (see docs/backup_restore_runbook.md).
	BackupRetention time.Duration
	// BackupIncludeActivity includes the separate Activity database in restore points.
	BackupIncludeActivity bool
	// MasterKey is the raw TILLER_MASTER_KEY value (base64 of 32 random
	// bytes). MasterKeyFile is the raw TILLER_MASTER_KEY_FILE path. The file
	// takes precedence. When both are empty, the key is loaded from
	// <DataDir>/master.key or generated there (see internal/crypto).
	MasterKey     string
	MasterKeyFile string
	// AdminAPIKey and AdminAPIKeyFile are the optional management API boot
	// seed (env TILLER_ADMIN_API_KEY / TILLER_ADMIN_API_KEY_FILE; the file
	// takes precedence). When set in local mode, the router seeds a single
	// full-power management token at boot so an embedding host can provision
	// the instance entirely over the API with no browser. The seed value is
	// never logged. Hosted mode ignores it.
	AdminAPIKey     string
	AdminAPIKeyFile string
	// Deprecations lists configuration notices to surface at startup: a
	// legacy env var that was honoured, or a legacy var that was ignored
	// because the new name was also set. Load always succeeds; the caller
	// decides how loudly to report these.
	Deprecations []string
}

func Load() (Config, error) {
	c := Config{
		TillerUser:                  os.Getenv("TILLER_USERNAME"),
		TillerUserPassword:          os.Getenv("TILLER_PASSWORD"),
		TillerPlatformAdminUser:     os.Getenv("TILLER_PLATFORM_ADMIN_USERNAME"),
		TillerPlatformAdminPassword: os.Getenv("TILLER_PLATFORM_ADMIN_PASSWORD"),
		AdminCookieSecure:           false,
		AdminSessionTTL:             30 * 24 * time.Hour,
		UserSessionTTL:              30 * 24 * time.Hour,
		PlatformSessionTTL:          12 * time.Hour,
		// Verified keys/sessions are cached in memory and renewed on use, so a
		// longer window cuts hash-verification CPU with no revocation penalty:
		// explicit invalidation is independent of the TTL.
		ClientKeyCacheTTL:   15 * time.Minute,
		SessionCacheTTL:     5 * time.Minute,
		DataDir:             envDefault("TILLER_DATA_DIR", "/data"),
		ListenAddr:          envDefault("TILLER_LISTEN_ADDR", ":8080"),
		ModelsDevEnabled:    true,
		LogLevel:            envDefault("TILLER_LOG_LEVEL", "info"),
		BackupInterval:      6 * time.Hour,
		BackupRetention:     7 * 24 * time.Hour,
		MasterKey:           os.Getenv("TILLER_MASTER_KEY"),
		MasterKeyFile:       os.Getenv("TILLER_MASTER_KEY_FILE"),
		AdminAPIKey:         os.Getenv("TILLER_ADMIN_API_KEY"),
		AdminAPIKeyFile:     os.Getenv("TILLER_ADMIN_API_KEY_FILE"),
		TelemetryDeployment: strings.ToLower(strings.TrimSpace(os.Getenv("TILLER_TELEMETRY_DEPLOYMENT"))),
	}
	c.Deprecations = append(c.Deprecations, resolveLegacyCredentials(&c)...)
	servers, err := dnsfallback.ParseServers(os.Getenv("TILLER_DNS_FALLBACK_SERVERS"))
	if err != nil {
		return Config{}, fmt.Errorf("TILLER_DNS_FALLBACK_SERVERS: %w", err)
	}
	c.DNSFallbackServers = servers
	switch c.LogLevel = strings.ToLower(c.LogLevel); c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return Config{}, fmt.Errorf("TILLER_LOG_LEVEL must be debug, info, warn, or error, got %q", c.LogLevel)
	}
	// Mode is opt-in: unset/empty means local, so existing self-hosted
	// deployments keep their behaviour with no new configuration.
	switch raw := strings.ToLower(strings.TrimSpace(os.Getenv("TILLER_MODE"))); raw {
	case "", string(ModeLocal):
		c.Mode = ModeLocal
	case string(ModeHosted):
		c.Mode = ModeHosted
	default:
		return Config{}, fmt.Errorf("TILLER_MODE must be local or hosted, got %q", raw)
	}
	if raw := strings.TrimSpace(os.Getenv("TILLER_PUBLIC_URL")); raw != "" {
		origin, err := validatePublicURL(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_PUBLIC_URL: %w", err)
		}
		c.PublicURL = origin
	}
	if raw := os.Getenv("TILLER_USER_SESSION_TTL"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_USER_SESSION_TTL: %w", err)
		}
		if v <= 0 {
			return Config{}, fmt.Errorf("TILLER_USER_SESSION_TTL must be positive, got %q", raw)
		}
		c.UserSessionTTL = v
	}
	if raw := os.Getenv("TILLER_PLATFORM_SESSION_TTL"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_PLATFORM_SESSION_TTL: %w", err)
		}
		if v <= 0 {
			return Config{}, fmt.Errorf("TILLER_PLATFORM_SESSION_TTL must be positive, got %q", raw)
		}
		c.PlatformSessionTTL = v
	}
	mail, err := loadMailBootstrap()
	if err != nil {
		return Config{}, err
	}
	c.Mail = mail
	if c.Mode == ModeHosted && c.PublicURL == "" {
		return Config{}, errors.New("TILLER_PUBLIC_URL is required in hosted mode")
	}
	if c.Mode == ModeHosted && (c.AdminAPIKey != "" || c.AdminAPIKeyFile != "") {
		return Config{}, errors.New("TILLER_ADMIN_API_KEY / TILLER_ADMIN_API_KEY_FILE are local-mode only; hosted instances have no management API tokens")
	}
	// Resolve the management API boot seed up front, mirroring the master-key
	// precedence (file over env). The value is never logged.
	if c.Mode == ModeLocal {
		if f := strings.TrimSpace(c.AdminAPIKeyFile); f != "" {
			raw, err := os.ReadFile(f)
			if err != nil {
				return Config{}, fmt.Errorf("read TILLER_ADMIN_API_KEY_FILE: %w", err)
			}
			c.AdminAPIKey = strings.TrimSpace(string(raw))
			c.AdminAPIKeyFile = f
		}
		if c.AdminAPIKey != "" && !looksLikeManagementToken(c.AdminAPIKey) {
			return Config{}, errors.New("TILLER_ADMIN_API_KEY is not a valid management token (expected mt-tr-<selector>.<secret>)")
		}
	}
	if raw := os.Getenv("TILLER_ADMIN_COOKIE_SECURE"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_ADMIN_COOKIE_SECURE: %w", err)
		}
		c.AdminCookieSecure = v
	}
	if raw := os.Getenv("TILLER_ADMIN_SESSION_TTL"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_ADMIN_SESSION_TTL: %w", err)
		}
		c.AdminSessionTTL = v
	}
	if raw := os.Getenv("TILLER_CLIENT_KEY_CACHE_TTL"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_CLIENT_KEY_CACHE_TTL: %w", err)
		}
		if v <= 0 {
			return Config{}, fmt.Errorf("TILLER_CLIENT_KEY_CACHE_TTL must be positive, got %q", raw)
		}
		c.ClientKeyCacheTTL = clampCacheTTL(v)
	}
	if raw := os.Getenv("TILLER_SESSION_CACHE_TTL"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_SESSION_CACHE_TTL: %w", err)
		}
		if v <= 0 {
			return Config{}, fmt.Errorf("TILLER_SESSION_CACHE_TTL must be positive, got %q", raw)
		}
		c.SessionCacheTTL = clampCacheTTL(v)
	}
	// TILLER_TRUSTED_PROXY lists the reverse proxies whose forwarded headers
	// are trusted, comma-separated. Each entry is a CIDR or a bare address
	// (treated as a single-host prefix). Forwarded headers are honoured only
	// when the direct peer is inside the list, so a spoofable header can never
	// be trusted from an untrusted peer. Multiple entries matter when a CDN
	// sits in front of the proxy: every edge range must be listed or the
	// X-Forwarded-For walk stops at the edge address and collapses all users
	// onto it. Hosted mode requires at least one; local mode may leave it unset
	// to disable proxy-header trust.
	if raw := os.Getenv("TILLER_TRUSTED_PROXY"); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if strings.Contains(part, "/") {
				parsed, err := netip.ParsePrefix(part)
				if err != nil {
					return Config{}, fmt.Errorf("TILLER_TRUSTED_PROXY: %w", err)
				}
				c.TrustedProxies = append(c.TrustedProxies, parsed.Masked())
				continue
			}
			addr, err := netip.ParseAddr(part)
			if err != nil {
				return Config{}, fmt.Errorf("TILLER_TRUSTED_PROXY: %w", err)
			}
			c.TrustedProxies = append(c.TrustedProxies, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	if c.Mode == ModeHosted && len(c.TrustedProxies) == 0 {
		return Config{}, errors.New("TILLER_TRUSTED_PROXY is required in hosted mode and must identify the direct reverse proxy")
	}
	if raw := strings.TrimSpace(os.Getenv("TILLER_PLATFORM_PORT")); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return Config{}, fmt.Errorf("TILLER_PLATFORM_PORT must be a port number between 1 and 65535, got %q", raw)
		}
		if c.Mode != ModeHosted {
			return Config{}, errors.New("TILLER_PLATFORM_PORT only applies in hosted mode")
		}
		if _, mainPort, splitErr := net.SplitHostPort(c.ListenAddr); splitErr == nil && mainPort == strconv.Itoa(port) {
			return Config{}, errors.New("TILLER_PLATFORM_PORT must differ from the port in TILLER_LISTEN_ADDR")
		}
		c.PlatformPort = port
	}
	if raw := os.Getenv("TILLER_MODELS_DEV_ENABLED"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_MODELS_DEV_ENABLED: %w", err)
		}
		c.ModelsDevEnabled = v
	}
	if raw := os.Getenv("TILLER_DEBUG_PPROF"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_DEBUG_PPROF: %w", err)
		}
		c.DebugPprof = v
	}
	if raw := os.Getenv("TILLER_CUSTOM_SITE_ENABLED"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_CUSTOM_SITE_ENABLED: %w", err)
		}
		c.CustomSiteEnabled = v
	}
	if c.Mode == ModeHosted && c.DebugPprof && (strings.TrimSpace(c.TillerPlatformAdminUser) == "" || c.TillerPlatformAdminPassword == "") {
		return Config{}, errors.New("TILLER_DEBUG_PPROF=true requires TILLER_PLATFORM_ADMIN_USERNAME and TILLER_PLATFORM_ADMIN_PASSWORD in hosted mode")
	}
	if raw := strings.TrimSpace(os.Getenv("TILLER_CONSOLE_REQUESTS_PER_MINUTE")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return Config{}, errors.New("TILLER_CONSOLE_REQUESTS_PER_MINUTE must be a positive integer")
		}
		if c.Mode == ModeHosted {
			return Config{}, errors.New("TILLER_CONSOLE_REQUESTS_PER_MINUTE is not allowed in hosted mode")
		}
		c.ConsoleRequestsPerMinute = n
	}
	if raw := strings.TrimSpace(os.Getenv("TILLER_MAX_SIGNUPS")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return Config{}, errors.New("TILLER_MAX_SIGNUPS must be a non-negative integer")
		}
		c.MaxSignups = n
	}
	if c.Mode == ModeHosted {
		c.MaxStreamDuration = DefaultHostedMaxStreamDuration
	}
	if raw := strings.TrimSpace(os.Getenv("TILLER_MAX_STREAM_DURATION")); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil && raw == "0" {
			v, err = 0, nil
		}
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_MAX_STREAM_DURATION: %w", err)
		}
		if v < 0 {
			return Config{}, fmt.Errorf("TILLER_MAX_STREAM_DURATION must not be negative, got %q", raw)
		}
		c.MaxStreamDuration = v
	}
	if raw := os.Getenv("TILLER_BACKUP_INTERVAL"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_BACKUP_INTERVAL: %w", err)
		}
		if v < 0 {
			return Config{}, fmt.Errorf("TILLER_BACKUP_INTERVAL must not be negative, got %q", raw)
		}
		c.BackupInterval = v
	}
	if raw := os.Getenv("TILLER_BACKUP_INCLUDE_ACTIVITY"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_BACKUP_INCLUDE_ACTIVITY: %w", err)
		}
		c.BackupIncludeActivity = v
	}
	if raw := os.Getenv("TILLER_BACKUP_RETENTION"); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TILLER_BACKUP_RETENTION: %w", err)
		}
		if v < 0 {
			return Config{}, fmt.Errorf("TILLER_BACKUP_RETENTION must not be negative, got %q", raw)
		}
		c.BackupRetention = v
	}
	if raw := os.Getenv("TILLER_BACKUP_DIR"); raw != "" {
		c.BackupDir = raw
	}
	if c.Mode == ModeLocal {
		// Local admin credentials are optional: a fresh install with neither
		// set starts unconfigured and serves the first-run setup. Setting only
		// one is always an error, so a half-configured .env fails loud rather
		// than silently leaving the instance claimable.
		if (c.TillerUser == "") != (c.TillerUserPassword == "") {
			return Config{}, errors.New("TILLER_USERNAME and TILLER_PASSWORD must be provided together")
		}
	} else {
		if c.TillerPlatformAdminUser == "" || c.TillerPlatformAdminPassword == "" {
			return Config{}, errors.New("TILLER_PLATFORM_ADMIN_USERNAME and TILLER_PLATFORM_ADMIN_PASSWORD are required in hosted mode")
		}
		// The platform console controls every tenant and is guarded by one shared
		// password with no second factor, so refuse a guessable one at boot.
		if len(c.TillerPlatformAdminPassword) < minPlatformPasswordLen {
			return Config{}, fmt.Errorf("TILLER_PLATFORM_ADMIN_PASSWORD must be at least %d characters in hosted mode", minPlatformPasswordLen)
		}
		if err := validatePlatformUsername(c.TillerPlatformAdminUser); err != nil {
			return Config{}, fmt.Errorf("TILLER_PLATFORM_ADMIN_USERNAME: %w", err)
		}
		if (c.TillerUser == "") != (c.TillerUserPassword == "") {
			return Config{}, errors.New("TILLER_USERNAME and TILLER_PASSWORD must be provided together for hosted bootstrap")
		}
	}
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return Config{}, fmt.Errorf("create data directory: %w", err)
	}
	abs, err := filepath.Abs(c.DataDir)
	if err != nil {
		return Config{}, fmt.Errorf("resolve data directory: %w", err)
	}
	c.DataDir = abs
	if c.BackupDir == "" {
		c.BackupDir = filepath.Join(c.DataDir, "backups")
	} else {
		absBackup, err := filepath.Abs(c.BackupDir)
		if err != nil {
			return Config{}, fmt.Errorf("resolve backup directory: %w", err)
		}
		c.BackupDir = absBackup
	}
	return c, nil
}

func validatePlatformUsername(value string) error {
	if len(value) < 3 || len(value) > 64 {
		return errors.New("must be 3 to 64 characters")
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != '-' {
			return errors.New("may contain only letters, numbers, dot, underscore, and hyphen")
		}
	}
	return nil
}

// resolveLegacyCredentials applies the pre-rename TILLER_ADMIN_USERNAME /
// TILLER_ADMIN_PASSWORD values onto the TILLER_USERNAME / TILLER_PASSWORD
// fields when the new names are unset, and reports a deprecation for any
// legacy var that was seen. The new names always win: if both are set the
// legacy value is ignored and that is reported too, so a half-migrated .env
// never silently changes which credential the router trusts. It returns the
// notices to surface at startup and never returns an error, so an existing
// deployment keeps running through the rename.
func resolveLegacyCredentials(c *Config) []string {
	var notices []string
	type pair struct {
		name    string
		value   *string
		current string
	}
	for _, p := range []pair{
		{"TILLER_ADMIN_USERNAME", &c.TillerUser, c.TillerUser},
		{"TILLER_ADMIN_PASSWORD", &c.TillerUserPassword, c.TillerUserPassword},
	} {
		legacy := os.Getenv(p.name)
		if legacy == "" {
			continue
		}
		newName := strings.Replace(p.name, "TILLER_ADMIN_", "TILLER_", 1)
		if p.current == "" {
			*p.value = legacy
			notices = append(notices, fmt.Sprintf("%s is deprecated; rename it to %s", p.name, newName))
		} else {
			notices = append(notices, fmt.Sprintf("%s is deprecated and was ignored because %s is set; remove %s", p.name, newName, p.name))
		}
	}
	return notices
}

// validatePublicURL normalizes and validates TILLER_PUBLIC_URL. Only an HTTPS
// origin is accepted: no path (beyond "/"), query, fragment, credentials, or
// wildcard host. Auth links are built from this value, so it must never be
// attacker-controllable.
func validatePublicURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("must use https")
	}
	if u.Host == "" {
		return "", errors.New("missing host")
	}
	if u.User != nil {
		return "", errors.New("must not contain credentials")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("must be an origin only (no path)")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("must be an origin only (no query or fragment)")
	}
	if strings.Contains(u.Host, "*") {
		return "", errors.New("must not contain a wildcard host")
	}
	return "https://" + u.Host, nil
}

// loadMailBootstrap reads the optional mail seed from the environment. When no
// mail setting is present it returns the zero value. When any is present the
// configuration must be complete and internally consistent so a half-configured
// deployment fails at startup rather than at first send.
func loadMailBootstrap() (MailBootstrap, error) {
	m := MailBootstrap{
		Provider:     strings.ToLower(strings.TrimSpace(os.Getenv("TILLER_MAIL_PROVIDER"))),
		From:         strings.TrimSpace(os.Getenv("TILLER_MAIL_FROM")),
		FromName:     strings.TrimSpace(os.Getenv("TILLER_MAIL_FROM_NAME")),
		SMTPHost:     strings.TrimSpace(os.Getenv("TILLER_MAIL_SMTP_HOST")),
		SMTPUsername: strings.TrimSpace(os.Getenv("TILLER_MAIL_SMTP_USERNAME")),
		SMTPPassword: os.Getenv("TILLER_MAIL_SMTP_PASSWORD"),
		SMTPMode:     strings.ToLower(strings.TrimSpace(os.Getenv("TILLER_MAIL_SMTP_MODE"))),
	}
	if !m.Configured() {
		return MailBootstrap{}, nil
	}
	if m.Provider != "smtp" {
		return MailBootstrap{}, fmt.Errorf("TILLER_MAIL_PROVIDER must be smtp, got %q", m.Provider)
	}
	if m.From == "" {
		return MailBootstrap{}, errors.New("TILLER_MAIL_FROM is required when mail is configured")
	}
	if strings.ContainsAny(m.FromName, "\r\n") {
		return MailBootstrap{}, errors.New("TILLER_MAIL_FROM_NAME must not contain newlines")
	}
	if m.SMTPHost == "" {
		return MailBootstrap{}, errors.New("TILLER_MAIL_SMTP_HOST is required for the smtp provider")
	}
	if m.SMTPMode == "" {
		m.SMTPMode = "starttls"
	}
	switch m.SMTPMode {
	case "starttls", "implicit":
	default:
		return MailBootstrap{}, fmt.Errorf("TILLER_MAIL_SMTP_MODE must be starttls or implicit, got %q", m.SMTPMode)
	}
	if raw := strings.TrimSpace(os.Getenv("TILLER_MAIL_SMTP_PORT")); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return MailBootstrap{}, fmt.Errorf("TILLER_MAIL_SMTP_PORT must be a valid port, got %q", raw)
		}
		m.SMTPPort = port
	}
	if m.SMTPPort == 0 {
		if m.SMTPMode == "implicit" {
			m.SMTPPort = 465
		} else {
			m.SMTPPort = 587
		}
	}
	if m.SMTPUsername != "" && m.SMTPPassword == "" {
		return MailBootstrap{}, errors.New("TILLER_MAIL_SMTP_PASSWORD is required when TILLER_MAIL_SMTP_USERNAME is set")
	}
	return m, nil
}

// clampCacheTTL bounds a configured auth-cache TTL so a typo cannot pin an
// entry (and the identity it trusts) for an unbounded time. The 24h ceiling is
// well above any sensible value; 1s is the floor for meaningful caching.
func clampCacheTTL(v time.Duration) time.Duration {
	const (
		minTTL = time.Second
		maxTTL = 24 * time.Hour
	)
	if v < minTTL {
		return minTTL
	}
	if v > maxTTL {
		return maxTTL
	}
	return v
}

// looksLikeManagementToken is a cheap structural check on the boot-seed token
// so a typo fails at config load rather than at first authentication. The
// authoritative parse happens in the auth package.
func looksLikeManagementToken(raw string) bool {
	const prefix = "mt-tr-"
	if !strings.HasPrefix(raw, prefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(raw, prefix), ".")
	return len(parts) == 2 && len(parts[0]) == 12 && len(parts[1]) == 43
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
