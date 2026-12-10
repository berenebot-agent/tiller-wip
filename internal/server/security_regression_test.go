package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tiller-router/tiller-router/internal/config"
	"github.com/tiller-router/tiller-router/internal/database"
	"github.com/tiller-router/tiller-router/internal/database/dbtest"
)

func TestClientIPTrustBoundary(t *testing.T) {
	t.Parallel()
	trusted := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	cdnChain := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16"), netip.MustParsePrefix("198.51.100.0/24")}
	tests := []struct {
		name, remote, forwarded string
		trusted                 []netip.Prefix
		want                    string
	}{
		{name: "trust disabled ignores header", remote: "172.18.0.4:8080", forwarded: "198.51.100.7", trusted: nil, want: "172.18.0.4"},
		{name: "untrusted peer ignores header", remote: "192.0.2.8:8080", forwarded: "198.51.100.7", trusted: trusted, want: "192.0.2.8"},
		{name: "trusted proxy uses rightmost untrusted hop", remote: "172.18.0.4:8080", forwarded: "198.51.100.7, 172.18.0.9", trusted: trusted, want: "198.51.100.7"},
		{name: "trusted chain walks right to left", remote: "172.18.0.4:8080", forwarded: "198.51.100.7, 172.18.0.9, 172.18.0.10", trusted: trusted, want: "198.51.100.7"},
		{name: "malformed header falls back direct", remote: "172.18.0.4:8080", forwarded: "198.51.100.7, not-an-ip", trusted: trusted, want: "172.18.0.4"},
		{name: "empty header falls back direct", remote: "172.18.0.4:8080", forwarded: "", trusted: trusted, want: "172.18.0.4"},
		{name: "CDN edge and reverse proxy both skipped", remote: "172.18.0.4:8080", forwarded: "203.0.113.9, 198.51.100.20, 172.18.0.9", trusted: cdnChain, want: "203.0.113.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://router.test/api/admin/session", nil)
			r.RemoteAddr = tt.remote
			r.Header.Set("X-Forwarded-For", tt.forwarded)
			if got := clientIP(r, tt.trusted); got != tt.want {
				t.Fatalf("clientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRequestClientIPTrustBoundary(t *testing.T) {
	t.Parallel()
	trusted := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	trustedV6 := []netip.Prefix{netip.MustParsePrefix("2001:db8::/32")}
	tests := []struct {
		name, remote, realIP, forwarded string
		trusted                         []netip.Prefix
		want                            string
	}{
		{name: "trust disabled ignores headers", remote: "172.18.0.4:8080", forwarded: "198.51.100.7", realIP: "198.51.100.7", trusted: nil, want: "172.18.0.4"},
		{name: "untrusted peer ignores fake XFF", remote: "192.0.2.8:8080", forwarded: "198.51.100.7", trusted: trusted, want: "192.0.2.8"},
		{name: "untrusted peer ignores fake X-Real-IP", remote: "192.0.2.8:8080", realIP: "198.51.100.7", trusted: trusted, want: "192.0.2.8"},
		{name: "trusted proxy IGNORES X-Real-IP in favour of the XFF walk", remote: "172.18.0.4:8080", realIP: "198.51.100.7", forwarded: "203.0.113.55", trusted: trusted, want: "203.0.113.55"},
		{name: "spoofed X-Real-IP alone never becomes the client address", remote: "172.18.0.4:8080", realIP: "203.0.113.7", trusted: trusted, want: "172.18.0.4"},
		{name: "trusted proxy ignores malicious leftmost XFF", remote: "172.18.0.4:8080", forwarded: "1.2.3.4, 203.0.113.55", trusted: trusted, want: "203.0.113.55"},
		{name: "trusted chain walks right to left", remote: "172.18.0.4:8080", forwarded: "198.51.100.7, 172.18.0.9, 172.18.0.10", trusted: trusted, want: "198.51.100.7"},
		{name: "malformed XFF falls back direct", remote: "172.18.0.4:8080", forwarded: "198.51.100.7, not-an-ip", trusted: trusted, want: "172.18.0.4"},
		{name: "empty XFF falls back direct", remote: "172.18.0.4:8080", forwarded: "", trusted: trusted, want: "172.18.0.4"},
		{name: "IPv6 trusted proxy with IPv6 client", remote: "[2001:db8::1]:8080", forwarded: "2001:db8::1234", trusted: trustedV6, want: "2001:db8::1234"},
		{name: "IPv6 trusted proxy returns rightmost untrusted hop", remote: "[2001:db8::1]:8080", forwarded: "203.0.113.9, 2001:db8::1234", trusted: trustedV6, want: "203.0.113.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, _ := newSecurityTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080", TrustedProxies: tt.trusted})
			r := httptest.NewRequest(http.MethodPost, "http://router.test/v1/chat/completions", nil)
			r.RemoteAddr = tt.remote
			if tt.realIP != "" {
				r.Header.Set("X-Real-IP", tt.realIP)
			}
			if tt.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tt.forwarded)
			}
			if got := app.requestClientIP(r); got != tt.want {
				t.Fatalf("requestClientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEveryAdministrativeRouteRequiresAuthentication(t *testing.T) {
	t.Parallel()
	app, _ := newSecurityTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080"})
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/admin/session"}, {http.MethodDelete, "/api/admin/session"},
		{http.MethodGet, "/api/admin/provider-types"}, {http.MethodGet, "/api/admin/providers"}, {http.MethodPost, "/api/admin/providers"},
		{http.MethodPatch, "/api/admin/providers/id"}, {http.MethodDelete, "/api/admin/providers/id"}, {http.MethodPut, "/api/admin/providers/id/credential"},
		{http.MethodPost, "/api/admin/providers/id/refresh"}, {http.MethodGet, "/api/admin/providers/id/models"}, {http.MethodGet, "/api/admin/models"},
		{http.MethodGet, "/api/admin/virtual-groups"}, {http.MethodPost, "/api/admin/virtual-groups"}, {http.MethodPatch, "/api/admin/virtual-groups/id"},
		{http.MethodDelete, "/api/admin/virtual-groups/id"}, {http.MethodGet, "/api/admin/virtual-models"}, {http.MethodPost, "/api/admin/virtual-models"},
		{http.MethodPatch, "/api/admin/virtual-models/id"}, {http.MethodDelete, "/api/admin/virtual-models/id"}, {http.MethodGet, "/api/admin/client-keys"},
		{http.MethodPost, "/api/admin/client-keys"}, {http.MethodPatch, "/api/admin/client-keys/id"}, {http.MethodDelete, "/api/admin/client-keys/id"},
		{http.MethodPost, "/api/admin/client-keys/id/rotate"}, {http.MethodGet, "/api/admin/client-keys/id/permissions"}, {http.MethodPut, "/api/admin/client-keys/id/permissions"},
		{http.MethodGet, "/api/admin/client-keys/id/activity"}, {http.MethodGet, "/api/admin/client-keys/id/activity/export"}, {http.MethodDelete, "/api/admin/client-keys/id/activity"},
		{http.MethodGet, "/api/admin/virtual-models/id/activity"}, {http.MethodGet, "/api/admin/virtual-models/id/activity/export"},
		{http.MethodGet, "/api/admin/models/id/activity"}, {http.MethodGet, "/api/admin/models/id/activity/export"},
		{http.MethodGet, "/api/admin/settings"}, {http.MethodPut, "/api/admin/settings"}, {http.MethodPost, "/api/admin/notifications/test"},
		{http.MethodGet, "/api/admin/usage"}, {http.MethodGet, "/api/admin/activity"}, {http.MethodGet, "/api/admin/activity/export"}, {http.MethodGet, "/api/admin/activity/id/attempts"},
		{http.MethodGet, "/api/admin/cooldown"}, {http.MethodDelete, "/api/admin/cooldown"},
		{http.MethodGet, "/api/admin/health"}, {http.MethodGet, "/api/admin/backup/export"},
		{http.MethodGet, "/api/admin/debug/memory"},
	}
	for _, route := range routes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			req := httptest.NewRequest(route.method, route.path, nil)
			response := httptest.NewRecorder()
			app.Handler().ServeHTTP(response, req)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", response.Code)
			}
		})
	}
}

func TestPlatformStatsRequireAuthentication(t *testing.T) {
	t.Parallel()
	app, _ := newSecurityTestServer(t, config.Config{
		Mode: config.ModeHosted, TillerPlatformAdminUser: "platform-admin", TillerPlatformAdminPassword: "platform-secret",
		DataDir: t.TempDir(), ListenAddr: ":8080", PublicURL: "https://tiller.example.com", TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/platform/stats", nil)
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated platform stats status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestPlatformStatsRequirePlatformAuthentication(t *testing.T) {
	t.Parallel()
	_, userAPI, _ := hostedServerHarness(t, false)
	status, payload, _ := userAPI.request(http.MethodGet, "/api/platform/stats", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("customer-authenticated platform stats status = %d, payload %v, want %d", status, payload, http.StatusUnauthorized)
	}
}

func newSecurityTestServer(t *testing.T, cfg config.Config) (*Server, *database.DB) {
	t.Helper()
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	app := newTestServer(t, cfg, db)
	return app, db
}

func TestAdminSessionCookieFlagsAndCSRF(t *testing.T) {
	t.Parallel()
	app, _ := newSecurityTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080"})
	router := httptest.NewServer(app.Handler())
	t.Cleanup(router.Close)

	request := func(method, path string, body io.Reader, cookie, csrf string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, router.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != "" {
			req.Header.Set("Cookie", sessionCookie+"="+cookie)
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		resp, err := router.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	login := request(http.MethodPost, "/api/admin/session", strings.NewReader(`{"username":"admin","password":"correct horse"}`), "", "")
	defer login.Body.Close()
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login: %d", login.StatusCode)
	}
	setCookie := login.Header.Get("Set-Cookie")
	if !strings.Contains(setCookie, "HttpOnly") || !strings.Contains(setCookie, "SameSite=Strict") || !strings.Contains(setCookie, "Path=/") {
		t.Fatalf("session cookie missing required flags: %q", setCookie)
	}
	if strings.Contains(setCookie, "; Secure") {
		t.Fatalf("plain HTTP session unexpectedly marked Secure: %q", setCookie)
	}
	var loginPayload struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.NewDecoder(login.Body).Decode(&loginPayload); err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(strings.SplitN(setCookie, ";", 2)[0], "=", 2)
	if len(parts) != 2 || parts[1] == "" {
		t.Fatalf("session cookie missing value: %q", setCookie)
	}
	token := parts[1]

	csrfFail := request(http.MethodPut, "/api/admin/settings", strings.NewReader(`{}`), token, "")
	csrfFail.Body.Close()
	if csrfFail.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF token status = %d, want 403", csrfFail.StatusCode)
	}
	logout := request(http.MethodDelete, "/api/admin/session", nil, token, loginPayload.CSRF)
	logout.Body.Close()
	if logout.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", logout.StatusCode)
	}
	var revoked bool
	for _, cookie := range logout.Header.Values("Set-Cookie") {
		if strings.Contains(cookie, "Max-Age=0") {
			revoked = true
		}
	}
	if !revoked {
		t.Fatalf("logout cookie did not revoke browser cookie: %q", logout.Header.Values("Set-Cookie"))
	}
}

func TestSecureCookieTrustedProxiesAndTLS(t *testing.T) {
	t.Parallel()
	trusted := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	app, _ := newSecurityTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080", TrustedProxies: trusted})
	router := httptest.NewServer(app.Handler())
	t.Cleanup(router.Close)
	req, _ := http.NewRequest(http.MethodPost, router.URL+"/api/admin/session", strings.NewReader(`{"username":"admin","password":"correct horse"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := router.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Set-Cookie"), "; Secure") {
		t.Fatalf("trusted HTTPS proxy cookie missing Secure: %q", resp.Header.Get("Set-Cookie"))
	}

	tlsApp, _ := newSecurityTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080"})
	tlsRouter := httptest.NewTLSServer(tlsApp.Handler())
	t.Cleanup(tlsRouter.Close)
	tlsClient := tlsRouter.Client()
	tlsClient.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // test server certificate
	tlsReq, _ := http.NewRequest(http.MethodPost, tlsRouter.URL+"/api/admin/session", strings.NewReader(`{"username":"admin","password":"correct horse"}`))
	tlsReq.Header.Set("Content-Type", "application/json")
	tlsResp, err := tlsClient.Do(tlsReq)
	if err != nil {
		t.Fatal(err)
	}
	tlsResp.Body.Close()
	if !strings.Contains(tlsResp.Header.Get("Set-Cookie"), "; Secure") {
		t.Fatalf("direct TLS cookie missing Secure: %q", tlsResp.Header.Get("Set-Cookie"))
	}
}

func TestSpoofedForwardedProtoFromUntrustedPeerDoesNotSetSecureCookie(t *testing.T) {
	t.Parallel()
	trusted := []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}
	app, _ := newSecurityTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080", TrustedProxies: trusted})
	router := httptest.NewServer(app.Handler())
	t.Cleanup(router.Close)

	req, _ := http.NewRequest(http.MethodPost, router.URL+"/api/admin/session", strings.NewReader(`{"username":"admin","password":"correct horse"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := router.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Contains(resp.Header.Get("Set-Cookie"), "; Secure") {
		t.Fatalf("untrusted forwarded proto unexpectedly marked cookie Secure: %q", resp.Header.Get("Set-Cookie"))
	}
}

// TestSameOriginRequestLocalHTTPSProxyTermination covers the narrow local-mode
// allowance for an HTTPS-terminating reverse proxy: the browser Origin is
// https while the upstream request is plain HTTP with the Host preserved. The
// allowance requires explicit Sec-Fetch-Site: same-origin and an exact
// host:port match; hosted validation is unchanged.
func TestSameOriginRequestLocalHTTPSProxyTermination(t *testing.T) {
	t.Parallel()
	local := &Server{config: config.Config{Mode: config.ModeLocal}}
	localTrusted := &Server{config: config.Config{Mode: config.ModeLocal, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}}}
	hosted := &Server{config: config.Config{Mode: config.ModeHosted, PublicURL: "https://app.example.com"}}
	tests := []struct {
		name     string
		server   *Server
		host     string
		remote   string
		origin   string
		site     string
		xfp      string
		platform bool
		want     bool
	}{
		{name: "direct http exact origin", server: local, host: "tiller.example.com", origin: "http://tiller.example.com", site: "same-origin", want: true},
		{name: "direct http exact origin without fetch metadata", server: local, host: "tiller.example.com", origin: "http://tiller.example.com", want: true},
		{name: "missing origin allowed for non-browser clients", server: local, host: "tiller.example.com", want: true},
		{name: "https origin via terminating proxy with fetch metadata", server: local, host: "tiller.example.com", origin: "https://tiller.example.com", site: "same-origin", want: true},
		{name: "https origin via terminating proxy with port", server: local, host: "tiller.example.com:8443", origin: "https://tiller.example.com:8443", site: "same-origin", want: true},
		{name: "https origin without fetch metadata denied", server: local, host: "tiller.example.com", origin: "https://tiller.example.com", want: false},
		{name: "https origin with fetch none denied", server: local, host: "tiller.example.com", origin: "https://tiller.example.com", site: "none", want: false},
		{name: "https origin with cross-site fetch metadata denied", server: local, host: "tiller.example.com", origin: "https://tiller.example.com", site: "cross-site", want: false},
		{name: "https origin different host denied", server: local, host: "tiller.example.com", origin: "https://evil.example.com", site: "same-origin", want: false},
		{name: "https origin different port denied", server: local, host: "tiller.example.com:8443", origin: "https://tiller.example.com", site: "same-origin", want: false},
		{name: "https origin with path denied", server: local, host: "tiller.example.com", origin: "https://tiller.example.com/login", site: "same-origin", want: false},
		{name: "https origin with credentials denied", server: local, host: "tiller.example.com", origin: "https://user@tiller.example.com", site: "same-origin", want: false},
		{name: "https origin with query denied", server: local, host: "tiller.example.com", origin: "https://tiller.example.com?next=/", site: "same-origin", want: false},
		{name: "trusted proxy https exact origin retained", server: localTrusted, host: "tiller.example.com", remote: "203.0.113.9:54321", origin: "https://tiller.example.com", xfp: "https", want: true},
		{name: "hosted exact public origin retained", server: hosted, host: "app.example.com", origin: "https://app.example.com", site: "same-origin", want: true},
		{name: "hosted http origin denied despite fetch metadata", server: hosted, host: "app.example.com", origin: "http://app.example.com", site: "same-origin", want: false},
		{name: "hosted non-public host denied despite fetch metadata", server: hosted, host: "proxy.example.com", origin: "https://proxy.example.com", site: "same-origin", want: false},
		{name: "hosted platform listener unchanged", server: hosted, host: "console.example.com", origin: "https://console.example.com", site: "same-origin", platform: true, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequest(http.MethodPost, "http://"+tt.host+"/api/admin/session", nil)
			if tt.remote != "" {
				r.RemoteAddr = tt.remote
			}
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			if tt.site != "" {
				r.Header.Set("Sec-Fetch-Site", tt.site)
			}
			if tt.xfp != "" {
				r.Header.Set("X-Forwarded-Proto", tt.xfp)
			}
			if tt.platform {
				r = r.WithContext(context.WithValue(r.Context(), platformListenerContextKey{}, true))
			}
			if got := tt.server.sameOriginRequest(r); got != tt.want {
				t.Fatalf("sameOriginRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestAdminLoginBehindHTTPSOriginWithoutTrustedProxy proves a stock local
// install (no public URL, no trusted proxies) accepts a browser login whose
// HTTPS Origin arrived over plain HTTP from a terminating proxy, while the
// same request without Fetch Metadata is denied and the session cookie policy
// is unchanged (no Secure without a trusted signal or the explicit flag).
func TestAdminLoginBehindHTTPSOriginWithoutTrustedProxy(t *testing.T) {
	t.Parallel()
	app, _ := newSecurityTestServer(t, config.Config{TillerUser: "admin", TillerUserPassword: "correct horse", DataDir: t.TempDir(), ListenAddr: ":8080"})
	router := httptest.NewServer(app.Handler())
	t.Cleanup(router.Close)
	host := strings.TrimPrefix(router.URL, "http://")

	login := func(headers map[string]string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, router.URL+"/api/admin/session", strings.NewReader(`{"username":"admin","password":"correct horse"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := router.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Set-Cookie")
	}

	if status, _ := login(map[string]string{"Origin": "https://" + host}); status != http.StatusBadRequest {
		t.Fatalf("https login without fetch metadata = %d, want 400", status)
	}
	if status, _ := login(map[string]string{"Origin": "https://evil.example.com", "Sec-Fetch-Site": "same-origin"}); status != http.StatusBadRequest {
		t.Fatalf("cross-site https login = %d, want 400", status)
	}
	if status, _ := login(map[string]string{"Origin": "http://" + host}); status != http.StatusOK {
		t.Fatalf("direct http login = %d, want 200", status)
	}
	status, setCookie := login(map[string]string{"Origin": "https://" + host, "Sec-Fetch-Site": "same-origin"})
	if status != http.StatusOK {
		t.Fatalf("https-origin login behind terminating proxy = %d, want 200", status)
	}
	if !strings.Contains(setCookie, sessionCookie+"=") {
		t.Fatalf("https-origin login did not set a session cookie: %q", setCookie)
	}
	if strings.Contains(setCookie, "; Secure") {
		t.Fatalf("stock local login unexpectedly marked cookie Secure: %q", setCookie)
	}
}
