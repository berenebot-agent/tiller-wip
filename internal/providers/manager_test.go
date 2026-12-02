package providers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tiller-router/tiller-router/internal/database"
	"github.com/tiller-router/tiller-router/internal/database/dbtest"
	"github.com/tiller-router/tiller-router/internal/providers/oauth"
	"github.com/tiller-router/tiller-router/internal/store"
)

type catalogueTestTransport func(*http.Request) (*http.Response, error)

func (f catalogueTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestClaudeCatalogueOAuthRecovery(t *testing.T) {
	t.Parallel()
	for _, expired := range []bool{false, true} {
		name := "rejected access token"
		if expired {
			name = "rejected refresh token"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db, err := dbtest.Open(ctx, filepath.Join(t.TempDir(), "router.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			st := store.New(db.SQL)
			sc := st.For(database.LocalAccountID)
			if err := sc.CreateProvider(ctx, store.CreateProviderInput{
				ID: "claude-test", Name: "claude-test", Type: "claude-subscription",
				BaseURL: "https://api.anthropic.com/v1", Enabled: true, Protocols: EncodeProtocols([]Protocol{ProtocolMessages}),
			}); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			expiresAt := now.Add(time.Hour)
			if expired {
				expiresAt = now.Add(-time.Hour)
			}
			if err := sc.PutOAuthToken(ctx, oauth.TokenToStore(oauth.TokenRecord{
				ProviderID: "claude-test", AccessToken: "old-access-secret", RefreshToken: "old-refresh-secret",
				TokenType: "Bearer", ExpiresAt: &expiresAt, AuthState: oauth.AuthConnected, CreatedAt: now, UpdatedAt: now,
			})); err != nil {
				t.Fatal(err)
			}
			var exchanges, discoveries int
			registry := NewRegistry()
			registry.SetHTTPClient(&http.Client{Transport: catalogueTestTransport(func(r *http.Request) (*http.Response, error) {
				var status int
				var body string
				switch r.URL.Path {
				case "/v1/oauth/token":
					exchanges++
					status, body = 200, `{"access_token":"new-access-secret","expires_in":3600}`
					if expired {
						status, body = 400, `{"error":"invalid_grant","error_description":"upstream-private-body"}`
					}
				case "/v1/models":
					discoveries++
					status, body = 401, "{}"
					if r.Header.Get("Authorization") == "Bearer new-access-secret" {
						status, body = 200, `{"data":[{"id":"test-model"}]}`
					}
				default:
					t.Fatalf("unexpected upstream path: %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			var logs bytes.Buffer
			m := NewManager(st, registry, slog.New(slog.NewJSONHandler(&logs, nil)))
			err = m.Refresh(ctx, database.LocalAccountID, "claude-test")
			if !expired {
				if err != nil || exchanges != 1 || discoveries != 2 {
					t.Fatalf("refresh result %v, %d exchanges, %d discoveries", err, exchanges, discoveries)
				}
				return
			}
			if !errors.Is(err, oauth.ErrReconnectRequired) {
				t.Fatalf("refresh result %v, want reconnect required", err)
			}
			if err := m.Refresh(ctx, database.LocalAccountID, "claude-test"); !errors.Is(err, oauth.ErrReconnectRequired) {
				t.Fatalf("second refresh result %v, want reconnect required", err)
			}
			if exchanges != 1 || discoveries != 0 {
				t.Fatalf("expected one token exchange and no discovery requests, got %d and %d", exchanges, discoveries)
			}
			for _, diagnostic := range []string{`"stage":"exchange"`, `"http_status":400`, `"invalid_grant":true`, `"outcome":"reconnect_required"`} {
				if !strings.Contains(logs.String(), diagnostic) {
					t.Errorf("missing diagnostic %s", diagnostic)
				}
			}
			for _, secret := range []string{"old-access-secret", "old-refresh-secret", "upstream-private-body"} {
				if strings.Contains(logs.String(), secret) {
					t.Error("OAuth log exposed upstream private data")
				}
			}
		})
	}
}

func TestCopilotRecoveryReusesRenewedInferenceToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dbtest.Open(ctx, filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db.SQL)
	sc := st.For(database.LocalAccountID)
	if err := sc.CreateProvider(ctx, store.CreateProviderInput{
		ID: "copilot-test", Name: "copilot-test", Type: "github-copilot",
		BaseURL: "https://api.githubcopilot.com", Enabled: true, Protocols: EncodeProtocols([]Protocol{ProtocolChat}),
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	expiresAt := now.Add(time.Hour)
	if err := sc.PutOAuthToken(ctx, oauth.TokenToStore(oauth.TokenRecord{
		ProviderID: "copilot-test", AccessToken: "github-token", RefreshToken: "refresh-token",
		ProviderData: map[string]any{"copilot_token": "renewed-copilot-token"},
		ExpiresAt:    &expiresAt, AuthState: oauth.AuthConnected, CreatedAt: now, UpdatedAt: now,
	})); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	registry.SetHTTPClient(&http.Client{Transport: catalogueTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("an already-renewed inference credential should be reused")
		return nil, nil
	})})
	m := NewManager(st, registry, nil)
	provider := Instance{
		ID: "copilot-test", Type: "github-copilot", Credential: "github-token",
		OAuthProviderData: map[string]any{"copilot_token": "rejected-copilot-token"},
	}
	if err := m.ForceOAuthRefresh(ctx, database.LocalAccountID, &provider); err != nil || provider.OAuthProviderData["copilot_token"] != "renewed-copilot-token" {
		t.Fatalf("recovery did not reuse the renewed Copilot token: %v", err)
	}
}

func TestSafeRefreshErrorDoesNotExposeRequestDetails(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "deadline", err: context.DeadlineExceeded, want: "Provider discovery timed out."},
		{name: "cancelled", err: context.Canceled, want: "Provider discovery was cancelled."},
		{name: "http status", err: discoveryStatusError(http.StatusUnauthorized), want: "Provider discovery returned HTTP 401."},
		{name: "decode", err: errors.New(`decode model catalogue: invalid character 's' looking for beginning of value`), want: "Provider discovery failed."},
		{name: "transport URL", err: &url.Error{Op: "Get", URL: "https://example.test/models?api_key=secret", Err: fmt.Errorf("dial failed")}, want: "Provider discovery request failed."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := safeRefreshError(tt.err); got != tt.want {
				t.Fatalf("safeRefreshError() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRefreshDueRefreshesOverdueProviders locks in the background-refresh
// cadence contract: refreshDue refreshes enabled providers whose
// next_refresh_at is NULL or past (pushing the next run ~24h out) and leaves
// providers with a future next_refresh_at untouched. A newly-added upstream
// model (e.g. a new OpenCode free-tier model) is therefore picked up without
// a manual admin refresh.
func TestRefreshDueRefreshesOverdueProviders(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.Error(w, "wrong path", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"id": "deepseek-v4-flash-free"},
		}})
	}))
	defer upstream.Close()

	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := database.Now()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('overdue','real','provider-overdue'),('fresh','real','provider-fresh')`); err != nil {
		t.Fatal(err)
	}
	insert := `INSERT INTO providers(id,name,type,base_url,credential_secret,enabled,protocols,next_refresh_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`
	if _, err := db.SQL.Exec(insert, "provider-overdue", "overdue", "opencode-free", upstream.URL+"/v1", nil, 1, EncodeProtocols([]Protocol{ProtocolChat, ProtocolResponses}), past, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(insert, "provider-fresh", "fresh", "opencode-free", upstream.URL+"/v1", nil, 1, EncodeProtocols([]Protocol{ProtocolChat, ProtocolResponses}), future, now, now); err != nil {
		t.Fatal(err)
	}

	m := NewManager(store.New(db.SQL), NewRegistry(), nil)
	m.refreshDue(context.Background())

	deadline := time.Now().Add(30 * time.Second)
	for {
		var lastRefresh sql.NullString
		if err := db.SQL.QueryRow(`SELECT last_refresh_at FROM providers WHERE id='provider-overdue'`).Scan(&lastRefresh); err != nil {
			t.Fatal(err)
		}
		if lastRefresh.Valid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("overdue provider was not refreshed within 30s")
		}
		time.Sleep(100 * time.Millisecond)
	}

	var next string
	var lastErr sql.NullString
	if err := db.SQL.QueryRow(`SELECT next_refresh_at,last_refresh_error FROM providers WHERE id='provider-overdue'`).Scan(&next, &lastErr); err != nil {
		t.Fatal(err)
	}
	if lastErr.Valid {
		t.Fatalf("overdue provider refresh recorded error %q", lastErr.String)
	}
	nextTime, err := time.Parse(time.RFC3339Nano, next)
	if err != nil {
		t.Fatalf("next_refresh_at %q is not RFC3339Nano: %v", next, err)
	}
	if delta := time.Until(nextTime); delta < 23*time.Hour || delta > 25*time.Hour {
		t.Fatalf("next_refresh_at is %v out, want ~24h", delta)
	}
	var modelCount int
	if err := db.SQL.QueryRow(`SELECT count(*) FROM provider_models WHERE provider_id='provider-overdue' AND upstream_model_id='deepseek-v4-flash-free' AND available=1`).Scan(&modelCount); err != nil {
		t.Fatal(err)
	}
	if modelCount != 1 {
		t.Fatalf("expected discovered free model stored for overdue provider, got %d rows", modelCount)
	}

	var freshLast sql.NullString
	var freshModels int
	if err := db.SQL.QueryRow(`SELECT last_refresh_at FROM providers WHERE id='provider-fresh'`).Scan(&freshLast); err != nil {
		t.Fatal(err)
	}
	if err := db.SQL.QueryRow(`SELECT count(*) FROM provider_models WHERE provider_id='provider-fresh'`).Scan(&freshModels); err != nil {
		t.Fatal(err)
	}
	if freshLast.Valid || freshModels != 0 {
		t.Fatalf("provider with future next_refresh_at must be untouched, got last_refresh_at valid=%v models=%d", freshLast.Valid, freshModels)
	}
}

// TestRefreshReloadsProviderUnderLock is the regression guard for the stale-load
// race: the existence check that runs before the per-provider lock must not be
// the instance the discovery uses, or a concurrent refresh that changes the
// endpoint would be applied from the previous base URL.
func TestRefreshReloadsProviderUnderLock(t *testing.T) {
	t.Parallel()
	discovered := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discovered <- r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "model-a"}}})
	}))
	defer upstream.Close()

	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES('reload','real','provider-reload')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,credential_secret,enabled,protocols,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		"provider-reload", "reload", "generic-openai", upstream.URL+"/stale/v1", nil, 1, EncodeProtocols([]Protocol{ProtocolChat}), now, now); err != nil {
		t.Fatal(err)
	}
	m := NewManager(store.New(db.SQL), NewRegistry(), nil)

	// Hold the per-provider lock so the refresh is parked after its pre-lock
	// existence check, then change the endpoint underneath it.
	lock := m.providerLock(database.LocalAccountID, "provider-reload")
	lock.Lock()
	done := make(chan error, 1)
	go func() { done <- m.Refresh(context.Background(), database.LocalAccountID, "provider-reload") }()
	if _, err := db.SQL.Exec(`UPDATE providers SET base_url=? WHERE id='provider-reload'`, upstream.URL+"/fresh/v1"); err != nil {
		lock.Unlock()
		t.Fatal(err)
	}
	lock.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("refresh: %v", err)
	}
	select {
	case path := <-discovered:
		if path != "/fresh/v1/models" {
			t.Fatalf("discovery used %q, want the reloaded base URL", path)
		}
	default:
		t.Fatal("provider was never discovered")
	}
}

// TestRefreshDueBoundsDiscoveryConcurrency verifies that a large due batch
// cannot create more than four simultaneous background discovery requests and
// that every eligible provider is eventually processed.
func TestRefreshDueBoundsDiscoveryConcurrency(t *testing.T) {
	t.Parallel()
	var active, peak, total atomic.Int32
	started := make(chan struct{}, refreshConcurrency+1)
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		n := active.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		total.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		defer active.Add(-1)
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "model-a"}}})
	}))
	defer upstream.Close()

	db, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := database.Now()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	for i := 0; i < 10; i++ {
		providerID := fmt.Sprintf("provider-batch-%d", i)
		name := fmt.Sprintf("batch-%d", i)
		if _, err := db.SQL.Exec(`INSERT INTO namespaces(name,kind,entity_id) VALUES(?,'real',?)`, name, providerID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.SQL.Exec(`INSERT INTO providers(id,name,type,base_url,credential_secret,enabled,protocols,next_refresh_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			providerID, name, "opencode-free", upstream.URL+"/v1", nil, 1, EncodeProtocols([]Protocol{ProtocolChat, ProtocolResponses}), past, now, now); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	manager := NewManager(store.New(db.SQL), NewRegistry(), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		manager.refreshDue(ctx)
	}()
	for i := 0; i < refreshConcurrency; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("expected four concurrent discovery requests")
		}
	}
	select {
	case <-started:
		t.Fatal("more than four background requests admitted concurrently")
	case <-time.After(100 * time.Millisecond):
	}
	if got := peak.Load(); got != refreshConcurrency {
		t.Fatalf("peak discoveries=%d, want %d", got, refreshConcurrency)
	}
	close(release)
	released = true
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("background discovery workers did not finish")
	}
	if got := total.Load(); got != 10 {
		t.Fatalf("processed %d providers, want 10", got)
	}
	if got := peak.Load(); got > refreshConcurrency {
		t.Fatalf("peak discoveries=%d exceeds limit %d", got, refreshConcurrency)
	}
}
