package telemetry_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dellarb/quollcall/protocol"

	"github.com/tiller-router/tiller-router/internal/telemetry"
)

// Every test talks to a loopback mock collector; nothing contacts the
// production collector.

type submission struct {
	Path      string
	Envelope  protocol.Envelope
	PublicKey string
	Data      map[string]json.RawMessage
}

type collector struct {
	srv  *httptest.Server
	mu   sync.Mutex
	subs []submission
}

func newCollector(t *testing.T) *collector {
	t.Helper()
	c := &collector{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		env, pub, _, _, err := protocol.Parse(body)
		if err != nil {
			t.Errorf("collector: unparseable envelope on %s: %v", r.URL.Path, err)
			w.WriteHeader(400)
			return
		}
		if !protocol.Verify(pub, r.URL.Path, body, r.Header.Get("X-Signature")) {
			t.Errorf("collector: bad signature on %s", r.URL.Path)
			w.WriteHeader(401)
			return
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(env.Data, &data); err != nil {
			t.Errorf("collector: data is not an object: %v", err)
		}
		c.mu.Lock()
		c.subs = append(c.subs, submission{Path: r.URL.Path, Envelope: env, PublicKey: env.PublicKey, Data: data})
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"accepted"}`))
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *collector) list(path string) []submission {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []submission
	for _, s := range c.subs {
		if path == "" || s.Path == path {
			out = append(out, s)
		}
	}
	return out
}

func (c *collector) waitFor(t *testing.T, path string, n int) []submission {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if got := c.list(path); len(got) >= n {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("collector received %d %s submissions, want %d", len(c.list(path)), path, n)
	return nil
}

func (c *collector) quiet(t *testing.T, d time.Duration) {
	t.Helper()
	time.Sleep(d)
	if got := c.list(""); len(got) != 0 {
		t.Fatalf("collector received %d submissions, want none", len(got))
	}
}

var zero = 0

type fixture struct {
	dir     string
	version string
	env     string
	policy  int
	url     string
	ctr     *telemetry.Counters
	gauges  func(context.Context) (map[string]any, error)
}

func (f fixture) options() telemetry.Options {
	return telemetry.Options{
		DataDir: f.dir, Version: f.version, Environment: f.env, Deployment: "docker",
		Counters: f.ctr, Gauges: f.gauges, ServerURL: f.url, AllowLocalHTTP: true,
		Difficulty: &zero, Interval: time.Hour, PolicyVersion: f.policy,
	}
}

func (f fixture) manager(t *testing.T) *telemetry.Manager {
	t.Helper()
	m := telemetry.New(f.options())
	m.Start()
	t.Cleanup(m.Stop)
	return m
}

func newFixture(t *testing.T, c *collector) fixture {
	return fixture{dir: t.TempDir(), version: "1.0.0", url: c.srv.URL, ctr: new(telemetry.Counters),
		gauges: func(context.Context) (map[string]any, error) {
			return map[string]any{"providers_configured": 3, "providers_enabled": 2, "clients_configured": 4, "routing_profiles_configured": 1, "fallback_routes_configured": 1}, nil
		}}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func identityDir(dir string) string { return filepath.Join(dir, "quollcall", telemetry.Product) }

func noIdentity(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "quollcall")); !os.IsNotExist(err) {
		t.Fatalf("QuollCall state was created before consent (stat err=%v)", err)
	}
}

// A fresh installation, or an upgrade from a version without telemetry, makes
// no requests, runs no metric provider and creates no identity.
func TestNoConsentSendsNothing(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		c := newCollector(t)
		f := newFixture(t, c)
		var gaugeCalls atomic.Int64
		f.gauges = func(context.Context) (map[string]any, error) { gaugeCalls.Add(1); return map[string]any{}, nil }
		if upgrade {
			must(t, os.WriteFile(filepath.Join(f.dir, "tiller-router.db"), []byte("existing"), 0o600))
			f.version = "0.9.0"
			f.manager(t).Stop()
			f.version = "1.0.0"
		}
		m := f.manager(t)
		if st := m.Status(); st.State != telemetry.Undecided || !st.ShowBanner || st.Reporting {
			t.Fatalf("upgrade=%v state = %+v", upgrade, st)
		}
		c.quiet(t, 300*time.Millisecond)
		noIdentity(t, f.dir)
		if gaugeCalls.Load() != 0 {
			t.Fatal("metric provider ran before consent")
		}
	}
}

// Declining persists across restarts and upgrades, and stops the banner.
func TestDeclinePersists(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	m := f.manager(t)
	must(t, m.SetEnabled(false))
	m.Stop()
	f.version = "1.1.0"
	f.policy = telemetry.PolicyVersion + 1
	m2 := f.manager(t)
	if st := m2.Status(); st.State != telemetry.Disabled || m2.ShowBanner() {
		t.Fatalf("after restart state=%v banner=%v", st.State, m2.ShowBanner())
	}
	c.quiet(t, 300*time.Millisecond)
	noIdentity(t, f.dir)
}

// Opt-in sends an authenticated report with only documented fields; consent
// and identity survive a restart into a new version.
func TestOptInReportsAndPersistsAcrossUpgrade(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	f.env = telemetry.EnvironmentHosted
	f.ctr.RecordRequest(telemetry.Request{Succeeded: true, ProviderAttempts: 1})
	f.ctr.RecordRequest(telemetry.Request{Fallback: true, ProviderAttempts: 2})
	f.ctr.RecordError(telemetry.ErrorProviderRateLimited)
	m := f.manager(t)
	must(t, m.SetEnabled(true))
	first := c.waitFor(t, protocol.TelemetryPath, 1)[0]
	if first.Envelope.Product != telemetry.Product || first.Envelope.Version != "1.0.0" {
		t.Fatalf("envelope = %+v", first.Envelope)
	}
	assertDocumentedTelemetry(t, first.Data)
	var metrics map[string]any
	var errs map[string]uint64
	var env string
	_ = json.Unmarshal(first.Data["metrics"], &metrics)
	_ = json.Unmarshal(first.Data["errors"], &errs)
	_ = json.Unmarshal(first.Data["environment"], &env)
	if metrics["requests_total"] != float64(2) || metrics["providers_configured"] != float64(3) {
		t.Fatalf("metrics = %v", metrics)
	}
	if errs["provider_rate_limited"] != 1 || env != "hosted" {
		t.Fatalf("errors = %v environment = %q", errs, env)
	}
	seed, err := os.ReadFile(filepath.Join(identityDir(f.dir), "identity"))
	if err != nil {
		t.Fatalf("identity not persisted: %v", err)
	}
	m.Stop()

	f.version = "1.1.0"
	m2 := f.manager(t)
	if st := m2.Status(); st.State != telemetry.Enabled || m2.ShowBanner() {
		t.Fatalf("consent lost across upgrade: %+v", st)
	}
	second := c.waitFor(t, protocol.TelemetryPath, 2)[1]
	if second.Envelope.Version != "1.1.0" {
		t.Fatalf("upgrade report version = %q", second.Envelope.Version)
	}
	if second.PublicKey != first.PublicKey {
		t.Fatal("installation identity changed across restart/upgrade")
	}
	again, _ := os.ReadFile(filepath.Join(identityDir(f.dir), "identity"))
	if string(again) != string(seed) {
		t.Fatal("identity file rewritten")
	}
}

func assertDocumentedTelemetry(t *testing.T, data map[string]json.RawMessage) {
	t.Helper()
	allowedTop := map[string]bool{"consent_level": true, "consent_version": true, "session_id": true, "environment": true, "platform": true, "deployment": true, "uptime_seconds": true, "metrics": true, "errors": true}
	for k := range data {
		if !allowedTop[k] {
			t.Errorf("undocumented top-level field %q", k)
		}
	}
	kinds := map[string]string{}
	for _, m := range telemetry.Catalog {
		kinds[m.Name] = m.Kind
	}
	var metrics map[string]any
	var errs map[string]uint64
	_ = json.Unmarshal(data["metrics"], &metrics)
	_ = json.Unmarshal(data["errors"], &errs)
	for k := range metrics {
		if kinds[k] == "" || kinds[k] == "error counter" {
			t.Errorf("undocumented metric %q", k)
		}
	}
	for k := range errs {
		if kinds[k] != "error counter" {
			t.Errorf("undocumented error category %q", k)
		}
	}
	var level, version int
	_ = json.Unmarshal(data["consent_level"], &level)
	_ = json.Unmarshal(data["consent_version"], &version)
	if level != telemetry.ConsentLevel || version < telemetry.PolicyVersion {
		t.Errorf("consent fields = %d/%d", level, version)
	}
}

// A material policy change needs renewed consent before anything is sent.
func TestPolicyChangeRequiresRenewal(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	m := f.manager(t)
	must(t, m.SetEnabled(true))
	c.waitFor(t, protocol.TelemetryPath, 1)
	m.Stop()

	f.policy = telemetry.PolicyVersion + 1
	f.version = "2.0.0"
	m2 := f.manager(t)
	st := m2.Status()
	if st.State != telemetry.Undecided || !st.Renewal || !m2.ShowBanner() {
		t.Fatalf("policy change state = %+v", st)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(c.list("")); n != 1 {
		t.Fatalf("sent %d reports under stale consent", n-1)
	}
	must(t, m2.SetEnabled(true))
	got := c.waitFor(t, protocol.TelemetryPath, 2)[1]
	var version int
	_ = json.Unmarshal(got.Data["consent_version"], &version)
	if version != telemetry.PolicyVersion+1 {
		t.Fatalf("renewed report consent_version = %d", version)
	}
}

// Withdrawal stops future automatic telemetry.
func TestWithdrawalStopsReporting(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	opts := f.options()
	opts.Interval = time.Second
	m := telemetry.New(opts)
	m.Start()
	t.Cleanup(m.Stop)
	must(t, m.SetEnabled(true))
	c.waitFor(t, protocol.TelemetryPath, 1)
	must(t, m.SetEnabled(false))
	n := len(c.list(""))
	time.Sleep(2500 * time.Millisecond)
	if got := len(c.list("")); got != n {
		t.Fatalf("reports continued after withdrawal: %d -> %d", n, got)
	}
}

// DO_NOT_TRACK overrides stored consent.
func TestDoNotTrackOverridesConsent(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE"} {
		t.Run(v, func(t *testing.T) {
			c := newCollector(t)
			f := newFixture(t, c)
			raw, _ := json.Marshal(map[string]any{"state": "enabled", "policy_version": telemetry.PolicyVersion})
			must(t, os.WriteFile(filepath.Join(f.dir, "telemetry-consent.json"), raw, 0o600))
			t.Setenv("DO_NOT_TRACK", v)
			m := f.manager(t)
			st := m.Status()
			if st.State != telemetry.Enabled || !st.DoNotTrack || st.Reporting {
				t.Fatalf("status = %+v", st)
			}
			c.quiet(t, 400*time.Millisecond)
			noIdentity(t, f.dir)
		})
	}
	t.Run("hides the banner", func(t *testing.T) {
		c := newCollector(t)
		f := newFixture(t, c)
		t.Setenv("DO_NOT_TRACK", "1")
		m := f.manager(t)
		if st := m.Status(); st.State != telemetry.Undecided || st.ShowBanner {
			t.Fatalf("status = %+v", st)
		}
	})
}

// Preview needs no network and creates no identity, and is documented.
func TestPreviewIsLocal(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	m := f.manager(t)
	p, ok := m.Preview()
	if !ok {
		t.Fatal("preview unavailable")
	}
	raw, _ := json.Marshal(p)
	var data map[string]json.RawMessage
	_ = json.Unmarshal(raw, &data)
	assertDocumentedTelemetry(t, data)
	if p.SessionID != "00000000000000000000000000000000" || p.Deployment != "docker" || p.Environment != "self-hosted" {
		t.Fatalf("preview = %+v", p)
	}
	// Every catalogue entry is present in the preview: the page shows them all.
	for _, metric := range telemetry.Catalog {
		_, inMetrics := p.Metrics[metric.Name]
		_, inErrors := p.Errors[metric.Name]
		if !inMetrics && !inErrors {
			t.Errorf("catalogue field %q missing from the preview", metric.Name)
		}
	}
	c.quiet(t, 200*time.Millisecond)
	noIdentity(t, f.dir)
	if m.Status().State != telemetry.Undecided {
		t.Fatal("preview changed consent")
	}
}

// A collector outage never blocks startup, shutdown or the caller.
func TestCollectorOutage(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	ln.Close()
	dir := t.TempDir()
	start := time.Now()
	m := telemetry.New(telemetry.Options{DataDir: dir, Version: "1.0.0", ServerURL: dead, AllowLocalHTTP: true, Difficulty: &zero})
	m.Start()
	must(t, m.SetEnabled(true))
	f, err := m.BuildFeedback(telemetry.FeedbackInput{Type: "bug", Message: "hello"})
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := m.SendFeedback(ctx, f); err == nil || !telemetry.Uncertain(err) {
		t.Fatalf("feedback to a dead collector = %v, want an uncertain-delivery error", err)
	}
	m.Stop()
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("outage handling took %s", d)
	}
}

// An invalid collector configuration disables telemetry without failing.
func TestBadConfigurationIsNotFatal(t *testing.T) {
	for name, opts := range map[string]telemetry.Options{
		"plain http":  {DataDir: t.TempDir(), Version: "1.0.0", ServerURL: "http://collector.example"},
		"no data dir": {Version: "1.0.0"},
	} {
		t.Run(name, func(t *testing.T) {
			m := telemetry.New(opts)
			m.Start()
			defer m.Stop()
			if st := m.Status(); st.Available || st.Unavailable == "" || st.ShowBanner {
				t.Fatalf("status = %+v", st)
			}
			if err := m.SendFeedback(context.Background(), telemetry.Feedback{Message: "x"}); err != telemetry.ErrUnavailable {
				t.Fatalf("feedback err = %v", err)
			}
			if err := m.SetEnabled(true); err != telemetry.ErrUnavailable {
				t.Fatalf("SetEnabled err = %v", err)
			}
		})
	}
	var nilManager *telemetry.Manager
	if st := nilManager.Status(); st.Available || st.Reporting || st.ShowBanner {
		t.Fatalf("nil status = %+v", st)
	}
}

// Feedback works whatever the consent, never enables telemetry, never calls
// the metric providers and carries only the approved fields.
func TestFeedbackIndependentOfConsent(t *testing.T) {
	for _, enable := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enable], func(t *testing.T) {
			c := newCollector(t)
			f := newFixture(t, c)
			var calls atomic.Int64
			f.gauges = func(context.Context) (map[string]any, error) { calls.Add(1); return map[string]any{}, nil }
			m := f.manager(t)
			must(t, m.SetEnabled(enable))
			if enable {
				c.waitFor(t, protocol.TelemetryPath, 1)
			}
			before := calls.Load()

			for _, in := range []telemetry.FeedbackInput{
				{Type: "feature_request", Subject: "Idea", Message: "Please add X", ReplyEmail: "me@example.com"},
				{Type: "bug", Message: "Broken", IncludeContext: true},
			} {
				fb, err := m.BuildFeedback(in)
				must(t, err)
				must(t, m.SendFeedback(context.Background(), fb))
			}
			got := c.waitFor(t, protocol.FeedbackPath, 2)
			for i, s := range got {
				for k := range s.Data {
					switch k {
					case "type", "subject", "message", "reply_email":
					case "metadata":
						if i == 0 {
							t.Errorf("metadata sent without the context box ticked")
						}
						var md map[string]string
						_ = json.Unmarshal(s.Data[k], &md)
						for mk := range md {
							if mk != "platform" && mk != "deployment" && mk != "environment" {
								t.Errorf("unapproved metadata %q", mk)
							}
						}
					default:
						t.Errorf("unapproved feedback field %q", k)
					}
				}
			}
			if calls.Load() != before {
				t.Fatal("feedback called the metric provider")
			}
			want := telemetry.Disabled
			if enable {
				want = telemetry.Enabled
			}
			if st := m.Status(); st.State != want {
				t.Fatalf("feedback changed consent to %v", st.State)
			}
			if !enable {
				time.Sleep(200 * time.Millisecond)
				if n := len(c.list(protocol.TelemetryPath)); n != 0 {
					t.Fatalf("feedback triggered %d telemetry reports", n)
				}
			}
		})
	}
}

func TestFeedbackValidation(t *testing.T) {
	m := telemetry.New(telemetry.Options{DataDir: t.TempDir(), Version: "1.0.0", ServerURL: "http://127.0.0.1:9", AllowLocalHTTP: true})
	long := strings.Repeat("a", 5001)
	cases := []telemetry.FeedbackInput{
		{Type: "other", Message: "x"},
		{Type: "general", Message: "   "},
		{Type: "general", Message: long},
		{Type: "general", Message: "x", ReplyEmail: "not an email"},
		{Type: "general", Message: "x", ReplyEmail: "Name <a@b.example>"},
		{Type: "general", Message: "x", Subject: "line\nbreak"},
		{Type: "general", Message: "x", Subject: strings.Repeat("s", 201)},
	}
	for _, in := range cases {
		if _, err := m.BuildFeedback(in); err == nil {
			t.Errorf("accepted invalid feedback %+v", in)
		}
	}
	if _, err := m.BuildFeedback(telemetry.FeedbackInput{Type: "general", Message: long[:5000], Subject: strings.Repeat("s", 200)}); err != nil {
		t.Errorf("rejected maximum-length feedback: %v", err)
	}
}

func TestReportedVersion(t *testing.T) {
	for _, tc := range []struct{ version, commit, want string }{
		{"v0.2.0", "abc123", "0.2.0"},
		{"0.2.0-beta.1", "abc123", "0.2.0-beta.1"},
		{"dev", "abc123", "abc123"},
		{"dev", "unknown", "dev"},
		{"dev", "", "dev"},
	} {
		if got := telemetry.ReportedVersion(tc.version, tc.commit); got != tc.want {
			t.Errorf("ReportedVersion(%q, %q) = %q, want %q", tc.version, tc.commit, got, tc.want)
		}
	}
	if got := telemetry.SanitizeVersion("2026-12-01T08:53:06Z"); got != "2026-12-01T08-53-06Z" {
		t.Errorf("SanitizeVersion = %q", got)
	}
}

// Aggregation recommendations name only modes QuollCall supports.
func TestCatalogAggregationsSupported(t *testing.T) {
	prefix := map[string]string{"gauge": "sum or average", "process counter": "counter_delta", "error counter": "none to set"}
	seen := map[string]bool{}
	for _, m := range telemetry.Catalog {
		if seen[m.Name] || !protocol.Name.MatchString(m.Name) {
			t.Errorf("bad or duplicate metric name %q", m.Name)
		}
		seen[m.Name] = true
		if want, ok := prefix[m.Kind]; !ok || !strings.HasPrefix(m.Aggregation, want) {
			t.Errorf("%s (%s): %q", m.Name, m.Kind, m.Aggregation)
		}
	}
}

// Request counters distinguish logical requests from provider attempts.
func TestCountersSemantics(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	f.gauges = nil
	ctr := f.ctr
	ctr.RecordRequest(telemetry.Request{Succeeded: true, ProviderAttempts: 1})
	ctr.RecordRequest(telemetry.Request{Succeeded: true, Fallback: true, ProviderAttempts: 3})
	ctr.RecordRequest(telemetry.Request{Fallback: true, ProviderAttempts: 2})
	ctr.RecordRequest(telemetry.Request{ClientEnded: true, ProviderAttempts: 1})
	ctr.RecordRequest(telemetry.Request{})
	ctr.RecordError(telemetry.ErrorProviderTimeout)
	ctr.RecordError(telemetry.ErrorNone)
	m := f.manager(t)
	p, _ := m.Preview()
	want := map[string]uint64{"requests_total": 5, "requests_successful": 2, "requests_failed": 2, "fallback_requests_total": 2, "fallback_successful_total": 1, "provider_attempts_total": 7}
	for k, v := range want {
		if p.Metrics[k] != v {
			t.Errorf("%s = %v, want %d", k, p.Metrics[k], v)
		}
	}
	if p.Errors["provider_timeout"] != 1 || len(p.Errors) != 6 {
		t.Errorf("errors = %v", p.Errors)
	}
	var nilCounters *telemetry.Counters
	nilCounters.RecordRequest(telemetry.Request{Succeeded: true})
	nilCounters.RecordError(telemetry.ErrorInternal)
}

// faults injects consent-file failures and records the SDK consent level.
type faults struct {
	save, remove atomic.Bool
	level        atomic.Int64
}

func (fs *faults) hook(op string) error {
	if (op == "save" && fs.save.Load()) || (op == "remove" && fs.remove.Load()) {
		return errors.New("injected " + op + " failure")
	}
	return nil
}

func (f fixture) faultyManager(t *testing.T, fs *faults, interval time.Duration) *telemetry.Manager {
	t.Helper()
	fs.level.Store(-1)
	opts := f.options()
	opts.Interval = interval
	opts.RetryInterval = 20 * time.Millisecond
	opts.PersistFault = fs.hook
	opts.OnConsent = func(level int) { fs.level.Store(int64(level)) }
	m := telemetry.New(opts)
	m.Start()
	t.Cleanup(m.Stop)
	return m
}

// storedState reads the consent file as a restart would.
func storedState(t *testing.T, dir string) telemetry.State {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "telemetry-consent.json"))
	if errors.Is(err, os.ErrNotExist) {
		return telemetry.Undecided
	}
	if err != nil {
		t.Fatal(err)
	}
	var c struct{ State telemetry.State }
	must(t, json.Unmarshal(raw, &c))
	return c.State
}

// Concurrent enable/disable requests leave the consent file, the reported
// status and the SDK's consent agreeing on the last decision.
func TestConcurrentConsentChanges(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	fs := &faults{}
	m := f.faultyManager(t, fs, time.Hour)
	for round := 0; round < 40; round++ {
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(enable bool) {
				defer wg.Done()
				if err := m.SetEnabled(enable); err != nil {
					t.Error(err)
				}
			}(rand.IntN(2) == 0)
		}
		wg.Wait()
		st := m.Status()
		if disk := storedState(t, f.dir); disk != st.State {
			t.Fatalf("round %d: file says %s, status says %s", round, disk, st.State)
		}
		want := int64(0)
		if st.State == telemetry.Enabled {
			want = telemetry.ConsentLevel
		}
		if got := fs.level.Load(); got != want {
			t.Fatalf("round %d: SDK consent level %d, status %s", round, got, st.State)
		}
	}
}

// A withdrawal that cannot be saved still stops reporting at once, shows as
// unsaved, and a restart does not resume reporting while the consent file
// cannot be rewritten.
func TestWithdrawalSaveFailureFailsClosed(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	fs := &faults{}
	m := f.faultyManager(t, fs, time.Second)
	must(t, m.SetEnabled(true))
	c.waitFor(t, protocol.TelemetryPath, 1)

	fs.save.Store(true)
	fs.remove.Store(true)
	err := m.SetEnabled(false)
	if !errors.Is(err, telemetry.ErrWithdrawalUnsaved) {
		t.Fatalf("SetEnabled(false) = %v, want ErrWithdrawalUnsaved", err)
	}
	st := m.Status()
	if st.State != telemetry.Disabled || !st.Unsaved || st.Reporting || m.ShowBanner() {
		t.Fatalf("status after unsaved withdrawal = %+v", st)
	}
	if fs.level.Load() != 0 {
		t.Fatal("SDK still has consent after the withdrawal")
	}
	n := len(c.list(""))
	time.Sleep(1500 * time.Millisecond)
	if got := len(c.list("")); got != n {
		t.Fatalf("reports continued after an unsaved withdrawal: %d -> %d", n, got)
	}

	// Restart with the data directory still unwritable: the file still says
	// enabled, but reporting is held off.
	m.Stop()
	if storedState(t, f.dir) != telemetry.Enabled {
		t.Fatal("test premise: the old consent should still be on disk")
	}
	m2 := f.faultyManager(t, fs, time.Second)
	st = m2.Status()
	if st.State != telemetry.Enabled || !st.Held || st.Reporting || fs.level.Load() != 0 {
		t.Fatalf("restart with unwritable consent = %+v, SDK level %d", st, fs.level.Load())
	}
	time.Sleep(1500 * time.Millisecond)
	if got := len(c.list("")); got != n {
		t.Fatalf("restart resumed reporting: %d -> %d", n, got)
	}

	// The retry saves the withdrawal once the directory is writable again.
	if err := m2.SetEnabled(false); !errors.Is(err, telemetry.ErrWithdrawalUnsaved) {
		t.Fatalf("second withdrawal = %v", err)
	}
	fs.save.Store(false)
	fs.remove.Store(false)
	deadline := time.Now().Add(5 * time.Second)
	for m2.Status().Unsaved {
		if time.Now().After(deadline) {
			t.Fatal("withdrawal never saved after the fault cleared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if storedState(t, f.dir) != telemetry.Disabled {
		t.Fatal("retried withdrawal not on disk")
	}
	m2.Stop()
	m3 := f.faultyManager(t, fs, time.Second)
	if st := m3.Status(); st.State != telemetry.Disabled || st.Unsaved || st.Held {
		t.Fatalf("after saved withdrawal and restart = %+v", st)
	}
}

// When the write fails but the old consent file can be removed, a restart
// reads "no decision" and sends nothing.
func TestWithdrawalSaveFailureRemovesConsent(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	fs := &faults{}
	m := f.faultyManager(t, fs, time.Hour)
	must(t, m.SetEnabled(true))
	c.waitFor(t, protocol.TelemetryPath, 1)
	fs.save.Store(true)
	if err := m.SetEnabled(false); !errors.Is(err, telemetry.ErrWithdrawalUnsaved) {
		t.Fatalf("SetEnabled(false) = %v", err)
	}
	if storedState(t, f.dir) != telemetry.Undecided {
		t.Fatal("old consent left on disk although it could be removed")
	}
	m.Stop()
	fs.save.Store(false)
	m2 := f.faultyManager(t, fs, time.Hour)
	if st := m2.Status(); st.State == telemetry.Enabled || st.Reporting || fs.level.Load() != 0 {
		t.Fatalf("restart after removed consent = %+v", st)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(c.list("")); n != 1 {
		t.Fatalf("sent %d reports after withdrawal", n-1)
	}
}

// A failed enable changes nothing: telemetry stays off.
func TestEnableSaveFailureChangesNothing(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	fs := &faults{}
	m := f.faultyManager(t, fs, time.Hour)
	fs.save.Store(true)
	err := m.SetEnabled(true)
	if err == nil || errors.Is(err, telemetry.ErrWithdrawalUnsaved) {
		t.Fatalf("SetEnabled(true) = %v", err)
	}
	if st := m.Status(); st.State != telemetry.Undecided || st.Reporting || fs.level.Load() != 0 {
		t.Fatalf("status after failed enable = %+v", st)
	}
	c.quiet(t, 300*time.Millisecond)
	noIdentity(t, f.dir)
}

// Install-count mode reports only the common fields: no metrics and no errors.
// Consent files written before levels existed keep meaning the full level.
func TestInstallCountLevelSendsNoMetrics(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	f.ctr.RecordRequest(telemetry.Request{Succeeded: true, ProviderAttempts: 1})
	f.ctr.RecordError(telemetry.ErrorProviderRateLimited)
	m := f.manager(t)
	must(t, m.SetLevel(telemetry.LevelCount))
	if st := m.Status(); st.Level != telemetry.LevelCount || !st.Reporting {
		t.Fatalf("status = %+v", st)
	}
	got := c.waitFor(t, protocol.TelemetryPath, 1)[0]
	for _, k := range []string{"metrics", "errors"} {
		if v, ok := got.Data[k]; ok && string(v) != "null" && string(v) != "{}" {
			t.Errorf("install-count report carries %s = %s", k, v)
		}
	}
	var level int
	_ = json.Unmarshal(got.Data["consent_level"], &level)
	if level != telemetry.LevelCount {
		t.Fatalf("consent_level = %d", level)
	}
	if p, ok := m.Preview(); !ok || len(p.Metrics) != 0 || len(p.Errors) != 0 {
		t.Fatalf("preview = %+v", p)
	}
	m.Stop()

	// The level survives a restart.
	m2 := f.manager(t)
	if st := m2.Status(); st.Level != telemetry.LevelCount {
		t.Fatalf("level after restart = %d", st.Level)
	}
	m2.Stop()

	// A pre-level consent file means usage metadata.
	old := fixture{dir: t.TempDir(), version: "1.0.0", url: c.srv.URL, ctr: new(telemetry.Counters)}
	must(t, os.WriteFile(filepath.Join(old.dir, "telemetry-consent.json"), []byte(`{"state":"enabled","policy_version":1,"decided_at":"2026-01-01T00:00:00Z"}`), 0o600))
	m3 := old.manager(t)
	if st := m3.Status(); st.Level != telemetry.LevelMetadata || st.State != telemetry.Enabled {
		t.Fatalf("legacy consent status = %+v", st)
	}
	if err := m3.SetLevel(7); err == nil {
		t.Fatal("unknown level accepted")
	}
}

// Each option is previewable on its own, whatever the stored choice, before
// anything is granted or widened.
func TestPreviewLevelsAreIndependent(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	m := f.manager(t)
	count, ok := m.PreviewLevel(telemetry.LevelCount)
	if !ok || count.ConsentLevel != telemetry.LevelCount || len(count.Metrics) != 0 || len(count.Errors) != 0 {
		t.Fatalf("count preview = %+v ok=%v", count, ok)
	}
	meta, ok := m.PreviewLevel(telemetry.LevelMetadata)
	if !ok || meta.ConsentLevel != telemetry.LevelMetadata || len(meta.Metrics) == 0 || len(meta.Errors) == 0 {
		t.Fatalf("metadata preview = %+v ok=%v", meta, ok)
	}
	if _, ok := m.PreviewLevel(7); ok {
		t.Fatal("unknown level previewed")
	}
	// Once the narrower option is chosen, the wider one is still previewable.
	must(t, m.SetLevel(telemetry.LevelCount))
	meta, ok = m.PreviewLevel(telemetry.LevelMetadata)
	if !ok || len(meta.Metrics) == 0 {
		t.Fatalf("metadata preview after count consent = %+v", meta)
	}
	if cur, _ := m.Preview(); len(cur.Metrics) != 0 {
		t.Fatalf("current preview leaked metrics at count level: %+v", cur)
	}
}

// A persisted level that is neither legacy (0) nor supported fails closed.
func TestUnsupportedPersistedLevelFailsClosed(t *testing.T) {
	for _, level := range []int{-1, 3, 7, 99} {
		c := newCollector(t)
		f := newFixture(t, c)
		raw, _ := json.Marshal(map[string]any{"state": "enabled", "level": level, "policy_version": telemetry.PolicyVersion})
		must(t, os.WriteFile(filepath.Join(f.dir, "telemetry-consent.json"), raw, 0o600))
		m := f.manager(t)
		st := m.Status()
		if st.State != telemetry.Undecided || st.Reporting || st.Level != 0 || !st.ShowBanner {
			t.Fatalf("level %d: status = %+v", level, st)
		}
		c.quiet(t, 300*time.Millisecond)
		noIdentity(t, f.dir)
		m.Stop()
	}
	// Supported levels, and the legacy zero level, keep working.
	for _, tc := range []struct{ level, want int }{{0, telemetry.LevelMetadata}, {1, telemetry.LevelCount}, {2, telemetry.LevelMetadata}} {
		f := fixture{dir: t.TempDir(), version: "1.0.0", url: newCollector(t).srv.URL, ctr: new(telemetry.Counters)}
		raw, _ := json.Marshal(map[string]any{"state": "enabled", "level": tc.level, "policy_version": telemetry.PolicyVersion})
		must(t, os.WriteFile(filepath.Join(f.dir, "telemetry-consent.json"), raw, 0o600))
		m := f.manager(t)
		if st := m.Status(); st.State != telemetry.Enabled || st.Level != tc.want {
			t.Fatalf("level %d: status = %+v", tc.level, st)
		}
		m.Stop()
	}
	// An explicit decline stays a decline whatever stray level it carries.
	f := fixture{dir: t.TempDir(), version: "1.0.0", url: newCollector(t).srv.URL, ctr: new(telemetry.Counters)}
	must(t, os.WriteFile(filepath.Join(f.dir, "telemetry-consent.json"), []byte(`{"state":"disabled","level":99,"policy_version":1}`), 0o600))
	m := f.manager(t)
	if st := m.Status(); st.State != telemetry.Disabled {
		t.Fatalf("declined status = %+v", st)
	}
	m.Stop()
}

// The feedback disclosure names exactly the fields the submission attaches.
func TestFeedbackContextFieldsMatchSubmission(t *testing.T) {
	c := newCollector(t)
	f := newFixture(t, c)
	m := f.manager(t)
	fields := m.FeedbackContextFields()
	got := map[string]string{}
	for _, fl := range fields {
		got[fl.Name] = fl.Value
	}
	fb, err := m.BuildFeedback(telemetry.FeedbackInput{Type: "general", Message: "hi", IncludeContext: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(fb.Metadata) || len(fields) != len(fb.Metadata) {
		t.Fatalf("fields %v do not match metadata %v", fields, fb.Metadata)
	}
	for k, v := range fb.Metadata {
		if got[k] != v {
			t.Fatalf("field %q = %q, metadata has %q", k, got[k], v)
		}
	}
	for _, k := range []string{"environment", "platform", "deployment"} {
		if _, ok := got[k]; !ok {
			t.Errorf("field %q not listed: %v", k, fields)
		}
	}
}
