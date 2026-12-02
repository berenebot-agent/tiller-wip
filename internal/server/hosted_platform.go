package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tiller-router/tiller-router/internal/identity"
	"github.com/tiller-router/tiller-router/internal/mailer"
	"github.com/tiller-router/tiller-router/internal/mailoutbox"
	"github.com/tiller-router/tiller-router/internal/store"
)

func (s *Server) platformLogin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOriginRequest(r) {
		// A console login rejected here is almost always a transport
		// misconfiguration, not an attack: the browser used https, the request
		// arrived without a trusted X-Forwarded-Proto header, and the expected
		// origin scheme fell back to http. Say so once in the log, because the
		// browser only ever sees a bare 400.
		if s.logger != nil {
			expected := "http"
			if s.secureRequest(r) {
				expected = "https"
			}
			s.logger.Warn("platform console login rejected by the same-origin check: the expected origin scheme follows the transport, so check that the console is served over HTTPS or that the proxy sends X-Forwarded-Proto: https and is listed in TILLER_TRUSTED_PROXY",
				"origin", r.Header.Get("Origin"), "host", r.Host, "expected_scheme", expected,
				"trusted_proxies", len(s.config.TrustedProxies))
		}
		adminError(w, http.StatusBadRequest, "invalid_request", "Request did not originate from this site.")
		return
	}
	key := clientIP(r, s.config.TrustedProxies)
	if s.loginLimiter.locked(key) {
		adminError(w, http.StatusTooManyRequests, "rate_limited", "Too many failed login attempts. Try again later.")
		return
	}
	var input struct {
		Username     string `json:"username"`
		Password     string `json:"password"`
		CaptchaToken string `json:"captcha_token"`
	}
	if err := s.decodeAuthJSON(w, r, &input, authRequestMaxBytes); err != nil {
		respondDecodeError(w, err)
		return
	}
	// A console on the public listener is challenged on every login (when
	// Turnstile is configured). A console on the dedicated TILLER_PLATFORM_PORT
	// listener is operator-only and reached over a restricted network, where a
	// Cloudflare challenge cannot run, so it relies on per-IP throttling alone.
	if s.platformCaptchaRequired() && !s.verifyAuthCaptcha(w, r, input.CaptchaToken, "platform_login") {
		return
	}
	if !s.identity.AuthenticatePlatform(input.Username, input.Password, s.config.TillerPlatformAdminUser, s.config.TillerPlatformAdminPassword) {
		s.loginLimiter.recordFailure(key)
		adminError(w, http.StatusUnauthorized, "invalid_credentials", "Invalid platform credentials.")
		return
	}
	s.loginLimiter.success(key)
	session, err := s.identity.CreatePlatformSession(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "internal_error", "Could not create session.")
		return
	}
	s.setPlatformSessionCookie(w, r, session.Token, session.ExpiresAt)
	s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.login", ActorType: "platform"})
	writeJSON(w, http.StatusOK, s.platformSessionPayload(r, session))
}

// platformCaptchaRequired reports whether console logins are Turnstile
// challenged: only when the console shares the public listener.
func (s *Server) platformCaptchaRequired() bool {
	return s.config.PlatformPort == 0
}

func (s *Server) requirePlatform(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(s.platformCookieName(r))
		if err != nil {
			adminError(w, http.StatusUnauthorized, "unauthorized", "Platform authentication required.")
			return
		}
		session, ok := s.identity.GetPlatformSession(r.Context(), cookie.Value)
		if !ok {
			adminError(w, http.StatusUnauthorized, "unauthorized", "Platform authentication required.")
			return
		}
		s.setPlatformSessionCookie(w, r, cookie.Value, session.ExpiresAt)
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.identity.CheckPlatformCSRF(session, r.Header.Get("X-CSRF-Token")) {
			adminError(w, http.StatusForbidden, "csrf_failed", "A valid CSRF token is required.")
			return
		}
		stampRequestPrincipal(r, "platform", "")
		ctx := contextWithPlatformSession(r.Context(), session)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func contextWithPlatformSession(ctx context.Context, session identity.PlatformSession) context.Context {
	return context.WithValue(ctx, platformSessionKey, session)
}

func (s *Server) platformSessionStatus(w http.ResponseWriter, r *http.Request) {
	session := r.Context().Value(platformSessionKey).(identity.PlatformSession)
	writeJSON(w, http.StatusOK, s.platformSessionPayload(r, session))
}

// platformLoginProbe is the unauthenticated companion to platformSessionStatus.
// It always answers 401, and alongside the usual error body tells the console
// whether this deployment challenges console logins, so the login card can
// mount its Turnstile widget before the first submit. A console on the
// dedicated platform port is never challenged, so it always reports disabled. Only the public site key
// is exposed; it is embedded in every page that renders a widget.
//
// The console has no access to /api/auth/options (that is a customer-app route),
// so without this the client-side gate on platform_login could never mount.
func (s *Server) platformLoginProbe(w http.ResponseWriter, r *http.Request) {
	settings, err := s.storeHandle().GetPlatformAuthSettings(r.Context())
	if err != nil {
		adminError(w, http.StatusUnauthorized, "unauthorized", "Platform authentication required.")
		return
	}
	enabled := s.platformCaptchaRequired() && settings.TurnstileEnabled && settings.TurnstileSiteKey != "" && settings.TurnstileSecret != ""
	siteKey := ""
	if enabled {
		siteKey = settings.TurnstileSiteKey
	}
	writeJSON(w, http.StatusUnauthorized, map[string]any{
		"error":              map[string]any{"code": "unauthorized", "message": "Platform authentication required."},
		"turnstile_enabled":  enabled,
		"turnstile_site_key": siteKey,
	})
}

func (s *Server) platformStats(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.identity.PlatformCounts(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform statistics.")
		return
	}
	now := time.Now()
	usage, err := s.platformUsageTotals(r.Context(), now)
	if err != nil && !errors.Is(err, store.ErrActivityUnavailable) {
		if s.logger != nil {
			s.logger.Error("platform statistics query failed", "error_class", fmt.Sprintf("%T", err))
		}
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform statistics.")
		return
	}
	result := map[string]any{"accounts": accounts, "usage_available": err == nil}
	if err == nil {
		result["usage"] = usage
	}
	days, err := s.storeHandle().HostedAnalyticsDays(r.Context(), now)
	result["hosted_analytics"] = map[string]any{"enabled": s.hostedAnalyticsEnabled(), "available": err == nil, "days": days}
	writeJSON(w, http.StatusOK, result)
}

// platformUsageTotals returns the platform-wide usage windows in one query. The
// response is totals only; it never returns tenant identifiers or request
// metadata.
func (s *Server) platformUsageTotals(ctx context.Context, current time.Time) (store.PlatformUsageWindows, error) {
	if s.db.Activity == nil {
		return store.PlatformUsageWindows{}, store.ErrActivityUnavailable
	}
	return s.storeHandle().PlatformUsageTotals(ctx, current)
}

func (s *Server) platformLogout(w http.ResponseWriter, r *http.Request) {
	name := s.platformCookieName(r)
	if cookie, err := r.Cookie(name); err == nil {
		s.identity.DeletePlatformSession(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", HttpOnly: true, Secure: name == platformSessionCookie, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.logout", ActorType: "platform"})
	w.WriteHeader(http.StatusNoContent)
}

// platformInsecureSessionCookie is used only on the dedicated platform
// listener when it is reached over plain HTTP (for example across a VPN):
// browsers refuse the Secure-only __Host- cookie there. The listener is meant
// to be network-restricted, and the public listener never uses this name.
//
// This downgrade is an accepted risk, not a fallback to rely on silently. The
// operator is warned in the console and in the log every time it happens, and
// SECURITY.md documents the residual: a cookie without Secure can be replayed
// by anyone who can observe the console connection. Fix the transport (TLS, or
// X-Forwarded-Proto: https from a TILLER_TRUSTED_PROXY peer) rather than
// exposing the console beyond a restricted network.
const platformInsecureSessionCookie = "tiller_platform_session"

// platformCookieName picks the cookie shape for a
// request: the hardened __Host- cookie everywhere, except plain HTTP on the
// dedicated platform listener.
func (s *Server) platformCookieName(r *http.Request) string {
	if onPlatformListener(r) && !s.secureRequest(r) {
		return platformInsecureSessionCookie
	}
	return platformSessionCookie
}

func (s *Server) setPlatformSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	name := s.platformCookieName(r)
	if name != platformSessionCookie && s.logger != nil {
		// Never log the token. The peer address is what identifies the proxy or
		// VPN hop whose configuration made this happen.
		s.logger.Warn("platform console issued a non-Secure session cookie: console transport is not HTTPS and no trusted proxy reported X-Forwarded-Proto: https",
			"remote", clientIP(r, s.config.TrustedProxies))
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: token, Path: "/", HttpOnly: true, Secure: name == platformSessionCookie, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: maxAge(expires)})
}

// platformSessionPayload reports the two console deployment warnings: whether
// the console shares the public listener, and whether this session's cookie had
// to fall back to the non-Secure shape because the transport could not be proven
// HTTPS. The console renders both so the downgrade is visible, never implicit.
func (s *Server) platformSessionPayload(r *http.Request, session identity.PlatformSession) map[string]any {
	return map[string]any{
		"authenticated":    true,
		"csrf_token":       session.CSRFToken,
		"expires_at":       session.ExpiresAt.UTC(),
		"platform_exposed": s.config.PlatformPort == 0,
		"console_insecure": s.platformCookieName(r) != platformSessionCookie,
	}
}

func (s *Server) platformSettings(w http.ResponseWriter, r *http.Request) {
	signup, err := s.storeHandle().HostedSignupEnabled(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	retention, err := s.storeHandle().AuditRetentionDays(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	status := s.mailer.Status()
	// A locked secret cipher must not hide the public mail fields (provider,
	// from address, from name, SMTP endpoint). Those are plaintext settings and
	// are always returned; only secret_configured degrades.
	mail, err := s.storeHandle().GetPlatformMailSettings(r.Context())
	mailSecretsLocked := errors.Is(err, store.ErrSecretsLocked)
	if err != nil && !mailSecretsLocked {
		adminError(w, http.StatusServiceUnavailable, "mail_locked", "Mail settings are unavailable.")
		return
	}
	publicURL, _ := url.Parse(s.config.PublicURL)
	authSettings, err := s.storeHandle().GetPlatformAuthSettings(r.Context())
	if err != nil {
		adminError(w, http.StatusServiceUnavailable, "settings_locked", "Authentication settings are unavailable.")
		return
	}
	analytics, err := s.storeHandle().GetPlatformAnalyticsSettings(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	preventSearchIndexing, err := s.storeHandle().GetPlatformPreventSearchIndexing(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hosted_signup_enabled": signup, "audit_retention_days": retention,
		"prevent_search_indexing": preventSearchIndexing,
		"mail":                    map[string]any{"provider": mail.Provider, "from": mail.From, "from_name": mail.FromName, "smtp_host": mail.SMTPHost, "smtp_port": mail.SMTPPort, "smtp_username": mail.SMTPUsername, "smtp_mode": mail.SMTPMode, "configured": status.Configured, "secret_configured": status.SecretConfigured, "secrets_locked": mailSecretsLocked},
		"google":                  map[string]any{"enabled": authSettings.GoogleEnabled, "client_id": authSettings.GoogleClientID, "secret_configured": authSettings.GoogleClientSecret != "", "redirect_uri": strings.TrimRight(s.config.PublicURL, "/") + "/api/auth/google/callback"},
		"turnstile":               map[string]any{"enabled": authSettings.TurnstileEnabled, "site_key": authSettings.TurnstileSiteKey, "secret_configured": authSettings.TurnstileSecret != "", "hostname": publicURL.Hostname()},
		"analytics":               map[string]any{"enabled": analytics.Enabled, "totals_enabled": analytics.TotalsEnabled, "umami_events_enabled": analytics.UmamiEvents, "provider": analytics.Provider, "script_url": analytics.ScriptURL, "site_id": analytics.SiteID},
	})
}

func (s *Server) updatePlatformSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		HostedSignupEnabled   *bool   `json:"hosted_signup_enabled"`
		AuditRetentionDays    *int    `json:"audit_retention_days"`
		MailProvider          *string `json:"mail_provider"`
		MailFrom              *string `json:"mail_from"`
		MailFromName          *string `json:"mail_from_name"`
		MailResendAPIKey      *string `json:"mail_resend_api_key"`
		MailBrevoAPIKey       *string `json:"mail_brevo_api_key"`
		MailSMTPHost          *string `json:"mail_smtp_host"`
		MailSMTPPort          *int    `json:"mail_smtp_port"`
		MailSMTPUsername      *string `json:"mail_smtp_username"`
		MailSMTPPassword      *string `json:"mail_smtp_password"`
		MailSMTPMode          *string `json:"mail_smtp_mode"`
		GoogleEnabled         *bool   `json:"google_signin_enabled"`
		GoogleClientID        *string `json:"google_client_id"`
		GoogleClientSecret    *string `json:"google_client_secret"`
		ClearGoogleSecret     bool    `json:"clear_google_client_secret"`
		TurnstileEnabled      *bool   `json:"turnstile_enabled"`
		TurnstileSiteKey      *string `json:"turnstile_site_key"`
		TurnstileSecret       *string `json:"turnstile_secret"`
		ClearTurnstileSecret  bool    `json:"clear_turnstile_secret"`
		AnalyticsEnabled      *bool   `json:"analytics_enabled"`
		AnalyticsTotals       *bool   `json:"analytics_totals_enabled"`
		AnalyticsUmamiEvents  *bool   `json:"analytics_umami_events_enabled"`
		AnalyticsProvider     *string `json:"analytics_provider"`
		AnalyticsScriptURL    *string `json:"analytics_script_url"`
		AnalyticsSiteID       *string `json:"analytics_site_id"`
		PreventSearchIndexing *bool   `json:"prevent_search_indexing"`
	}
	var fields map[string]json.RawMessage
	if err := s.decodeAuthJSON(w, r, &fields, 64<<10); err != nil {
		respondDecodeError(w, err)
		return
	}
	allowed := map[string]bool{
		"hosted_signup_enabled": true, "audit_retention_days": true,
		"mail_provider": true, "mail_from": true, "mail_from_name": true, "mail_resend_api_key": true, "mail_brevo_api_key": true,
		"mail_smtp_host": true, "mail_smtp_port": true, "mail_smtp_username": true, "mail_smtp_password": true, "mail_smtp_mode": true,
		"google_signin_enabled": true, "google_client_id": true, "google_client_secret": true, "clear_google_client_secret": true,
		"turnstile_enabled": true, "turnstile_site_key": true, "turnstile_secret": true, "clear_turnstile_secret": true,
		"analytics_enabled": true, "analytics_totals_enabled": true, "analytics_umami_events_enabled": true, "analytics_provider": true, "analytics_script_url": true, "analytics_site_id": true,
		"prevent_search_indexing": true,
	}
	for key := range fields {
		if !allowed[key] {
			adminError(w, http.StatusBadRequest, "invalid_request", "Settings payload is invalid.")
			return
		}
	}
	mailFields := []string{"mail_provider", "mail_from", "mail_from_name", "mail_resend_api_key", "mail_brevo_api_key", "mail_smtp_host", "mail_smtp_port", "mail_smtp_username", "mail_smtp_password", "mail_smtp_mode"}
	hasAnyMailField := false
	for _, key := range mailFields {
		if _, ok := fields[key]; ok {
			hasAnyMailField = true
			break
		}
	}
	rawSettings, err := json.Marshal(fields)
	if err != nil || json.Unmarshal(rawSettings, &input) != nil {
		adminError(w, http.StatusBadRequest, "invalid_request", "Settings payload is invalid.")
		return
	}
	_, hasSignup := fields["hosted_signup_enabled"]
	_, hasGoogleEnabled := fields["google_signin_enabled"]
	_, hasGoogleClientID := fields["google_client_id"]
	_, hasGoogleSecret := fields["google_client_secret"]
	_, hasClearGoogleSecret := fields["clear_google_client_secret"]
	_, hasTurnstileEnabled := fields["turnstile_enabled"]
	_, hasTurnstileSiteKey := fields["turnstile_site_key"]
	_, hasTurnstileSecret := fields["turnstile_secret"]
	_, hasClearTurnstileSecret := fields["clear_turnstile_secret"]
	_, hasAnalyticsEnabled := fields["analytics_enabled"]
	_, hasAnalyticsTotals := fields["analytics_totals_enabled"]
	_, hasAnalyticsUmamiEvents := fields["analytics_umami_events_enabled"]
	_, hasAnalyticsProvider := fields["analytics_provider"]
	_, hasAnalyticsScriptURL := fields["analytics_script_url"]
	_, hasAnalyticsSiteID := fields["analytics_site_id"]
	_, hasPreventSearchIndexing := fields["prevent_search_indexing"]
	if input.GoogleClientID != nil && len(*input.GoogleClientID) > 2048 || input.GoogleClientSecret != nil && len(*input.GoogleClientSecret) > 8192 || input.TurnstileSiteKey != nil && len(*input.TurnstileSiteKey) > 2048 || input.TurnstileSecret != nil && len(*input.TurnstileSecret) > 8192 {
		adminError(w, http.StatusBadRequest, "invalid_auth_settings", "Authentication settings are too long.")
		return
	}
	s.platformSettingsMu.Lock()
	defer s.platformSettingsMu.Unlock()
	st := s.storeHandle()
	currentMail, err := st.GetPlatformMailSettings(r.Context())
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, store.ErrSecretsLocked) {
		adminError(w, http.StatusServiceUnavailable, "mail_locked", "Mail settings are unavailable.")
		return
	}
	mailSecretsLocked := errors.Is(err, store.ErrSecretsLocked)
	if errors.Is(err, sql.ErrNoRows) {
		currentMail = store.PlatformMailSettings{SMTPMode: "starttls"}
	}
	if input.MailProvider != nil {
		currentMail.Provider = strings.ToLower(strings.TrimSpace(*input.MailProvider))
	}
	if input.MailFrom != nil {
		currentMail.From = strings.TrimSpace(*input.MailFrom)
	}
	if input.MailFromName != nil {
		currentMail.FromName = strings.TrimSpace(*input.MailFromName)
	}
	if input.MailSMTPHost != nil {
		currentMail.SMTPHost = strings.TrimSpace(*input.MailSMTPHost)
	}
	if input.MailSMTPUsername != nil {
		currentMail.SMTPUsername = *input.MailSMTPUsername
	}
	if input.MailSMTPPort != nil {
		if *input.MailSMTPPort == 0 {
			currentMail.SMTPPort = ""
		} else {
			currentMail.SMTPPort = strconv.Itoa(*input.MailSMTPPort)
		}
	}
	// A blank secret field means "keep the stored secret", not "erase it".
	// The dashboard renders these as empty inputs with a "leave blank to keep
	// current" hint, so any save of the form (changing only the sender name,
	// say) would otherwise wipe the API key and report the secret as missing.
	// Mail secrets are never cleared by a blank value; the store keeps them.
	if input.MailSMTPPassword != nil && *input.MailSMTPPassword != "" {
		currentMail.SMTPPassword = *input.MailSMTPPassword
	}
	if input.MailResendAPIKey != nil && *input.MailResendAPIKey != "" {
		currentMail.ResendAPIKey = *input.MailResendAPIKey
	}
	if input.MailBrevoAPIKey != nil && *input.MailBrevoAPIKey != "" {
		currentMail.BrevoAPIKey = *input.MailBrevoAPIKey
	}
	if input.MailSMTPMode != nil {
		currentMail.SMTPMode = strings.ToLower(strings.TrimSpace(*input.MailSMTPMode))
	}
	authSettings, err := st.GetPlatformAuthSettings(r.Context())
	if err != nil {
		adminError(w, http.StatusServiceUnavailable, "settings_locked", "Authentication settings are unavailable.")
		return
	}
	wasGoogleEnabled := authSettings.GoogleEnabled
	previousGoogleClientID := authSettings.GoogleClientID
	if hasGoogleEnabled && input.GoogleEnabled != nil {
		authSettings.GoogleEnabled = *input.GoogleEnabled
	}
	if hasGoogleClientID && input.GoogleClientID != nil {
		authSettings.GoogleClientID = strings.TrimSpace(*input.GoogleClientID)
	}
	if hasGoogleSecret && input.GoogleClientSecret != nil && *input.GoogleClientSecret != "" {
		authSettings.GoogleClientSecret = *input.GoogleClientSecret
	}
	if hasClearGoogleSecret && input.ClearGoogleSecret {
		authSettings.GoogleClientSecret = ""
	}
	if hasTurnstileEnabled && input.TurnstileEnabled != nil {
		authSettings.TurnstileEnabled = *input.TurnstileEnabled
	}
	if hasTurnstileSiteKey && input.TurnstileSiteKey != nil {
		authSettings.TurnstileSiteKey = strings.TrimSpace(*input.TurnstileSiteKey)
	}
	if hasTurnstileSecret && input.TurnstileSecret != nil && *input.TurnstileSecret != "" {
		authSettings.TurnstileSecret = *input.TurnstileSecret
	}
	if hasClearTurnstileSecret && input.ClearTurnstileSecret {
		authSettings.TurnstileSecret = ""
	}
	analytics, err := st.GetPlatformAnalyticsSettings(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	if hasAnalyticsEnabled && input.AnalyticsEnabled != nil {
		analytics.Enabled = *input.AnalyticsEnabled
	}
	if input.AnalyticsTotals != nil {
		analytics.TotalsEnabled = *input.AnalyticsTotals
	}
	if input.AnalyticsUmamiEvents != nil {
		analytics.UmamiEvents = *input.AnalyticsUmamiEvents
	}
	if hasAnalyticsProvider && input.AnalyticsProvider != nil {
		analytics.Provider = strings.ToLower(strings.TrimSpace(*input.AnalyticsProvider))
	}
	if hasAnalyticsScriptURL && input.AnalyticsScriptURL != nil {
		analytics.ScriptURL = strings.TrimSpace(*input.AnalyticsScriptURL)
	}
	if hasAnalyticsSiteID && input.AnalyticsSiteID != nil {
		analytics.SiteID = strings.TrimSpace(*input.AnalyticsSiteID)
	}
	if reason := validateAnalyticsSettings(analytics); reason != "" {
		adminError(w, http.StatusBadRequest, "invalid_analytics_settings", reason)
		return
	}
	googleDisableRequested := hasGoogleEnabled && input.GoogleEnabled != nil && !*input.GoogleEnabled && wasGoogleEnabled
	googleClientIDChanged := hasGoogleClientID && input.GoogleClientID != nil && authSettings.GoogleClientID != previousGoogleClientID
	if googleDisableRequested || googleClientIDChanged {
		linked, countErr := s.identity.GoogleIdentityCount(r.Context())
		if countErr != nil {
			adminError(w, http.StatusInternalServerError, "database_error", "Could not check Google sign-in accounts.")
			return
		}
		if linked > 0 {
			adminError(w, http.StatusConflict, "google_accounts_linked", "Google sign-in cannot be disabled or moved to a different OAuth client while accounts are linked. Have each user add a password and unlink Google first.")
			return
		}
	}
	if authSettings.GoogleEnabled && (authSettings.GoogleClientID == "" || authSettings.GoogleClientSecret == "") {
		adminError(w, http.StatusBadRequest, "invalid_google_settings", "Google sign-in needs a client ID and client secret.")
		return
	}
	if authSettings.TurnstileEnabled && (authSettings.TurnstileSiteKey == "" || authSettings.TurnstileSecret == "") {
		adminError(w, http.StatusBadRequest, "invalid_turnstile_settings", "Turnstile needs a site key and secret key.")
		return
	}
	retention, err := st.AuditRetentionDays(r.Context())
	if errors.Is(err, sql.ErrNoRows) {
		retention = 30
	} else if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	if _, hasRetention := fields["audit_retention_days"]; hasRetention && input.AuditRetentionDays != nil {
		retention = *input.AuditRetentionDays
	}
	signup, err := st.HostedSignupEnabled(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	if hasSignup && input.HostedSignupEnabled != nil {
		signup = *input.HostedSignupEnabled
	}
	preventSearchIndexing, err := st.GetPlatformPreventSearchIndexing(r.Context())
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load platform settings.")
		return
	}
	if hasPreventSearchIndexing && input.PreventSearchIndexing != nil {
		preventSearchIndexing = *input.PreventSearchIndexing
	}
	// Secrets could not be decrypted, so currentMail carries empty secret fields.
	// A new secret cannot be accepted safely in that state (it would sit beside
	// credentials that cannot be read), so refuse it outright. Non-secret fields
	// are still saved: blank mail secrets are never written (see
	// SavePlatformSettings), so the stored ciphertext is left untouched.
	if mailSecretsLocked && (nonEmptyString(input.MailResendAPIKey) || nonEmptyString(input.MailBrevoAPIKey) || nonEmptyString(input.MailSMTPPassword)) {
		adminError(w, http.StatusConflict, "secrets_locked", "Mail credentials are locked because the master key is missing or does not match. Restore the key before changing mail secrets.")
		return
	}
	cfg := mailer.Config{Provider: currentMail.Provider, From: currentMail.From, FromName: currentMail.FromName, ResendAPIKey: currentMail.ResendAPIKey, BrevoAPIKey: currentMail.BrevoAPIKey, SMTPHost: currentMail.SMTPHost, SMTPPort: parseMailPort(currentMail.SMTPPort), SMTPUsername: currentMail.SMTPUsername, SMTPPassword: currentMail.SMTPPassword, SMTPMode: currentMail.SMTPMode}
	validateCfg := cfg
	if mailSecretsLocked {
		// The real secrets are unreadable, so validate only the public fields.
		// This stand-in is never stored or used to build a mailer.
		validateCfg.ResendAPIKey, validateCfg.BrevoAPIKey = "locked", "locked"
	}
	if err := mailer.Validate(validateCfg); err != nil {
		adminErrorDetail(w, http.StatusBadRequest, "invalid_mail_settings", "Mail settings are invalid.", mailValidationReason(err))
		return
	}
	proposal := store.PlatformSettingsProposal{HostedSignupEnabled: signup, AuditRetentionDays: retention, PreventSearchIndexing: preventSearchIndexing, Mail: currentMail, Auth: authSettings, Analytics: analytics}
	hasAnyAnalyticsField := hasAnalyticsEnabled || hasAnalyticsTotals || hasAnalyticsUmamiEvents || hasAnalyticsProvider || hasAnalyticsScriptURL || hasAnalyticsSiteID
	if !hasSignup && input.AuditRetentionDays == nil && !hasAnyMailField && !hasGoogleEnabled && !hasGoogleClientID && !hasGoogleSecret && !hasClearGoogleSecret && !hasTurnstileEnabled && !hasTurnstileSiteKey && !hasTurnstileSecret && !hasClearTurnstileSecret && !hasAnyAnalyticsField && !hasPreventSearchIndexing {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := st.SavePlatformSettings(r.Context(), proposal); err != nil {
		adminError(w, http.StatusServiceUnavailable, "settings_locked", "Platform settings could not be saved.")
		return
	}
	s.setPlatformAnalytics(analytics)
	s.setPlatformPreventSearchIndexing(preventSearchIndexing)
	if mailSecretsLocked {
		// cfg carries empty secrets; activating it would replace a working mailer
		// with a credential-less one. Leave the running mailer as it is.
	} else if cfg.Provider == "" {
		s.mailer.Clear()
	} else if err := s.mailer.Update(cfg); err != nil {
		adminError(w, http.StatusInternalServerError, "internal_error", "Mail settings could not be activated.")
		return
	}
	if hasSignup && input.HostedSignupEnabled != nil {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.signup_setting_changed", ActorType: "platform", Metadata: map[string]string{"enabled": strconv.FormatBool(*input.HostedSignupEnabled)}})
	}
	if hasMailUpdate(input) {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.mail_settings_changed", ActorType: "platform"})
	}
	if hasGoogleEnabled || hasGoogleClientID || hasGoogleSecret || (hasClearGoogleSecret && input.ClearGoogleSecret) {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.google_signin_settings_changed", ActorType: "platform", Metadata: map[string]string{"enabled": strconv.FormatBool(authSettings.GoogleEnabled)}})
	}
	if hasTurnstileEnabled || hasTurnstileSiteKey || hasTurnstileSecret || (hasClearTurnstileSecret && input.ClearTurnstileSecret) {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.turnstile_settings_changed", ActorType: "platform", Metadata: map[string]string{"enabled": strconv.FormatBool(authSettings.TurnstileEnabled)}})
	}
	if hasAnalyticsEnabled || hasAnalyticsProvider || hasAnalyticsScriptURL || hasAnalyticsSiteID {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.analytics_settings_changed", ActorType: "platform", Metadata: map[string]string{"enabled": strconv.FormatBool(analytics.Enabled)}})
	}
	if input.AnalyticsTotals != nil {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.analytics_totals_setting_changed", ActorType: "platform", Metadata: map[string]string{"enabled": strconv.FormatBool(analytics.TotalsEnabled)}})
	}
	if input.AnalyticsUmamiEvents != nil {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.analytics_umami_events_setting_changed", ActorType: "platform", Metadata: map[string]string{"enabled": strconv.FormatBool(analytics.UmamiEvents)}})
	}
	if hasPreventSearchIndexing {
		s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.search_indexing_setting_changed", ActorType: "platform", Metadata: map[string]string{"enabled": strconv.FormatBool(preventSearchIndexing)}})
	}
	w.WriteHeader(http.StatusNoContent)
}

func hasMailUpdate(input struct {
	HostedSignupEnabled   *bool   `json:"hosted_signup_enabled"`
	AuditRetentionDays    *int    `json:"audit_retention_days"`
	MailProvider          *string `json:"mail_provider"`
	MailFrom              *string `json:"mail_from"`
	MailFromName          *string `json:"mail_from_name"`
	MailResendAPIKey      *string `json:"mail_resend_api_key"`
	MailBrevoAPIKey       *string `json:"mail_brevo_api_key"`
	MailSMTPHost          *string `json:"mail_smtp_host"`
	MailSMTPPort          *int    `json:"mail_smtp_port"`
	MailSMTPUsername      *string `json:"mail_smtp_username"`
	MailSMTPPassword      *string `json:"mail_smtp_password"`
	MailSMTPMode          *string `json:"mail_smtp_mode"`
	GoogleEnabled         *bool   `json:"google_signin_enabled"`
	GoogleClientID        *string `json:"google_client_id"`
	GoogleClientSecret    *string `json:"google_client_secret"`
	ClearGoogleSecret     bool    `json:"clear_google_client_secret"`
	TurnstileEnabled      *bool   `json:"turnstile_enabled"`
	TurnstileSiteKey      *string `json:"turnstile_site_key"`
	TurnstileSecret       *string `json:"turnstile_secret"`
	ClearTurnstileSecret  bool    `json:"clear_turnstile_secret"`
	AnalyticsEnabled      *bool   `json:"analytics_enabled"`
	AnalyticsTotals       *bool   `json:"analytics_totals_enabled"`
	AnalyticsUmamiEvents  *bool   `json:"analytics_umami_events_enabled"`
	AnalyticsProvider     *string `json:"analytics_provider"`
	AnalyticsScriptURL    *string `json:"analytics_script_url"`
	AnalyticsSiteID       *string `json:"analytics_site_id"`
	PreventSearchIndexing *bool   `json:"prevent_search_indexing"`
}) bool {
	return input.MailProvider != nil || input.MailFrom != nil || input.MailFromName != nil || input.MailResendAPIKey != nil || input.MailBrevoAPIKey != nil || input.MailSMTPHost != nil || input.MailSMTPPort != nil || input.MailSMTPUsername != nil || input.MailSMTPPassword != nil || input.MailSMTPMode != nil
}

// accountUserStats is the operator view of an account's tenant resource counts
// and recent usage. It is assembled per account through store.Scope so no
// tenant-table query crosses an account boundary.
type accountUserStats struct {
	Providers      int                         `json:"providers"`
	ClientKeys     int                         `json:"client_keys"`
	VirtualModels  int                         `json:"virtual_models"`
	Models         int                         `json:"models"`
	Usage          *store.PlatformUsageWindows `json:"usage,omitempty"`
	UsageAvailable bool                        `json:"usage_available"`
}

func (s *Server) platformUsers(w http.ResponseWriter, r *http.Request) {
	limit, offset, search := pagination(r)
	rows, err := s.identity.ListUsers(r.Context(), search, limit, offset)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not list users.")
		return
	}
	now := time.Now()
	st := s.storeHandle()
	usageAvailable := s.db.Activity != nil
	accountIDs := make([]string, 0, len(rows))
	for i := range rows {
		accountIDs = append(accountIDs, rows[i].AccountID)
	}
	// One grouped query per concern for the whole page, not one per account.
	counts, err := st.ResourceCountsForAccounts(r.Context(), accountIDs)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load account usage.")
		return
	}
	health, err := st.AdminHealthForAccounts(r.Context(), accountIDs)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load account usage.")
		return
	}
	var usage map[string]store.PlatformUsageWindows
	if usageAvailable {
		usage, err = st.PlatformUsageForAccounts(r.Context(), accountIDs, now)
		if err != nil {
			adminError(w, http.StatusInternalServerError, "database_error", "Could not load account usage.")
			return
		}
	}
	stats := make([]accountUserStats, len(rows))
	for i, row := range rows {
		c := counts[row.AccountID]
		h := health[row.AccountID]
		stats[i] = accountUserStats{
			Providers:      c.Providers,
			ClientKeys:     c.ClientKeys,
			VirtualModels:  c.VirtualModels,
			Models:         h.AvailableModels + h.RetiredModels,
			UsageAvailable: usageAvailable,
		}
		if usageAvailable {
			u := usage[row.AccountID]
			stats[i].Usage = &u
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rows, "stats": stats, "limit": limit, "offset": offset, "has_more": len(rows) == limit})
}

func (s *Server) platformAudit(w http.ResponseWriter, r *http.Request) {
	limit, offset, _ := pagination(r)
	rows, err := s.storeHandle().ListPlatformAudit(r.Context(), limit, offset)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not list audit events.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rows, "limit": limit, "offset": offset, "has_more": len(rows) == limit})
}

// platformMailQueue reports queued, sent, and recently dead-lettered mail plus a
// small recent delivery log for the operator dashboard. Dead is a recent-window
// count so an all-time total cannot masquerade as an active incident.
func (s *Server) platformMailQueue(w http.ResponseWriter, r *http.Request) {
	if s.outbox == nil {
		writeJSON(w, http.StatusOK, map[string]any{"queued": 0, "sent_recent": 0, "dead_recent": 0, "log": []mailoutbox.MailLogEntry{}})
		return
	}
	queued, dead, err := s.outbox.DueCounts(r.Context(), 24*time.Hour)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load the mail queue.")
		return
	}
	sent, err := s.outbox.SentCount(r.Context(), 24*time.Hour)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load the mail queue.")
		return
	}
	logRows, err := s.outbox.Recent(r.Context(), 25)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not load the mail queue.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": queued, "sent_recent": sent, "dead_recent": dead, "log": logRows})
}

func (s *Server) accountAudit(w http.ResponseWriter, r *http.Request) {
	limit, offset, _ := pagination(r)
	rows, err := s.scope(r).ListAccountAudit(r.Context(), limit, offset)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "database_error", "Could not list audit events.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rows, "limit": limit, "offset": offset})
}

func (s *Server) changeAccountStatus(w http.ResponseWriter, r *http.Request, status string) {
	accountID := r.PathValue("id")
	if err := s.identity.SetAccountStatus(r.Context(), accountID, status); err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			adminError(w, http.StatusNotFound, "not_found", "Account not found.")
		} else if errors.Is(err, identity.ErrAccountDeleting) {
			adminError(w, http.StatusConflict, "account_deleting", "Account deletion is already in progress.")
		} else {
			adminError(w, http.StatusInternalServerError, "database_error", "Could not change account status.")
		}
		return
	}
	s.clients.InvalidateAccount(accountID)
	s.tokens.InvalidateAccount(accountID)
	if status == "suspended" {
		s.cancelAccountStreams(accountID)
	}
	s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.account_" + status, ActorType: "platform", TargetType: "account", TargetID: accountID})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) suspendAccount(w http.ResponseWriter, r *http.Request) {
	s.changeAccountStatus(w, r, "suspended")
}

func (s *Server) unsuspendAccount(w http.ResponseWriter, r *http.Request) {
	s.changeAccountStatus(w, r, "active")
}

func (s *Server) revokeAccountSessions(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("id")
	s.identity.InvalidateAccount(accountID)
	s.clients.InvalidateAccount(accountID)
	s.tokens.InvalidateAccount(accountID)
	s.cancelAccountStreams(accountID)
	s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.account_sessions_revoked", ActorType: "platform", TargetType: "account", TargetID: accountID})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	accountID := r.PathValue("id")
	var input struct {
		Confirm string `json:"confirm"`
	}
	if err := s.decodeJSON(w, r, &input); err != nil || strings.TrimSpace(input.Confirm) != accountID {
		adminError(w, http.StatusBadRequest, "confirmation_required", "Type the account ID to confirm deletion.")
		return
	}
	if err := s.purgeAccount(r.Context(), accountID); err != nil {
		if errors.Is(err, identity.ErrNotFound) {
			adminError(w, http.StatusNotFound, "not_found", "Account not found.")
		} else {
			adminError(w, http.StatusInternalServerError, "delete_failed", "Could not delete account.")
		}
		return
	}
	s.recordPlatformAudit(r.Context(), store.AuditEvent{Event: "platform.account_deleted", ActorType: "platform", TargetType: "account", TargetID: accountID})
	w.WriteHeader(http.StatusNoContent)
}

func nonEmptyString(p *string) bool { return p != nil && *p != "" }
