package server

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tiller-router/tiller-router/internal/telemetry"
)

// Every test here uses a loopback collector or none; nothing contacts the
// production collector.

type fakeCollector struct {
	srv   *httptest.Server
	mu    sync.Mutex
	paths []string
}

func newFakeCollector(t *testing.T) *fakeCollector {
	t.Helper()
	c := &fakeCollector{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		c.mu.Lock()
		c.paths = append(c.paths, r.URL.Path)
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"accepted"}`))
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *fakeCollector) count(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, p := range c.paths {
		if p == path {
			n++
		}
	}
	return n
}

var zeroDifficulty = 0

func testTelemetryManager(t *testing.T, url string, counters *telemetry.Counters, env string) *telemetry.Manager {
	t.Helper()
	m := telemetry.New(telemetry.Options{
		DataDir: t.TempDir(), Version: "1.0.0", Environment: env, Counters: counters,
		ServerURL: url, AllowLocalHTTP: true, Difficulty: &zeroDifficulty, Interval: time.Hour,
	})
	m.Start()
	t.Cleanup(m.Stop)
	return m
}

func previewCounters(t *testing.T, app *Server) (map[string]any, map[string]uint64) {
	t.Helper()
	m := telemetry.New(telemetry.Options{DataDir: t.TempDir(), Version: "1.0.0", Counters: app.telemetryCounters, ServerURL: "http://127.0.0.1:9", AllowLocalHTTP: true})
	p, ok := m.Preview()
	if !ok {
		t.Fatal("preview unavailable")
	}
	return p.Metrics, p.Errors
}

func waitMetric(t *testing.T, app *Server, name string, want uint64) (map[string]any, map[string]uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		metrics, errs := previewCounters(t, app)
		if metrics[name] == want || time.Now().After(deadline) {
			return metrics, errs
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertCounts(t *testing.T, label string, got map[string]any, want map[string]uint64) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s = %v, want %d", label, k, got[k], v)
		}
	}
}

func modelsHandler(model string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []any{map[string]any{"id": model}}})
			return
		}
		next(w, r)
	}
}

// One logical request is counted once, whatever the number of provider
// attempts, fallbacks or streamed chunks.
func TestTelemetryCountsLogicalRequestsNotAttempts(t *testing.T) {
	t.Parallel()
	var upstreamCalls atomic.Int64
	failA := modelsHandler("model-a", func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		http.Error(w, `{"error":{"message":"slow down"}}`, http.StatusTooManyRequests)
	})
	okB := modelsHandler("model-b", func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			for _, piece := range []string{"he", "ll", "o"} {
				_, _ = io.WriteString(w, `data: {"id":"c1","object":"chat.completion.chunk","model":"model-b","choices":[{"index":0,"delta":{"content":"`+piece+`"}}]}`+"\n\n")
				flusher.Flush()
			}
			_, _ = io.WriteString(w, `data: {"id":"c1","object":"chat.completion.chunk","model":"model-b","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "ok", "object": "chat.completion", "model": "model-b", "choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "hi"}, "finish_reason": "stop"}}})
	})
	api, secret, canonical, app := cooldownTestHarness(t, failA, okB)

	// Non-streaming: A is rate limited, B serves it.
	resp, _ := clientCall(t, api.base, secret, "/v1/chat/completions", map[string]any{"model": canonical, "messages": []any{map[string]any{"role": "user", "content": "x"}}})
	if resp.StatusCode != 200 {
		t.Fatalf("first request = %d", resp.StatusCode)
	}
	metrics, errs := waitMetric(t, app, "requests_total", 1)
	assertCounts(t, "after fallback request", metrics, map[string]uint64{"requests_total": 1, "requests_successful": 1, "requests_failed": 0, "fallback_requests_total": 1, "fallback_successful_total": 1, "provider_attempts_total": 2})
	if errs["provider_rate_limited"] != 1 || errs["all_providers_failed"] != 0 {
		t.Errorf("errors = %v", errs)
	}

	// Streaming: A is cooling down and skipped (not an attempt); several
	// chunks still make one logical request.
	resp, body := clientCall(t, api.base, secret, "/v1/chat/completions", map[string]any{"model": canonical, "stream": true, "messages": []any{map[string]any{"role": "user", "content": "x"}}})
	if resp.StatusCode != 200 {
		t.Fatalf("stream request = %d %s", resp.StatusCode, body)
	}
	metrics, _ = waitMetric(t, app, "requests_total", 2)
	assertCounts(t, "after streamed request", metrics, map[string]uint64{"requests_total": 2, "requests_successful": 2, "fallback_requests_total": 2, "fallback_successful_total": 2, "provider_attempts_total": 3})
	if calls := upstreamCalls.Load(); calls != 3 {
		t.Errorf("upstream calls = %d, want 3 (attempt counter must match)", calls)
	}
}

// A request whose every target fails counts as one failed request plus the
// all-providers-failed category; an invalid model is a failed request with no
// provider attempt.
func TestTelemetryCountsAllProvidersFailed(t *testing.T) {
	t.Parallel()
	failA := modelsHandler("model-a", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	})
	failB := modelsHandler("model-b", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad key", http.StatusUnauthorized)
	})
	api, secret, canonical, app := cooldownTestHarness(t, failA, failB)
	resp, _ := clientCall(t, api.base, secret, "/v1/chat/completions", map[string]any{"model": canonical, "messages": []any{}})
	if resp.StatusCode < 400 {
		t.Fatalf("status = %d, want failure", resp.StatusCode)
	}
	resp, _ = clientCall(t, api.base, secret, "/v1/chat/completions", map[string]any{"model": "no-such-model", "messages": []any{}})
	if resp.StatusCode != 404 {
		t.Fatalf("unknown model = %d", resp.StatusCode)
	}
	metrics, errs := waitMetric(t, app, "requests_total", 2)
	assertCounts(t, "all failed", metrics, map[string]uint64{"requests_total": 2, "requests_successful": 0, "requests_failed": 2, "fallback_requests_total": 1, "fallback_successful_total": 0, "provider_attempts_total": 2})
	if errs["all_providers_failed"] != 1 || errs["provider_unavailable"] != 1 || errs["provider_authentication_failed"] != 1 {
		t.Errorf("errors = %v", errs)
	}
}

func TestProviderErrorCategory(t *testing.T) {
	for _, tc := range []struct {
		class  string
		status int
		want   telemetry.ErrorCategory
	}{
		{"upstream_timeout", 0, telemetry.ErrorProviderTimeout},
		{"upstream_unreachable", 0, telemetry.ErrorProviderUnavailable},
		{"http_504", 504, telemetry.ErrorProviderTimeout},
		{"http_502", 0, telemetry.ErrorProviderUnavailable},
		{"http_403", 403, telemetry.ErrorProviderAuthenticationFailed},
		{"http_429", 429, telemetry.ErrorProviderRateLimited},
		{"context_limit_exceeded", 400, telemetry.ErrorNone},
		{"upstream_read_error", 0, telemetry.ErrorNone},
	} {
		if got := providerErrorCategory(requestAttempt{failureClass: tc.class, httpStatus: tc.status}); got != tc.want {
			t.Errorf("%s/%d = %v, want %v", tc.class, tc.status, got, tc.want)
		}
	}
}

// Self-hosted: only the administrator's browser session reads or changes
// consent; a management API token cannot.
func TestLocalTelemetryEndpointsRequireAdminSession(t *testing.T) {
	t.Parallel()
	collector := newFakeCollector(t)
	api, _, _, app := cooldownTestHarness(t, modelsHandler("model-a", nil), modelsHandler("model-b", nil))
	app.telemetry = testTelemetryManager(t, collector.srv.URL, app.telemetryCounters, telemetry.EnvironmentSelfHosted)

	anon := &testAPI{t: t, base: api.base, client: http.DefaultClient}
	if status, _, _ := anon.request("GET", "/api/admin/telemetry", nil); status != 401 {
		t.Fatalf("anonymous GET = %d", status)
	}
	// requireAdmin never accepts a bearer token: without a cookie it is 401.
	if status, _ := anon.requestAuth("GET", "/api/admin/telemetry", nil, "Bearer mt-tr-abc.def"); status != 401 {
		t.Fatalf("token GET = %d", status)
	}
	status, payload, _ := api.request("GET", "/api/admin/telemetry", nil)
	if status != 200 {
		t.Fatalf("admin GET = %d %v", status, payload)
	}
	st := payload["status"].(map[string]any)
	if st["state"] != "undecided" || st["show_banner"] != true || st["environment"] != "self-hosted" || payload["preview"] == nil {
		t.Fatalf("status payload = %v", payload)
	}
	previews, _ := payload["previews"].(map[string]any)
	count, _ := previews["count"].(map[string]any)
	meta, _ := previews["metadata"].(map[string]any)
	if count == nil || meta == nil || count["consent_level"] != float64(telemetry.LevelCount) || meta["consent_level"] != float64(telemetry.LevelMetadata) {
		t.Fatalf("previews = %v", previews)
	}
	if count["metrics"] != nil || count["errors"] != nil || meta["metrics"] == nil {
		t.Fatalf("count preview carries metrics or metadata preview lacks them: %v", previews)
	}
	// The undecided banner request carries the previews too, but no catalogue.
	if status, banner, _ := api.request("GET", "/api/admin/telemetry?banner=1", nil); status != 200 || banner["previews"] == nil || banner["catalog"] != nil {
		t.Fatalf("banner payload = %d %v", status, banner)
	}
	noCSRF := &testAPI{t: t, base: api.base, client: api.client}
	if status, _, _ := noCSRF.request("POST", "/api/admin/telemetry/consent", map[string]any{"consent": "enable"}); status != 403 {
		t.Fatalf("consent without CSRF = %d", status)
	}
	if status, _, _ := api.request("POST", "/api/admin/telemetry/consent", map[string]any{"consent": "maybe"}); status != 400 {
		t.Fatalf("bad consent = %d", status)
	}
	if collector.count("/v1/telemetry") != 0 {
		t.Fatal("telemetry sent before consent")
	}
	status, payload, _ = api.request("POST", "/api/admin/telemetry/consent", map[string]any{"consent": "disable"})
	if status != 200 || payload["status"].(map[string]any)["state"] != "disabled" || payload["status"].(map[string]any)["show_banner"] != false {
		t.Fatalf("decline = %d %v", status, payload)
	}
	time.Sleep(200 * time.Millisecond)
	if collector.count("/v1/telemetry") != 0 {
		t.Fatal("telemetry sent after decline")
	}
	status, _, _ = api.request("POST", "/api/admin/telemetry/consent", map[string]any{"consent": "enable"})
	if status != 200 {
		t.Fatalf("enable = %d", status)
	}
	deadline := time.Now().Add(5 * time.Second)
	for collector.count("/v1/telemetry") == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if collector.count("/v1/telemetry") != 1 {
		t.Fatalf("telemetry reports after enable = %d", collector.count("/v1/telemetry"))
	}
	status, payload, _ = api.request("POST", "/api/admin/telemetry/consent", map[string]any{"consent": "count"})
	if status != 200 || payload["status"].(map[string]any)["level"] != float64(1) {
		t.Fatalf("count = %d %v", status, payload)
	}
}

func TestTelemetryDowngradeSaveFailureReportsActiveLevel(t *testing.T) {
	t.Parallel()
	api, _, _, app := cooldownTestHarness(t, modelsHandler("model-a", nil), modelsHandler("model-b", nil))
	var fail atomic.Bool
	app.telemetry = telemetry.New(telemetry.Options{
		DataDir: t.TempDir(), Version: "1.0.0", ServerURL: "http://127.0.0.1:9", AllowLocalHTTP: true,
		PersistFault: func(string) error {
			if fail.Load() {
				return fs.ErrPermission
			}
			return nil
		},
	})
	t.Cleanup(app.telemetry.Stop)
	if err := app.telemetry.SetLevel(telemetry.LevelMetadata); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	code, body, _ := api.request("POST", "/api/admin/telemetry/consent", map[string]any{"consent": "count"})
	if code != http.StatusInternalServerError {
		t.Fatalf("status = %d", code)
	}
	status := body["status"].(map[string]any)
	message := body["error"].(map[string]any)["message"].(string)
	if status["reporting"] != true || status["level"] != float64(telemetry.LevelMetadata) || !strings.Contains(message, "Usage metadata is still being shared.") {
		t.Fatalf("wrong consent failure disclosure: %v", body)
	}
}

// Without an injected manager the endpoints answer, but report telemetry as
// unavailable and refuse consent changes.
func TestTelemetryUnavailableWithoutManager(t *testing.T) {
	t.Parallel()
	api, _, _, _ := cooldownTestHarness(t, modelsHandler("model-a", nil), modelsHandler("model-b", nil))
	status, payload, _ := api.request("GET", "/api/admin/telemetry", nil)
	if status != 200 || payload["status"].(map[string]any)["available"] != false || payload["status"].(map[string]any)["show_banner"] != false {
		t.Fatalf("GET = %d %v", status, payload)
	}
	if status, _, _ := api.request("POST", "/api/admin/telemetry/consent", map[string]any{"consent": "enable"}); status != 503 {
		t.Fatalf("consent = %d", status)
	}
	if status, _, _ := api.request("POST", "/api/admin/feedback", map[string]any{"type": "general", "message": "hi"}); status != 503 {
		t.Fatalf("feedback = %d", status)
	}
}

// Hosted: tenants can neither read nor change installation telemetry; the
// platform administrator can. Tenants can still send feedback.
func TestHostedTelemetryIsPlatformOnly(t *testing.T) {
	t.Parallel()
	collector := newFakeCollector(t)
	app, tenant, _ := hostedAccountServer(t)
	app.telemetry = testTelemetryManager(t, collector.srv.URL, app.telemetryCounters, telemetry.EnvironmentHosted)

	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/admin/telemetry"},
		{"POST", "/api/admin/telemetry/consent"},
		{"GET", "/api/platform/telemetry"},
		{"POST", "/api/platform/telemetry/consent"},
	} {
		status, payload, header := tenant.request(tc.method, tc.path, map[string]any{"consent": "enable"})
		if status == 200 && strings.Contains(header.Get("Content-Type"), "json") {
			t.Fatalf("tenant %s %s = %d %v", tc.method, tc.path, status, payload)
		}
		if _, leaked := payload["preview"]; leaked {
			t.Fatalf("tenant %s %s leaked the preview", tc.method, tc.path)
		}
	}
	if st := app.telemetry.Status(); st.State != telemetry.Undecided {
		t.Fatalf("tenant changed consent: %+v", st)
	}

	jar, _ := cookiejar.New(nil)
	platformClient := &http.Client{Jar: jar}
	platform := &testAPI{t: t, base: tenant.base, client: platformClient}
	status, login, _ := platform.request("POST", "/api/platform/session", map[string]any{"username": "platform-admin", "password": "platform-secret"})
	if status != 200 {
		t.Fatalf("platform login = %d %v", status, login)
	}
	platform.csrf = login["csrf_token"].(string)
	status, payload, _ := platform.request("GET", "/api/platform/telemetry", nil)
	if status != 200 || payload["status"].(map[string]any)["environment"] != "hosted" || payload["preview"] == nil {
		t.Fatalf("platform GET = %d %v", status, payload)
	}
	if status, _, _ := platform.request("POST", "/api/platform/telemetry/consent", map[string]any{"consent": "disable"}); status != 200 {
		t.Fatalf("platform decline = %d", status)
	}
	if st := app.telemetry.Status(); st.State != telemetry.Disabled {
		t.Fatalf("state = %v", st.State)
	}

	status, payload, _ = tenant.request("POST", "/api/admin/feedback", map[string]any{"type": "bug", "message": "tenant feedback", "include_context": true})
	if status != 200 {
		t.Fatalf("tenant feedback = %d %v", status, payload)
	}
}

// Feedback needs a session and CSRF, works with telemetry off, never changes
// consent or sends telemetry, and is limited to five per person per hour.
func TestFeedbackSubmission(t *testing.T) {
	t.Parallel()
	collector := newFakeCollector(t)
	api, _, _, app := cooldownTestHarness(t, modelsHandler("model-a", nil), modelsHandler("model-b", nil))
	app.telemetry = testTelemetryManager(t, collector.srv.URL, app.telemetryCounters, telemetry.EnvironmentSelfHosted)

	status, info, _ := api.request("GET", "/api/admin/feedback", nil)
	if status != 200 || info["available"] != true || info["version"] != "1.0.0" {
		t.Fatalf("feedback info = %d %v", status, info)
	}
	fields, _ := info["fields"].([]any)
	names := []string{}
	for _, f := range fields {
		names = append(names, f.(map[string]any)["name"].(string))
	}
	if len(names) < 2 || names[0] != "environment" || names[1] != "platform" {
		t.Fatalf("feedback context fields = %v", info["fields"])
	}
	anon := &testAPI{t: t, base: api.base, client: http.DefaultClient}
	if status, _, _ := anon.request("POST", "/api/admin/feedback", map[string]any{"type": "general", "message": "hi"}); status != 401 {
		t.Fatalf("anonymous feedback = %d", status)
	}
	noCSRF := &testAPI{t: t, base: api.base, client: api.client}
	if status, _, _ := noCSRF.request("POST", "/api/admin/feedback", map[string]any{"type": "general", "message": "hi"}); status != 403 {
		t.Fatalf("feedback without CSRF = %d", status)
	}
	if status, payload, _ := api.request("POST", "/api/admin/feedback", map[string]any{"type": "complaint", "message": "hi"}); status != 400 {
		t.Fatalf("invalid category = %d %v", status, payload)
	}
	for i := 0; i < feedbackPerHour; i++ {
		status, payload, _ := api.request("POST", "/api/admin/feedback", map[string]any{"type": "general", "subject": "Hello", "message": "message", "reply_email": "me@example.com"})
		if status != 200 {
			t.Fatalf("feedback %d = %d %v", i, status, payload)
		}
	}
	status, _, header := api.request("POST", "/api/admin/feedback", map[string]any{"type": "general", "message": "one too many"})
	if status != 429 || header.Get("Retry-After") == "" {
		t.Fatalf("sixth feedback = %d", status)
	}
	if n := collector.count("/v1/feedback"); n != feedbackPerHour {
		t.Fatalf("collector feedback = %d", n)
	}
	time.Sleep(200 * time.Millisecond)
	if collector.count("/v1/telemetry") != 0 {
		t.Fatal("feedback triggered automatic telemetry")
	}
	if st := app.telemetry.Status(); st.State != telemetry.Undecided {
		t.Fatalf("feedback changed consent: %v", st.State)
	}
}

// Configuration gauges are installation-wide counts with no identifiers.
func TestTelemetryGaugesCountConfiguration(t *testing.T) {
	t.Parallel()
	_, _, _, app := cooldownTestHarness(t, modelsHandler("model-a", nil), modelsHandler("model-b", nil))
	g, err := app.storeHandle().TelemetryGauges(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := g.Map()
	want := map[string]int64{"providers_configured": 2, "providers_enabled": 2, "clients_configured": 1, "routing_profiles_configured": 1, "fallback_routes_configured": 1}
	if len(got) != len(want) {
		t.Fatalf("gauges = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %d", k, got[k], v)
		}
	}
}
