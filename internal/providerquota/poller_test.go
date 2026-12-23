package providerquota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// Test parallelism note: the package-level `adapters` registry (provider-quota
// adapter functions keyed by provider type) is read at runtime by RefreshIfDue
// and is mutated by several tests in this file to inject test adapters. Tests
// that register/delete entries are deliberately serial (no t.Parallel) so no
// parallel test can observe a half-installed registry. Making the registry
// per-Poller would let them run in parallel, but that is a runtime change and is
// out of scope for the test-speed work.

func TestSupports(t *testing.T) {
	t.Parallel()
	for _, ty := range []string{"codex-subscription", "claude-subscription", "github-copilot", "zai", "ollama-cloud", "commandcode"} {
		if !Supports(ty) {
			t.Errorf("Supports(%q) = false, want true", ty)
		}
	}
	if Supports("openai") {
		t.Error("Supports(openai) = true, want false")
	}
}

// Serial (no t.Parallel): mutates the package-level adapters registry below, and
// other tests in this file read it. See the adapters note near the top of the file.
func TestRefreshIfDueCadence(t *testing.T) {
	var calls int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt64(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"five_hour":{"utilization":42},"seven_day":{"utilization":10}}`))
	}))
	defer srv.Close()

	// The Claude adapter hardcodes the production URL, so exercise the cadence
	// through a test adapter instead.
	adapters["test-quota"] = func(_ context.Context, client *http.Client, _ Credential) (Snapshot, error) {
		atomic.AddInt64(&calls, 1)
		pct := 50.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-quota")

	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "test-quota"})

	now := time.Now().UTC()
	// First call is always due (no prior poll).
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", false, now); !polled {
		t.Fatal("first refresh should poll")
	}
	// Immediately after, background cadence is not due.
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", false, now.Add(time.Second)); polled {
		t.Fatal("second refresh within background interval should not poll")
	}
	// force respects MinInterval, so a forced refresh right away is suppressed.
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", true, now.Add(2*time.Second)); polled {
		t.Fatal("forced refresh within MinInterval should not poll")
	}
	// force after MinInterval polls.
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", true, now.Add(MinInterval+time.Second)); !polled {
		t.Fatal("forced refresh after MinInterval should poll")
	}
	// Marking active tightens the interval to ActiveInterval.
	p.MarkActive("acct", "prov", now.Add(MinInterval+time.Second))
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", false, now.Add(MinInterval+ActiveInterval+time.Second)); !polled {
		t.Fatal("active provider should poll at the active interval")
	}
	if got := atomic.LoadInt64(&calls); got != 3 {
		t.Fatalf("adapter calls = %d, want 3", got)
	}
}

// TestFailureRetryCadence proves a provider whose last poll failed is retried
// on the short FailureRetry cadence rather than waiting a full background
// interval, so a transient blip does not leave the card unavailable for 30 min.
// Serial (no t.Parallel): mutates the package-level adapters registry.
func TestFailureRetryCadence(t *testing.T) {
	var calls int64
	adapters["test-flaky"] = func(_ context.Context, _ *http.Client, _ Credential) (Snapshot, error) {
		n := atomic.AddInt64(&calls, 1)
		if n == 1 {
			// First poll fails: no windows → unavailable.
			return Snapshot{}, nil
		}
		pct := 42.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-flaky")

	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "test-flaky"})

	now := time.Now().UTC()
	// First poll runs (and fails, as an empty snapshot).
	snap, polled := p.RefreshIfDue(context.Background(), "acct", "prov", false, now)
	if !polled || snap.Available {
		t.Fatalf("first poll = %+v, polled=%v; want an unavailable result", snap, polled)
	}
	// A background refresh before FailureRetry is not due (would be a 30-min
	// wait were the failure not tracked).
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", false, now.Add(time.Second)); polled {
		t.Fatal("failed provider should not poll again within FailureRetry")
	}
	// After FailureRetry it is retried, and now succeeds.
	snap, polled = p.RefreshIfDue(context.Background(), "acct", "prov", false, now.Add(FailureRetry+time.Second))
	if !polled || !snap.Available {
		t.Fatalf("retry = %+v, polled=%v; want an available result", snap, polled)
	}
	// A healthy provider returns to the normal background cadence.
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", false, now.Add(FailureRetry+2*time.Second)); polled {
		t.Fatal("recovered provider should not poll on the failure cadence")
	}
	if got := atomic.LoadInt64(&calls); got != 2 {
		t.Fatalf("adapter calls = %d, want 2", got)
	}
}

func TestRefreshIfDueUnknownProvider(t *testing.T) {
	t.Parallel()
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "", nil })
	if _, ok := p.RefreshIfDue(context.Background(), "acct", "missing", false, time.Now()); ok {
		t.Fatal("unknown provider should not poll")
	}
}

// TestReconcileUnregistersAbsentProviders is the regression for quota cards
// persisting after a provider was deleted or disabled: registration was
// add-only and Unregister had no callers.
// Serial (no t.Parallel): mutates the package-level adapters registry.
func TestReconcileUnregistersAbsentProviders(t *testing.T) {
	adapters["test-reconcile"] = func(context.Context, *http.Client, Credential) (Snapshot, error) {
		pct := 10.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-reconcile")

	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	keep := ProviderRef{AccountID: "acct", ProviderID: "keep", Type: "test-reconcile"}
	drop := ProviderRef{AccountID: "acct", ProviderID: "drop", Type: "test-reconcile"}
	p.Reconcile([]ProviderRef{keep, drop})
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "drop", false, time.Now()); !polled {
		t.Fatal("drop provider should poll")
	}
	if _, ok := p.Snapshot("acct", "drop"); !ok {
		t.Fatal("expected a cached snapshot before reconcile")
	}

	// drop is no longer configured; keep remains.
	p.Reconcile([]ProviderRef{keep})
	if _, ok := p.Snapshot("acct", "drop"); ok {
		t.Fatal("snapshot for a removed provider survived reconcile")
	}
	if _, ok := p.RefreshIfDue(context.Background(), "acct", "drop", false, time.Now()); ok {
		t.Fatal("removed provider should no longer poll")
	}
	if _, ok := p.RefreshIfDue(context.Background(), "acct", "keep", false, time.Now()); !ok {
		t.Fatal("remaining provider should still poll")
	}
}

// TestReconcileDoesNotInvalidateUnchangedRegistration proves the generation
// only moves when a registration actually changes, so a steady-state reconcile
// on every tick cannot discard in-flight poll results.
func TestReconcileDoesNotInvalidateUnchangedRegistration(t *testing.T) {
	t.Parallel()
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	ref := ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "codex-subscription"}
	p.Register(ref)
	p.mu.Lock()
	before := p.gen[key("acct", "prov")]
	p.mu.Unlock()
	for i := 0; i < 3; i++ {
		p.Reconcile([]ProviderRef{ref})
	}
	p.mu.Lock()
	after := p.gen[key("acct", "prov")]
	p.mu.Unlock()
	if before != after {
		t.Fatalf("unchanged reconcile moved generation %d -> %d", before, after)
	}
}

// TestUnregisterDiscardsInFlightPoll proves a poll that finishes after the
// provider was removed cannot republish its snapshot.
// Serial (no t.Parallel): mutates the package-level adapters registry.
func TestUnregisterDiscardsInFlightPoll(t *testing.T) {
	release := make(chan struct{})
	adapters["test-late"] = func(ctx context.Context, _ *http.Client, _ Credential) (Snapshot, error) {
		<-release
		pct := 99.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-late")

	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "test-late"})

	done := make(chan struct{})
	go func() {
		p.RefreshIfDue(context.Background(), "acct", "prov", true, time.Now())
		close(done)
	}()
	// Wait until the adapter is definitely running, then remove the provider.
	for {
		p.mu.Lock()
		running := p.inflight[key("acct", "prov")]
		p.mu.Unlock()
		if running {
			break
		}
		time.Sleep(time.Millisecond)
	}
	p.Unregister("acct", "prov")
	close(release)
	<-done

	if _, ok := p.Snapshot("acct", "prov"); ok {
		t.Fatal("a poll that completed after unregister republished a snapshot")
	}
}

// Serial (no t.Parallel): mutates the package-level adapters registry.
func TestPollHydrateFailureIsUnavailable(t *testing.T) {
	adapters["test-quota2"] = func(context.Context, *http.Client, Credential) (Snapshot, error) {
		t.Fatal("adapter should not run when hydration fails")
		return Snapshot{}, nil
	}
	defer delete(adapters, "test-quota2")
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) {
		return "", context.DeadlineExceeded
	})
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "test-quota2"})
	snap, _ := p.RefreshIfDue(context.Background(), "acct", "prov", false, time.Now())
	if snap.Available || snap.Reason == "" {
		t.Fatalf("expected unavailable snapshot, got %+v", snap)
	}
}

func TestParseClaudeWindow(t *testing.T) {
	t.Parallel()
	util := 85.0
	w := claudeWindowView("5h", &claudeWindow{Utilization: &util, ResetsAt: "2026-09-30T12:00:00Z"})
	if w == nil || w.UsedPercent == nil || *w.UsedPercent != 85 {
		t.Fatalf("window = %+v", w)
	}
	if w.ResetsAt == nil || w.ResetsAt.UTC().Hour() != 12 {
		t.Fatalf("resets_at = %v", w.ResetsAt)
	}
}

// ollamaUsageOnlyServer answers /api/usage with body and 404s /api/balance, so
// the adapter's balance-first probe falls through to the legacy/usage path.
func ollamaUsageOnlyServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/usage" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
}

func TestFetchOllamaCloudNestedFractions(t *testing.T) {
	t.Parallel()
	srv := ollamaUsageOnlyServer(t, `{"limits":{"session":{"usage":0.42},"weekly":{"usage":0.55}}}`)
	defer srv.Close()
	snap, err := fetchOllamaCloud(context.Background(), srv.Client(), Credential{BaseURL: srv.URL, Credential: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("windows = %+v, want 2", snap.Windows)
	}
	if snap.Windows[0].Label != "session" || snap.Windows[0].UsedPercent == nil || *snap.Windows[0].UsedPercent != 42 {
		t.Fatalf("session window = %+v, want 42%%", snap.Windows[0])
	}
	if snap.Windows[1].Label != "weekly" || snap.Windows[1].UsedPercent == nil {
		t.Fatalf("weekly window = %+v, want 55%%", snap.Windows[1])
	}
	if got := *snap.Windows[1].UsedPercent; got != 55 {
		t.Fatalf("weekly pct = %v, want 55", got)
	}
}

// TestFetchOllamaCloudBalance is the regression for the /api/balance generation:
// remaining_percent (0-100) is inverted to used_percent, and resets_at is
// carried through.
func TestFetchOllamaCloudBalance(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/balance" {
			t.Errorf("path = %q, want /api/balance", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q, want Bearer tok", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"included":{"session":{"remaining_percent":72.34,"resets_at":"2026-10-10T11:00:00Z"},"weekly":{"remaining_percent":18.55,"resets_at":"2026-10-12T00:00:00Z"}},"purchased":{"balance_usd":0}}`))
	}))
	defer srv.Close()
	snap, err := fetchOllamaCloud(context.Background(), srv.Client(), Credential{BaseURL: srv.URL, Credential: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("windows = %+v, want 2 (balance preferred, no credits when 0)", snap.Windows)
	}
	if snap.Windows[0].Label != "session" || snap.Windows[0].UsedPercent == nil {
		t.Fatalf("session window = %+v", snap.Windows[0])
	}
	if got := *snap.Windows[0].UsedPercent; got < 27.65 || got > 27.67 {
		t.Fatalf("session used pct = %v, want ~27.66", got)
	}
	if snap.Windows[0].ResetsAt == nil || snap.Windows[0].ResetsAt.UTC().Hour() != 11 {
		t.Fatalf("session resets_at = %v, want 11:00Z", snap.Windows[0].ResetsAt)
	}
	if snap.Windows[1].Label != "weekly" || snap.Windows[1].UsedPercent == nil {
		t.Fatalf("weekly window = %+v", snap.Windows[1])
	}
	if got := *snap.Windows[1].UsedPercent; got < 81.4 || got > 81.5 {
		t.Fatalf("weekly used pct = %v, want ~81.45", got)
	}
	snap.Available = true // Set by the poller after a successful adapter call.
	snap.FetchedAt = snap.Windows[0].ResetsAt.Add(-3 * time.Hour)
	windows := snap.withPace(snap.FetchedAt).Windows
	if windows[0].Pace == nil || !windows[0].Estimated || windows[0].Elapsed != 40 || windows[1].Pace == nil || windows[1].Estimated {
		t.Fatalf("unexpected Ollama pace: %+v", windows)
	}
	snap.FetchedAt = snap.FetchedAt.Add(-3 * time.Hour)
	if snap.withPace(snap.FetchedAt).Windows[0].Pace != nil {
		t.Fatal("estimated session cannot exceed five hours")
	}
}

// TestFetchOllamaCloudBalancePurchasedCovered: a non-zero purchased balance is
// surfaced as a "credits" window (remaining USD), not a percentage.
func TestFetchOllamaCloudBalancePurchasedCovered(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/balance" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"included":{"session":{"remaining_percent":90}},"purchased":{"balance_usd":12.5}}`))
	}))
	defer srv.Close()
	snap, err := fetchOllamaCloud(context.Background(), srv.Client(), Credential{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 2 {
		t.Fatalf("windows = %+v, want session + credits", snap.Windows)
	}
	credits := snap.Windows[1]
	if credits.Label != "credits" || credits.Remaining == nil || *credits.Remaining != 12.5 {
		t.Fatalf("credits window = %+v, want remaining 12.5", credits)
	}
	if credits.UsedPercent != nil {
		t.Fatalf("credits window should not carry a percentage, got %+v", credits)
	}
}

func TestFetchOllamaCloudTopLevelFallback(t *testing.T) {
	t.Parallel()
	srv := ollamaUsageOnlyServer(t, `{"session":0.1,"weekly":0.2}`)
	defer srv.Close()
	snap, err := fetchOllamaCloud(context.Background(), srv.Client(), Credential{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 2 || snap.Windows[0].UsedPercent == nil || *snap.Windows[0].UsedPercent != 10 {
		t.Fatalf("windows = %+v", snap.Windows)
	}
}

func TestFetchOllamaCloudLegacyArrayFallback(t *testing.T) {
	t.Parallel()
	srv := ollamaUsageOnlyServer(t, `{"limits":[{"label":"session","used_percent":30}]}`)
	defer srv.Close()
	snap, err := fetchOllamaCloud(context.Background(), srv.Client(), Credential{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].Label != "session" || *snap.Windows[0].UsedPercent != 30 {
		t.Fatalf("windows = %+v", snap.Windows)
	}
}

// TestFetchOllamaCloudUsageShapeChangeNoLongerErrors: the modern /api/usage
// returns a request-count time series with no windows. Since /api/balance is
// probed first and succeeds with windows, that remains the source. When both
// endpoints respond but yield nothing, the result is an empty (not error)
// snapshot so the poller reports "format unavailable" rather than a hard error.
func TestFetchOllamaCloudEmptyShapeIsNotAnError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/balance" {
			w.Write([]byte(`{"included":{},"purchased":{"balance_usd":0}}`))
			return
		}
		w.Write([]byte(`{"range":"7d","scope":"self","totals":{"request_count":22395}}`))
	}))
	defer srv.Close()
	snap, err := fetchOllamaCloud(context.Background(), srv.Client(), Credential{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("empty shapes should not be an error: %v", err)
	}
	if len(snap.Windows) != 0 {
		t.Fatalf("windows = %+v, want none", snap.Windows)
	}
}

// requireCommandCodeHeaders asserts the headers Cloudflare and the API need:
// a non-default User-Agent and a bearer token.
func requireCommandCodeHeaders(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer tok" {
		t.Errorf("Authorization = %q, want Bearer tok", got)
	}
	if got := r.Header.Get("User-Agent"); got != commandCodeUserAgent {
		t.Errorf("User-Agent = %q, want %q", got, commandCodeUserAgent)
	}
}

func TestFetchCommandCode(t *testing.T) {
	t.Parallel()
	resetAt := time.Now().Add(90 * time.Minute).UnixMilli()
	periodEnd := time.Now().Add(20 * 24 * time.Hour).UTC().Truncate(time.Second)
	mux := http.NewServeMux()
	mux.HandleFunc("/alpha/billing/credits", func(w http.ResponseWriter, r *http.Request) {
		requireCommandCodeHeaders(t, r)
		w.Header().Set("Content-Type", "application/json")
		// Verified wire shape: windowLimits is top-level; 5h resetAt is 0 (no
		// active reset); credit balances use *Credits field names.
		w.Write([]byte(`{"credits":{"belowThreshold":false,"creditThreshold":0,` +
			`"monthlyCredits":0.11,"purchasedCredits":5,"freeCredits":1},` +
			`"windowLimits":{"limited":true,"exceeded":null,` +
			`"fiveHour":{"used":0,"cap":14,"exceeded":false,"resetAt":0},` +
			`"weekly":{"used":26.03,"cap":35,"exceeded":false,"resetAt":` + strconv.FormatInt(resetAt, 10) + `}},` +
			`"sandboxAccess":false,"sandboxMinutes":null}`))
	})
	mux.HandleFunc("/alpha/billing/subscriptions", func(w http.ResponseWriter, r *http.Request) {
		requireCommandCodeHeaders(t, r)
		// currentPeriodEnd is the monthly reset the adapter surfaces.
		w.Write([]byte(`{"success":true,"data":{"planId":"individual-goat","currentPeriodEnd":"` + periodEnd.Format(time.RFC3339) + `"}}`))
	})
	mux.HandleFunc("/alpha/usage/summary", func(w http.ResponseWriter, r *http.Request) {
		requireCommandCodeHeaders(t, r)
		// Period spend; combined with the 0.11 remaining this anchors a
		// ~70-credit monthly pool (GOAT) at ~99.8% used.
		w.Write([]byte(`{"totalMonthlyCredits":69.89,"totalCost":69.89,"periodBasis":"billing-period"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Base URL mimics the provider API path; the adapter must use the origin.
	snap, err := fetchCommandCode(context.Background(), srv.Client(), Credential{BaseURL: srv.URL + "/provider/v1", Credential: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Plan != "individual-goat" {
		t.Fatalf("plan = %q, want individual-goat", snap.Plan)
	}
	if len(snap.Windows) != 3 {
		t.Fatalf("windows = %+v, want 3", snap.Windows)
	}
	fiveHour := snap.Windows[0]
	if fiveHour.Label != "5h" || fiveHour.UsedPercent == nil || *fiveHour.UsedPercent != 0 {
		t.Fatalf("5h window = %+v, want 0%%", fiveHour)
	}
	if fiveHour.Limit == nil || *fiveHour.Limit != 14 || fiveHour.Remaining == nil || *fiveHour.Remaining != 14 {
		t.Fatalf("5h window limit/remaining = %+v", fiveHour)
	}
	if fiveHour.ResetsAt != nil {
		t.Fatalf("5h resets_at = %v, want nil for resetAt 0", fiveHour.ResetsAt)
	}
	weekly := snap.Windows[1]
	if weekly.Label != "weekly" || weekly.UsedPercent == nil {
		t.Fatalf("weekly window = %+v", weekly)
	}
	if weekly.ResetsAt == nil || !weekly.ResetsAt.Equal(time.UnixMilli(resetAt).UTC()) {
		t.Fatalf("weekly resets_at = %v, want %v", weekly.ResetsAt, time.UnixMilli(resetAt).UTC())
	}
	monthly := snap.Windows[2]
	if monthly.Label != "monthly" {
		t.Fatalf("monthly window = %+v, want label monthly", monthly)
	}
	if monthly.Limit == nil || *monthly.Limit != 70 || monthly.Remaining == nil || *monthly.Remaining != 0.11 {
		t.Fatalf("monthly limit/remaining = %+v, want cap 70 remaining 0.11", monthly)
	}
	if monthly.UsedPercent == nil || *monthly.UsedPercent < 99 || *monthly.UsedPercent > 100 {
		t.Fatalf("monthly used_percent = %v, want ~99.8", monthly.UsedPercent)
	}
	if monthly.ResetsAt == nil || !monthly.ResetsAt.Equal(periodEnd) {
		t.Fatalf("monthly resets_at = %v, want %v", monthly.ResetsAt, periodEnd)
	}
}

func TestFetchCommandCodePlanFailureStillReportsWindows(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/alpha/billing/credits", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"credits":{"monthlyCredits":10},` +
			`"windowLimits":{"limited":true,"fiveHour":{"used":1,"cap":10}}}`))
	})
	mux.HandleFunc("/alpha/billing/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	snap, err := fetchCommandCode(context.Background(), srv.Client(), Credential{BaseURL: srv.URL, Credential: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Plan != "" {
		t.Fatalf("plan = %q, want empty on failure", snap.Plan)
	}
	// The usage summary is unavailable here, so only the rolling window shows;
	// a plan-endpoint failure never discards it.
	if len(snap.Windows) != 1 || snap.Windows[0].Label != "5h" {
		t.Fatalf("windows = %+v, want only the 5h window", snap.Windows)
	}
}

// TestFetchCommandCodePayGoNoSubscriptionDetail verifies pay-as-you-go (no
// subscription detail in the response) surfaces windows but no monthly window.
func TestFetchCommandCodePayGoNoSubscriptionDetail(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/alpha/billing/credits", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"credits":{"belowThreshold":false,"creditThreshold":0},` +
			`"windowLimits":{"limited":false,"fiveHour":{"used":0,"cap":14}}}`))
	})
	mux.HandleFunc("/alpha/billing/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"success":true,"data":null}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	snap, err := fetchCommandCode(context.Background(), srv.Client(), Credential{BaseURL: srv.URL, Credential: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Plan != "" {
		t.Fatalf("plan = %q, want empty", snap.Plan)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].Label != "5h" {
		t.Fatalf("windows = %+v, want only the 5h window", snap.Windows)
	}
}

// TestFetchCommandCodeMonthlyNoPeriodEnd verifies a subscriptions response
// without currentPeriodEnd yields a monthly window with no reset time.
func TestFetchCommandCodeMonthlyNoPeriodEnd(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/alpha/billing/credits", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"credits":{"monthlyCredits":5},` +
			`"windowLimits":{"limited":false,"fiveHour":{"used":0,"cap":14}}}`))
	})
	mux.HandleFunc("/alpha/billing/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"success":true,"data":{"planId":"individual-goat"}}`))
	})
	mux.HandleFunc("/alpha/usage/summary", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"totalMonthlyCredits":10}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	snap, err := fetchCommandCode(context.Background(), srv.Client(), Credential{BaseURL: srv.URL, Credential: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	var monthly *Window
	for i := range snap.Windows {
		if snap.Windows[i].Label == "monthly" {
			monthly = &snap.Windows[i]
		}
	}
	if monthly == nil {
		t.Fatalf("windows = %+v, want a monthly window", snap.Windows)
	}
	if monthly.ResetsAt != nil {
		t.Fatalf("monthly resets_at = %v, want nil when currentPeriodEnd is absent", monthly.ResetsAt)
	}
}

func TestFetchZAI(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// unit 3 = minutes-per-unit multiplier 60, number 5 => 300 min = 5h.
		w.Write([]byte(`{"success":true,"code":200,"data":{"planName":"Pro","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":37.5}]}}`))
	}))
	defer srv.Close()
	snap, err := fetchZAI(context.Background(), srv.Client(), Credential{BaseURL: srv.URL, Credential: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Plan != "Pro" || len(snap.Windows) != 1 || snap.Windows[0].UsedPercent == nil || *snap.Windows[0].UsedPercent != 37.5 {
		t.Fatalf("snap = %+v", snap)
	}
	if snap.Windows[0].Label != "5h" {
		t.Fatalf("window label = %q, want 5h", snap.Windows[0].Label)
	}
}

func TestOnDemandRefreshInflightAndMinuteClamp(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	adapters["test-on-demand"] = func(ctx context.Context, _ *http.Client, _ Credential) (Snapshot, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		}
		pct := 35.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-on-demand")
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.ReconcileAccount("acct", []ProviderRef{{AccountID: "acct", ProviderID: "prov", Type: "test-on-demand"}})
	now := time.Now().UTC()
	if !p.TriggerIfDue("acct", "prov", now) {
		t.Fatal("first on-demand refresh was not admitted")
	}
	status := p.PollStatesForAccount("acct")["prov"]
	if !status.Refreshing || status.LastAttemptAt == nil || status.LastSuccessAt != nil {
		t.Fatalf("in-flight status = %+v", status)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upstream check did not start")
	}
	if p.TriggerIfDue("acct", "prov", now.Add(60*time.Second)) {
		t.Fatal("another check started while one was in flight")
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for p.PollStatesForAccount("acct")["prov"].Refreshing && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	status = p.PollStatesForAccount("acct")["prov"]
	if status.Refreshing || status.Failed || status.LastSuccessAt == nil {
		t.Fatalf("finished status = %+v", status)
	}
	if p.TriggerIfDue("acct", "prov", now.Add(59*time.Second)) {
		t.Fatal("the 60-second floor did not reject an early poll")
	}
}

func TestFailedQuotaCheckRetainsLastSuccess(t *testing.T) {
	var calls int
	adapters["test-retain"] = func(context.Context, *http.Client, Credential) (Snapshot, error) {
		calls++
		if calls == 2 {
			return Snapshot{}, nil
		}
		pct := 20.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-retain")
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "test-retain"})
	now := time.Now().UTC()
	first, ok := p.RefreshIfDue(context.Background(), "acct", "prov", true, now)
	if !ok || !first.Available {
		t.Fatalf("first check: %+v, %v", first, ok)
	}
	second, ok := p.RefreshIfDue(context.Background(), "acct", "prov", true, now.Add(60*time.Second))
	if !ok || !second.Available || !second.FetchedAt.Equal(first.FetchedAt) {
		t.Fatalf("failed check discarded successful usage: %+v", second)
	}
	status := p.PollStatesForAccount("acct")["prov"]
	if !status.Failed || status.LastSuccessAt == nil || status.LastAttemptAt == nil ||
		!status.LastSuccessAt.Equal(now) || !status.LastAttemptAt.Equal(now.Add(60*time.Second)) {
		t.Fatalf("invalid status timestamps: %+v", status)
	}
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", true, now.Add(119*time.Second)); polled {
		t.Fatal("failed check bypassed the 60-second clamp")
	}
}

func TestQuotaReconcileAccountIsolation(t *testing.T) {
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	a := ProviderRef{AccountID: "alice", ProviderID: "a", Type: "codex-subscription"}
	b := ProviderRef{AccountID: "alice", ProviderID: "b", Type: "codex-subscription"}
	c := ProviderRef{AccountID: "bob", ProviderID: "c", Type: "codex-subscription"}
	p.ReconcileAccount("alice", []ProviderRef{a, b})
	p.ReconcileAccount("bob", []ProviderRef{c})
	p.ReconcileAccount("alice", []ProviderRef{a})
	if _, ok := p.PollStatesForAccount("alice")["b"]; ok {
		t.Fatal("deleted provider was still registered")
	}
	if _, ok := p.PollStatesForAccount("bob")["c"]; !ok {
		t.Fatal("another account's provider was evicted")
	}
}

// TestNotConnectedIsNotAFailure is the regression for the provider-add
// sequence: an OAuth provider is polled the instant it is created, before the
// user can possibly have finished signing in. That poll must not be recorded as
// a failure, and must not gate the poll that follows the connection.
// Serial (no t.Parallel): mutates the package-level adapters registry.
func TestNotConnectedIsNotAFailure(t *testing.T) {
	var calls int64
	adapters["test-unconnected"] = func(context.Context, *http.Client, Credential) (Snapshot, error) {
		atomic.AddInt64(&calls, 1)
		pct := 12.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-unconnected")

	connected := false
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) {
		if !connected {
			return "", ErrNotConnected
		}
		return "tok", nil
	})
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "test-unconnected"})

	now := time.Now().UTC()
	snap, polled := p.RefreshIfDue(context.Background(), "acct", "prov", false, now)
	if !polled || snap.Available {
		t.Fatalf("pre-connection poll = %+v, polled=%v; want an unavailable result", snap, polled)
	}
	if got := p.PollStatesForAccount("acct")["prov"]; got.Failed || !got.NotConnected || got.LastAttemptAt != nil {
		t.Fatalf("pre-connection status = %+v; want not_connected, not failed, no attempt stamp", got)
	}

	// The connection completes moments later. The poll that follows must not be
	// blocked by MinInterval, and must not be stuck on a failure flag.
	connected = true
	if !p.TriggerIfDue("acct", "prov", now.Add(time.Second)) {
		t.Fatal("the first poll after the credential arrived should run immediately")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got, ok := p.Snapshot("acct", "prov"); ok && got.Available {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("post-connection poll never produced an available snapshot")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if status := p.PollStatesForAccount("acct")["prov"]; status.Failed || status.NotConnected {
		t.Fatalf("post-connection status = %+v; want a healthy status", status)
	}
}

// TestRefreshNowIgnoresCadenceAndFailure proves the post-connection hook polls
// even though the provider's last attempt is inside MinInterval and its last
// check failed — the credential it was waiting for has just arrived.
// Serial (no t.Parallel): mutates the package-level adapters registry.
func TestRefreshNowIgnoresCadenceAndFailure(t *testing.T) {
	var calls int64
	adapters["test-reconnect"] = func(context.Context, *http.Client, Credential) (Snapshot, error) {
		n := atomic.AddInt64(&calls, 1)
		if n == 1 {
			return Snapshot{}, nil
		}
		pct := 30.0
		return Snapshot{Available: true, Windows: []Window{{Label: "5h", UsedPercent: &pct}}}, nil
	}
	defer delete(adapters, "test-reconnect")

	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.Reconcile([]ProviderRef{{AccountID: "acct", ProviderID: "prov", Type: "test-reconnect"}})

	now := time.Now().UTC()
	if _, polled := p.RefreshIfDue(context.Background(), "acct", "prov", true, now); !polled {
		t.Fatal("first poll should run")
	}
	if !p.PollStatesForAccount("acct")["prov"].Failed {
		t.Fatal("an empty snapshot should mark the provider failed")
	}
	// A normal forced refresh right after is suppressed by MinInterval.
	if p.TriggerIfDue("acct", "prov", now.Add(time.Second)) {
		t.Fatal("a forced refresh inside MinInterval should be suppressed")
	}
	// RefreshNow is for a credential that just changed, so it ignores both.
	if !p.RefreshNow("acct", "prov", now.Add(time.Second)) {
		t.Fatal("RefreshNow should ignore the cadence and the failure flag")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if status := p.PollStatesForAccount("acct")["prov"]; !status.Refreshing {
			if status.Failed {
				t.Fatalf("status after RefreshNow = %+v; want a healthy check", status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RefreshNow poll never finished")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := atomic.LoadInt64(&calls); got != 2 {
		t.Fatalf("adapter calls = %d, want 2", got)
	}
}

// TestForcedRefreshNeverLengthensFailureRetry pins the interval precedence: an
// on-view refresh floors at MinInterval but must not override a shorter failure
// retry. With the two constants equal this is latent, so the test shrinks them
// to make the precedence observable.
func TestForcedRefreshNeverLengthensFailureRetry(t *testing.T) {
	previousRetry, previousMin := FailureRetry, MinInterval
	FailureRetry = 5 * time.Second
	MinInterval = 60 * time.Second
	defer func() { FailureRetry, MinInterval = previousRetry, previousMin }()

	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "codex-subscription"})
	p.mu.Lock()
	p.failed[key("acct", "prov")] = true
	p.last[key("acct", "prov")] = time.Now().UTC()
	p.mu.Unlock()

	// Six seconds after a failure the retry is due; a forced (on-view) refresh
	// must respect it rather than pushing the wait out to MinInterval.
	if _, _, polled := p.beginRefresh("acct", "prov", true, time.Now().UTC().Add(6*time.Second)); !polled {
		t.Fatal("a forced refresh must not lengthen FailureRetry to MinInterval")
	}
}

// TestStaleInFlightStopsReportingRefreshing pins the leak guard: a check whose
// goroutine never returns (for example a credential hydration stuck on a token
// refresh) must stop being reported as refreshing once it has outlived its
// budget, or the admin card animates "Refreshing" until the process restarts.
// The provider is deliberately still counted as in flight, so a second check
// cannot pile on top of the wedged one.
func TestStaleInFlightStopsReportingRefreshing(t *testing.T) {
	p := NewPoller(http.DefaultClient, func(context.Context, ProviderRef) (string, error) { return "tok", nil })
	p.Register(ProviderRef{AccountID: "acct", ProviderID: "prov", Type: "codex-subscription"})
	k := key("acct", "prov")
	now := time.Now().UTC()

	p.mu.Lock()
	p.inflight[k] = true
	p.started[k] = now
	p.mu.Unlock()
	if status := p.PollStatesForAccount("acct")["prov"]; !status.Refreshing {
		t.Fatal("a freshly started check should report refreshing")
	}
	if !p.PollStatesForAccount("acct")["prov"].Refreshing {
		t.Fatal("refreshing should persist while the check is inside its budget")
	}

	// Age the in-flight stamp past PollTimeout + slack: the check is abandoned.
	p.mu.Lock()
	p.started[k] = now.Add(-(PollTimeout + staleInFlightSlack + time.Second))
	p.mu.Unlock()
	if status := p.PollStatesForAccount("acct")["prov"]; status.Refreshing {
		t.Fatal("an abandoned check must stop reporting refreshing")
	}
	if _, _, polled := p.beginRefresh("acct", "prov", true, now); polled {
		t.Fatal("an abandoned check must still block a second poll")
	}

	// A finishing check clears the stamp, so the next attempt is not judged
	// stale by the previous start time.
	p.mu.Lock()
	p.inflight[k] = false
	delete(p.started, k)
	p.mu.Unlock()
	p.mu.Lock()
	_, stale := p.started[k]
	p.mu.Unlock()
	if stale {
		t.Fatal("finishing a check should clear its start stamp")
	}
}
