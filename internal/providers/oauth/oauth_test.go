package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tiller-router/tiller-router/internal/database"
	"github.com/tiller-router/tiller-router/internal/database/dbtest"
	"github.com/tiller-router/tiller-router/internal/store"
)

func newTestStore(t *testing.T, db *database.DB) *store.Scope {
	t.Helper()
	return store.New(db.SQL).For(database.LocalAccountID)
}

func testToken(t *testing.T, st *store.Scope, id string) TokenRecord {
	t.Helper()
	row, err := st.GetOAuthToken(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return TokenFromStore(row)
}

func TestNewPKCEAndParseCallback(t *testing.T) {
	t.Parallel()
	pkce, err := NewPKCE()
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(pkce.Verifier))
	if got := base64.RawURLEncoding.EncodeToString(hash[:]); got != pkce.Challenge {
		t.Fatalf("challenge = %q, want %q", pkce.Challenge, got)
	}
	callbackURL := (&url.URL{Scheme: "https", Host: "callback.invalid", RawQuery: url.Values{"code": {"authorization-code"}, "state": {pkce.State}}.Encode()}).String()
	callback, err := ParseCallback(callbackURL)
	if err != nil {
		t.Fatal(err)
	}
	if callback.Code != "authorization-code" || callback.State != pkce.State {
		t.Fatalf("callback = %+v", callback)
	}
	for _, invalid := range []string{"authorization-code", "https://callback.invalid/?state=" + pkce.State, "https://callback.invalid/?code=authorization-code"} {
		if _, err := ParseCallback(invalid); !errors.Is(err, ErrCallback) {
			t.Errorf("ParseCallback(%q) error = %v, want ErrCallback", invalid, err)
		}
	}
}

func TestFlowStoreOneActiveAndSingleUse(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)
	store := NewFlowStore(func() time.Time { return now })
	flow, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback"); !errors.Is(err, ErrFlowActive) {
		t.Fatalf("second Begin error = %v, want ErrFlowActive", err)
	}
	if _, err := store.Consume("acct-1", "provider-1", "wrong-state"); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("wrong state error = %v, want ErrFlowInvalid", err)
	}
	if _, err := store.Consume("acct-1", "provider-1", flow.PKCE.State); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("reused flow error = %v, want ErrFlowInvalid", err)
	}
	flow, err = store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(flowLifetime)
	if _, err := store.Consume("acct-1", "provider-1", flow.PKCE.State); !errors.Is(err, ErrFlowExpired) {
		t.Fatalf("expired flow error = %v, want ErrFlowExpired", err)
	}
}

func TestFlowStorePreservesRedirectURI(t *testing.T) {
	t.Parallel()
	store := NewFlowStore(nil)
	flow, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	consumed, err := store.Consume("acct-1", "provider-1", flow.PKCE.State)
	if err != nil {
		t.Fatal(err)
	}
	if consumed.RedirectURI != flow.RedirectURI {
		t.Fatalf("redirect URI = %q, want %q", consumed.RedirectURI, flow.RedirectURI)
	}
}

func TestFlowStoreTakeByStateSingleUseAndBinding(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)
	store := NewFlowStore(func() time.Time { return now })
	flow, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	taken, err := store.TakeByState(flow.PKCE.State)
	if err != nil {
		t.Fatal(err)
	}
	if taken.AccountID != "acct-1" || taken.ProviderID != "provider-1" || taken.PKCE.Verifier != flow.PKCE.Verifier || taken.RedirectURI != flow.RedirectURI {
		t.Fatalf("taken = %+v, want account/provider/verifier/redirect from flow", taken)
	}
	// Single use: the state cannot be redeemed twice.
	if _, err := store.TakeByState(flow.PKCE.State); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("reused state error = %v, want ErrFlowInvalid", err)
	}
	// The provider entry is gone too, so a fresh Begin succeeds.
	if _, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback"); err != nil {
		t.Fatalf("Begin after TakeByState error = %v, want success", err)
	}
	if _, err := store.TakeByState(""); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("empty state error = %v, want ErrFlowInvalid", err)
	}
}

func TestFlowStoreTakeByStateExpiryAndCancel(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)
	store := NewFlowStore(func() time.Time { return now })
	expired, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(flowLifetime)
	if _, err := store.TakeByState(expired.PKCE.State); !errors.Is(err, ErrFlowExpired) {
		t.Fatalf("expired state error = %v, want ErrFlowExpired", err)
	}
	// Cancel must clear the state index as well as the provider entry.
	flow, err := store.Begin("acct-2", "provider-2", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	store.Cancel("acct-2", "provider-2")
	if _, err := store.TakeByState(flow.PKCE.State); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("cancelled state error = %v, want ErrFlowInvalid", err)
	}
}

func TestFlowStoreReplacementClearsSupersededState(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)
	store := NewFlowStore(func() time.Time { return now })
	first, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(flowLifetime)
	second, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.TakeByState(first.PKCE.State); !errors.Is(err, ErrFlowInvalid) {
		t.Fatalf("superseded state error = %v, want ErrFlowInvalid", err)
	}
	if _, err := store.TakeByState(second.PKCE.State); err != nil {
		t.Fatalf("current state error = %v, want success", err)
	}
}

func TestPersistentFlowStoreRebuildsStateIndex(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "flows.json")
	store := NewPersistentFlowStore(nil, path)
	flow, err := store.Begin("acct-1", "provider-1", "https://tiller.example.com/auth/callback")
	if err != nil {
		t.Fatal(err)
	}
	reloaded := NewPersistentFlowStore(nil, path)
	taken, err := reloaded.TakeByState(flow.PKCE.State)
	if err != nil {
		t.Fatal(err)
	}
	if taken.AccountID != "acct-1" || taken.ProviderID != "provider-1" {
		t.Fatalf("reloaded flow = %+v", taken)
	}
}

func TestMergeTokenPreservesOmittedRefreshToken(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)
	old := TokenRecord{ProviderID: "provider-1", AccessToken: "old-access", RefreshToken: "durable-refresh", TokenType: "Bearer", AuthState: AuthReconnectRequired, CreatedAt: now.Add(-time.Hour)}
	merged, err := MergeToken(old, TokenResponse{AccessToken: "new-access", ExpiresIn: 3600, AccountEmail: "user@example.test"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if merged.AccessToken != "new-access" || merged.RefreshToken != "durable-refresh" || merged.AuthState != AuthConnected {
		t.Fatalf("merged token = %+v", merged)
	}
	if merged.ExpiresAt == nil || !merged.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("expires_at = %v", merged.ExpiresAt)
	}
}

func TestPollDeviceCode(t *testing.T) {
	t.Parallel()
	var polls atomic.Int32
	token, err := PollDeviceCode(context.Background(), time.Now().Add(time.Second), time.Millisecond, func(context.Context) DevicePollResult {
		if polls.Add(1) == 1 {
			return DevicePollResult{Status: DevicePending}
		}
		return DevicePollResult{Status: DeviceSuccess, Token: TokenResponse{AccessToken: "access"}}
	})
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken != "access" || polls.Load() != 2 {
		t.Fatalf("token=%+v polls=%d", token, polls.Load())
	}
	if _, err := PollDeviceCode(context.Background(), time.Now().Add(time.Second), time.Millisecond, func(context.Context) DevicePollResult { return DevicePollResult{Status: DeviceDenied} }); !errors.Is(err, ErrDeviceDenied) {
		t.Fatalf("denied error = %v", err)
	}
}

func TestForceRefreshTransitionsAuthStateOnFailure(t *testing.T) {
	t.Parallel()
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','codex-subscription','https://provider.invalid',1,'["responses"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expired := time.Now().Add(-time.Minute)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "refresh", TokenType: "Bearer", ExpiresAt: &expired, AuthState: AuthConnected, CreatedAt: time.Now(), UpdatedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(store.New(db.SQL), time.Minute, nil)

	refreshReconnect := func(context.Context, TokenRecord) (TokenResponse, error) {
		return TokenResponse{}, ErrReconnectRequired
	}
	_, err = manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", refreshReconnect, nil)
	if !errors.Is(err, ErrReconnectRequired) {
		t.Fatalf("RefreshRejected error = %v, want ErrReconnectRequired", err)
	}
	record := testToken(t, st, "provider-1")
	if record.AuthState != AuthReconnectRequired {
		t.Fatalf("auth_state = %q, want reconnect_required", record.AuthState)
	}

	refreshUnavailable := func(context.Context, TokenRecord) (TokenResponse, error) {
		return TokenResponse{}, ErrAuthUnavailable
	}
	_, err = manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", refreshUnavailable, nil)
	if !errors.Is(err, ErrAuthUnavailable) {
		t.Fatalf("RefreshRejected error = %v, want ErrAuthUnavailable", err)
	}
	record = testToken(t, st, "provider-1")
	if record.AuthState != AuthUnavailable {
		t.Fatalf("auth_state = %q, want unavailable", record.AuthState)
	}

	refreshTransient := func(context.Context, TokenRecord) (TokenResponse, error) {
		return TokenResponse{}, errors.New("network blip")
	}
	_, err = manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", refreshTransient, nil)
	if err == nil {
		t.Fatal("RefreshRejected expected error, got nil")
	}
	record = testToken(t, st, "provider-1")
	if record.AuthState != AuthUnavailable {
		t.Fatalf("auth_state = %q, want unavailable (transient)", record.AuthState)
	}

	refreshOK := func(context.Context, TokenRecord) (TokenResponse, error) {
		return TokenResponse{AccessToken: "new", RefreshToken: "rotated", ExpiresIn: 3600}, nil
	}
	_, err = manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", refreshOK, nil)
	if err != nil {
		t.Fatalf("RefreshRejected success error = %v", err)
	}
	record = testToken(t, st, "provider-1")
	if record.AuthState != AuthConnected {
		t.Fatalf("auth_state = %q, want connected", record.AuthState)
	}
	if record.AccessToken != "new" {
		t.Fatalf("access_token = %q, want new", record.AccessToken)
	}
	record, err = manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", func(context.Context, TokenRecord) (TokenResponse, error) {
		t.Fatal("late rejection of the old token should reuse the saved rotation")
		return TokenResponse{}, nil
	}, func(record TokenRecord) bool { return record.AccessToken == "old" })
	if err != nil || record.AccessToken != "new" {
		t.Fatalf("rejection recovery failed: %v", err)
	}
}

// TestRefreshManagerDeduplicatesConcurrentRefresh asserts the refresh
// single-flight guard collapses concurrent callers into one refresh.
//
// Current() reads the token, then calls refresh(), which joins-or-creates the
// in-flight call. A caller descheduled between that read and the join can
// arrive after the flight already completed and deleted itself, carrying a
// stale view of the token. refresh() therefore re-checks freshness under the
// flight and returns the stored token instead of issuing a second upstream
// call, which is what keeps this test stable under CPU contention.
func TestRefreshManagerDeduplicatesConcurrentRefresh(t *testing.T) {
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','codex-subscription','https://provider.invalid',1,'["responses"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expired := time.Now().Add(-time.Minute)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "refresh", TokenType: "Bearer", ExpiresAt: &expired, AuthState: AuthConnected, CreatedAt: time.Now(), UpdatedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(store.New(db.SQL), time.Minute, nil)
	var calls atomic.Int32
	refresh := func(context.Context, TokenRecord) (TokenResponse, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return TokenResponse{AccessToken: "new", RefreshToken: "rotated", ExpiresIn: 3600}, nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			record, err := manager.Current(context.Background(), database.LocalAccountID, "provider-1", refresh)
			if err != nil {
				errs <- err
			} else if record.AccessToken != "new" {
				errs <- errors.New("caller received stale access token")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("refresh calls = %d, want 1", calls.Load())
	}
	record := testToken(t, st, "provider-1")
	if record.RefreshToken != "rotated" {
		t.Fatalf("stored refresh token = %q", record.RefreshToken)
	}
}

// TestRefreshManagerSkipsRefreshWhenFlightAlreadyCompleted pins the freshness
// re-check in Manager.refresh: a caller that read the token before a concurrent
// refresh landed, and only joins-or-starts afterwards, must return the stored
// credentials rather than issuing a second upstream refresh. This is the
// check-then-act window that TestRefreshManagerDeduplicatesConcurrentRefresh
// observes intermittently under CPU contention, reproduced deterministically.
func TestRefreshManagerSkipsRefreshWhenFlightAlreadyCompleted(t *testing.T) {
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','codex-subscription','https://provider.invalid',1,'["responses"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expired := time.Now().Add(-time.Minute)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "refresh", TokenType: "Bearer", ExpiresAt: &expired, AuthState: AuthConnected, CreatedAt: time.Now(), UpdatedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(store.New(db.SQL), time.Minute, nil)
	var calls atomic.Int32
	refresh := func(context.Context, TokenRecord) (TokenResponse, error) {
		calls.Add(1)
		return TokenResponse{AccessToken: "new", RefreshToken: "rotated", ExpiresIn: 3600}, nil
	}

	// Simulate the losing side of the race: Current() has already read the
	// expired token, and by the time it reaches refresh() an earlier flight has
	// completed and refreshed it.
	first, err := manager.Current(context.Background(), database.LocalAccountID, "provider-1", refresh)
	if err != nil {
		t.Fatalf("first Current: %v", err)
	}
	if first.AccessToken != "new" {
		t.Fatalf("first access token = %q", first.AccessToken)
	}
	second, err := manager.refresh(context.Background(), database.LocalAccountID, "provider-1", refresh, false, nil)
	if err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	if second.AccessToken != "new" {
		t.Fatalf("second access token = %q, want the already-refreshed one", second.AccessToken)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("refresh calls = %d, want 1", got)
	}
	// The flight must not be left behind: a later caller has to be able to
	// refresh once the token expires again.
	manager.mu.Lock()
	leftover := manager.calls[database.LocalAccountID+"\x00"+"provider-1"]
	manager.mu.Unlock()
	if leftover != nil {
		t.Fatal("a completed refresh should clear its call entry")
	}
}

// TestForceRefreshTransientOnContextCancellation verifies that a context
// cancellation during refresh does NOT transition auth_state — the failure
// must stay retryable.
func TestForceRefreshTransientOnContextCancellation(t *testing.T) {
	t.Parallel()
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','codex-subscription','https://provider.invalid',1,'["responses"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expired := time.Now().Add(-time.Minute)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "refresh", TokenType: "Bearer", ExpiresAt: &expired, AuthState: AuthConnected, CreatedAt: time.Now(), UpdatedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(store.New(db.SQL), time.Minute, nil)

	// Refresh that fails with context cancellation.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	refreshCanceled := func(context.Context, TokenRecord) (TokenResponse, error) {
		return TokenResponse{}, ctx.Err()
	}
	_, err = manager.RefreshRejected(ctx, database.LocalAccountID, "provider-1", refreshCanceled, nil)
	if err == nil {
		t.Fatal("expected error from canceled context")
	}
	record := testToken(t, st, "provider-1")
	// Auth state must remain connected — cancellation is transient.
	if record.AuthState != AuthConnected {
		t.Fatalf("auth_state = %q after cancellation, want connected", record.AuthState)
	}
}

func TestOAuthWritersRemainDisconnectedAcrossRaces(t *testing.T) {
	t.Parallel()
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','codex-subscription','https://provider.invalid',1,'["responses"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expired := time.Now().Add(-time.Minute)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "refresh", ExpiresAt: &expired, AuthState: AuthConnected})); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(store.New(db.SQL), time.Minute, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	refreshDone := make(chan error, 1)
	go func() {
		_, refreshErr := manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", func(context.Context, TokenRecord) (TokenResponse, error) {
			close(started)
			<-release
			return TokenResponse{AccessToken: "late", RefreshToken: "late-refresh", ExpiresIn: 3600}, nil
		}, nil)
		refreshDone <- refreshErr
	}()
	<-started
	generation, err := st.AdvanceOAuthGeneration(context.Background(), "provider-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteOAuthToken(context.Background(), "provider-1"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-refreshDone; !errors.Is(err, store.ErrOAuthGenerationChanged) {
		t.Fatalf("refresh error = %v, want generation changed", err)
	}
	if _, err := st.GetOAuthToken(context.Background(), "provider-1"); !errors.Is(err, store.ErrNoOAuthToken) {
		t.Fatalf("late refresh token error = %v, want no token", err)
	}
	late := TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "callback", RefreshToken: "callback-refresh", AuthState: AuthConnected})
	if err := st.PutOAuthTokenIfGeneration(context.Background(), late, generation-1); !errors.Is(err, store.ErrOAuthGenerationChanged) {
		t.Fatalf("callback write error = %v, want generation changed", err)
	}
	if err := st.PutOAuthTokenIfGeneration(context.Background(), late, generation-1); !errors.Is(err, store.ErrOAuthGenerationChanged) {
		t.Fatalf("device write error = %v, want generation changed", err)
	}
	if err := st.PutOAuthTokenIfGeneration(context.Background(), late, generation); err != nil {
		t.Fatalf("new connection error = %v", err)
	}
	if got := testToken(t, st, "provider-1"); got.AccessToken != "callback" {
		t.Fatalf("new connection access token = %q, want callback", got.AccessToken)
	}
}

// TestPersistableRefreshErrorStoresRotatedCredentials is the regression for the
// GitHub partial-success case: the provider rotated the durable token pair and
// then failed on a later derived step. The rotated credentials must be stored
// even though the refresh reports an error, because the old pair may already be
// invalidated.
func TestPersistableRefreshErrorStoresRotatedCredentials(t *testing.T) {
	t.Parallel()
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','github-copilot','https://provider.invalid',1,'["chat"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expired := time.Now().Add(-time.Minute)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "old-refresh", TokenType: "Bearer", ExpiresAt: &expired, AuthState: AuthConnected, CreatedAt: time.Now(), UpdatedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(store.New(db.SQL), time.Minute, nil)
	transient := errors.New("copilot endpoint unavailable")
	refresh := func(context.Context, TokenRecord) (TokenResponse, error) {
		return TokenResponse{}, &PersistableRefreshError{
			Token: TokenResponse{AccessToken: "rotated-access", RefreshToken: "rotated-refresh", TokenType: "Bearer", ExpiresIn: 28800},
			Err:   transient,
		}
	}
	if _, err := manager.Current(context.Background(), database.LocalAccountID, "provider-1", refresh); !errors.Is(err, transient) {
		t.Fatalf("refresh error = %v, want the wrapped transient error", err)
	}
	// The rotated durable credentials must now be stored.
	record := testToken(t, st, "provider-1")
	if record.AccessToken != "rotated-access" || record.RefreshToken != "rotated-refresh" {
		t.Fatalf("rotated credentials not persisted: access=%q refresh=%q", record.AccessToken, record.RefreshToken)
	}
	// The refresh is still reported as failed and remains retryable, so auth
	// state must not have been marked permanently dead.
	if record.AuthState != AuthConnected {
		t.Fatalf("auth state = %q, want still connected", record.AuthState)
	}
}

// TestPersistableRefreshErrorRespectsDisconnect proves the rotated-token write
// cannot resurrect a connection that was deliberately disconnected while the
// refresh was in flight.
func TestPersistableRefreshErrorRespectsDisconnect(t *testing.T) {
	t.Parallel()
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','github-copilot','https://provider.invalid',1,'["chat"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expiresSoon := time.Now().Add(30 * time.Second)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "old-refresh", TokenType: "Bearer", ExpiresAt: &expiresSoon, AuthState: AuthConnected, CreatedAt: time.Now(), UpdatedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(store.New(db.SQL), time.Minute, nil)
	refresh := func(ctx context.Context, _ TokenRecord) (TokenResponse, error) {
		// Simulate the disconnect landing while the refresh is in flight.
		if _, err := st.AdvanceOAuthGeneration(ctx, "provider-1"); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteOAuthToken(ctx, "provider-1"); err != nil {
			t.Fatal(err)
		}
		return TokenResponse{}, &PersistableRefreshError{
			Token: TokenResponse{AccessToken: "rotated-access", RefreshToken: "rotated-refresh", ExpiresIn: 28800},
			Err:   errors.New("transient"),
		}
	}
	if _, err := manager.Current(context.Background(), database.LocalAccountID, "provider-1", refresh); err == nil {
		t.Fatal("expected the refresh to report its error")
	}
	if _, err := st.GetOAuthToken(context.Background(), "provider-1"); !errors.Is(err, store.ErrNoOAuthToken) {
		t.Fatalf("disconnected provider row was recreated: err=%v", err)
	}
}

// TestRefreshManagerAbandonsStuckCall pins the leak guard: a refresh whose
// goroutine never publishes a result must not pin every later caller (and, via
// the quota poller's credential hydration, the provider's in-flight state)
// forever. Once the entry is older than callWaitTimeout it is replaced. It also
// pins the write fence: a superseded refresh that returns late must not
// overwrite the replacement's credentials or auth state, whichever way it
// finished.
func TestRefreshManagerAbandonsStuckCall(t *testing.T) {
	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('oauth-provider','real','provider-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,enabled,protocols,created_at,updated_at) VALUES('provider-1','oauth-provider','codex-subscription','https://provider.invalid',1,'["responses"]',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, db)
	expired := time.Now().Add(-time.Minute)
	if err := st.PutOAuthToken(context.Background(), TokenToStore(TokenRecord{ProviderID: "provider-1", AccessToken: "old", RefreshToken: "refresh", TokenType: "Bearer", ExpiresAt: &expired, AuthState: AuthConnected, CreatedAt: time.Now(), UpdatedAt: time.Now()})); err != nil {
		t.Fatal(err)
	}
	k := database.LocalAccountID + "\x00" + "provider-1"
	replacement := func(context.Context, TokenRecord) (TokenResponse, error) {
		return TokenResponse{AccessToken: "new", RefreshToken: "rotated", ExpiresIn: 3600}, nil
	}
	t.Run("waiter timeout stays retryable", func(t *testing.T) {
		manager := NewManager(store.New(db.SQL), time.Minute, nil)
		manager.calls[k] = &refreshCall{done: make(chan struct{}), started: time.Now().Add(time.Second - callWaitTimeout)}
		_, err := manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", replacement, nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RefreshRejected returned %v, want deadline exceeded", err)
		}
		if state := testToken(t, st, "provider-1").AuthState; state != AuthConnected {
			t.Fatalf("auth state after waiter timeout = %s, want connected", state)
		}
	})

	oldResponse := TokenResponse{AccessToken: "stale", RefreshToken: "stale-rotation", ExpiresIn: 3600}
	for _, tc := range []struct {
		name     string
		response TokenResponse
		err      error
	}{
		{name: "success", response: oldResponse},
		{name: "partial rotation", err: &PersistableRefreshError{Token: oldResponse, Err: errors.New("network blip")}},
		{name: "terminal failure", err: ErrReconnectRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := NewManager(store.New(db.SQL), time.Minute, nil)
			started, release := make(chan struct{}), make(chan struct{})
			finished := make(chan error, 1)
			go func() {
				_, err := manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", func(context.Context, TokenRecord) (TokenResponse, error) {
					close(started)
					<-release
					return tc.response, tc.err
				}, nil)
				finished <- err
			}()
			defer func() {
				close(release)
				if err := <-finished; !errors.Is(err, errRefreshSuperseded) {
					t.Errorf("superseded refresh returned %v", err)
				}
				stored := testToken(t, st, "provider-1")
				if stored.AccessToken != "new" || stored.RefreshToken != "rotated" || stored.AuthState != AuthConnected {
					t.Error("replacement credentials or auth state were overwritten")
				}
			}()
			select {
			case <-started:
			case err := <-finished:
				finished <- err
				t.Fatalf("first refresh exited before entering the provider: %v", err)
			}
			manager.mu.Lock()
			manager.calls[k].started = time.Now().Add(-callWaitTimeout)
			manager.mu.Unlock()
			if _, err := manager.RefreshRejected(context.Background(), database.LocalAccountID, "provider-1", replacement, nil); err != nil {
				t.Fatalf("replacement refresh failed: %v", err)
			}
		})
	}
}
