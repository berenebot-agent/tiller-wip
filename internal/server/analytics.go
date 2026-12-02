package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/tiller-router/tiller-router/internal/config"
	"github.com/tiller-router/tiller-router/internal/hostednet"
	"github.com/tiller-router/tiller-router/internal/store"
)

// Analytics provider identifiers. "custom" is any operator-supplied https
// script URL with no provider-specific data attribute.
const (
	analyticsProviderUmami     = "umami"
	analyticsProviderPlausible = "plausible"
	analyticsProviderCustom    = "custom"

	maxAnalyticsScriptURLLen = 2048
	maxAnalyticsSiteIDLen    = 256
)

func validAnalyticsProvider(provider string) bool {
	switch provider {
	case analyticsProviderUmami, analyticsProviderPlausible, analyticsProviderCustom:
		return true
	default:
		return false
	}
}

// analyticsScriptOrigin returns the CSP origin (scheme + host + optional port)
// for an operator-supplied script URL. It requires an absolute https URL with
// no embedded credentials; anything else is rejected so the operator cannot
// smuggle a non-TLS or userinfo-bearing origin into the policy.
func analyticsScriptOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" || parsed.User != nil {
		return "", false
	}
	return "https://" + parsed.Host, true
}

// validateAnalyticsSettings returns a human-readable reason the proposal is
// invalid, or "" when it is acceptable. A disabled integration never requires
// a provider or URL, but length limits still apply so stored values stay
// bounded.
func validateAnalyticsSettings(settings store.PlatformAnalyticsSettings) string {
	if len(settings.ScriptURL) > maxAnalyticsScriptURLLen {
		return "Analytics script URL is too long."
	}
	if len(settings.SiteID) > maxAnalyticsSiteIDLen {
		return "Analytics site ID is too long."
	}
	if settings.UmamiEvents && umamiCollectionURL(settings) == "" {
		return "Sending page loads requires Umami, a public HTTPS script URL, and a site ID."
	}
	if !settings.Enabled {
		return ""
	}
	if !validAnalyticsProvider(settings.Provider) {
		return "Choose a supported analytics provider."
	}
	if _, ok := analyticsScriptOrigin(settings.ScriptURL); !ok {
		return "Analytics script URL must be an absolute https URL."
	}
	if settings.Provider != analyticsProviderCustom && strings.TrimSpace(settings.SiteID) == "" {
		return "A site ID is required for the selected analytics provider."
	}
	return ""
}

func umamiCollectionURL(settings store.PlatformAnalyticsSettings) string {
	if settings.Provider != analyticsProviderUmami || strings.TrimSpace(settings.SiteID) == "" {
		return ""
	}
	script, err := url.Parse(settings.ScriptURL)
	if err != nil || hostednet.ValidateURL(script) != nil {
		return ""
	}
	// The Umami tracker resolves api/send relative to its script directory.
	return script.ResolveReference(&url.URL{Path: "api/send"}).String()
}

// setPlatformAnalytics replaces the in-memory analytics cache that feeds the
// per-response CSP.
func (s *Server) setPlatformAnalytics(settings store.PlatformAnalyticsSettings) {
	s.platformAnalyticsMu.Lock()
	s.platformAnalytics = settings
	s.umamiDestination = umamiDestination{}
	if settings.TotalsEnabled && settings.UmamiEvents {
		if endpoint := umamiCollectionURL(settings); endpoint != "" {
			s.umamiDestination = umamiDestination{endpoint: endpoint, siteID: settings.SiteID}
		}
	}
	s.platformAnalyticsMu.Unlock()
}

func (s *Server) setPlatformPreventSearchIndexing(enabled bool) {
	s.platformNoIndex.Store(enabled)
}

func (s *Server) platformPreventSearchIndexing() bool {
	return s.platformNoIndex.Load()
}

// analyticsScriptOrigin returns the cached analytics script origin for the
// current hosted deployment, or ok=false when analytics is disabled or not
// configured. It is called on every response, so it must stay allocation-free
// on the common (disabled) path.
func (s *Server) analyticsScriptOrigin() (string, bool) {
	if s.config.Mode != config.ModeHosted {
		return "", false
	}
	s.platformAnalyticsMu.RLock()
	settings := s.platformAnalytics
	s.platformAnalyticsMu.RUnlock()
	if !settings.Enabled {
		return "", false
	}
	return analyticsScriptOrigin(settings.ScriptURL)
}

// analyticsFramePath is the isolated document that hosts the third-party
// analytics script. It is loaded by the console as a sandboxed iframe with no
// allow-same-origin, so the vendor script never shares an origin (or a
// document) with the authenticated application.
const analyticsFramePath = "/analytics-frame.html"

// This hash authorizes just the inline bootstrap in analytics-frame.html.
const analyticsFrameScriptHash = "sha256-ssAnZ9TAvw/DMWo4BXkurb/nxR3HWGasdOKQr2o04jM="

// analyticsFrameCSP is the Content-Security-Policy for the analytics frame
// alone. It is the only policy in the application that names the operator's
// analytics origin: the console document keeps script-src/connect-src 'self'
// so a compromised vendor script there cannot reach the API.
func analyticsFrameCSP(origin string) string {
	script := "script-src 'none'"
	connect := "connect-src 'none'"
	img := "img-src 'none'"
	if origin != "" {
		script = "script-src '" + analyticsFrameScriptHash + "' " + origin
		connect = "connect-src " + origin
		img = "img-src " + origin
	}
	// sandbox allow-scripts (no allow-same-origin) keeps the document on an
	// opaque origin even when it is opened top-level, where the embedding
	// iframe's sandbox attribute does not apply.
	return "default-src 'none'; " + script + "; " + connect + "; " + img + "; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-scripts"
}

// analyticsFrameInertHTML is served when the requested script does not match
// the stored analytics script URL. It has no script element at all.
const analyticsFrameInertHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="referrer" content="no-referrer">
<title>Analytics</title>
</head>
<body></body>
</html>
`

// analyticsFrameSrcAllowed reports whether the src query value is exactly the
// stored script URL of an enabled integration. The console always passes the
// stored value, so anything else is an attacker-supplied URL.
func (s *Server) analyticsFrameSrcAllowed(src string) bool {
	s.platformAnalyticsMu.RLock()
	settings := s.platformAnalytics
	s.platformAnalyticsMu.RUnlock()
	return settings.Enabled && src != "" && src == settings.ScriptURL
}

// analyticsFrame serves the isolated analytics document. It must be frameable
// by the console, so it overrides the DENY set by securityHeaders. It carries
// no application markup and no credential-readable state: the sandbox on the
// embedding iframe gives it an opaque origin regardless.
func (s *Server) analyticsFrame(w http.ResponseWriter, r *http.Request) {
	origin, _ := s.analyticsScriptOrigin()
	w.Header().Set("Content-Security-Policy", analyticsFrameCSP(origin))
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Cache-Control", "no-store")
	if !s.analyticsFrameSrcAllowed(r.URL.Query().Get("src")) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(analyticsFrameInertHTML))
		return
	}
	// s.assets serves the embedded analytics-frame.html with the right content type.
	s.assets.ServeHTTP(w, r)
}

// analyticsOptions serves the public, non-secret analytics configuration to
// the consent-gated frontend. The script is never loaded by the server; the
// browser requests it only after the visitor consents.
func (s *Server) analyticsOptions(w http.ResponseWriter, r *http.Request) {
	settings, err := s.storeHandle().GetPlatformAnalyticsSettings(r.Context())
	if err != nil {
		adminError(w, http.StatusServiceUnavailable, "analytics_unavailable", "Analytics options are temporarily unavailable.")
		return
	}
	if !settings.Enabled {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":    true,
		"provider":   settings.Provider,
		"script_url": settings.ScriptURL,
		"site_id":    settings.SiteID,
	})
}
