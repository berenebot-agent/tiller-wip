package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tiller-router/tiller-router/internal/providerquota"
)

func newQuotaWaitPoller(server *httptest.Server) *providerquota.Poller {
	poller := providerquota.NewPoller(server.Client(), func(context.Context, providerquota.ProviderRef) (string, error) {
		return "test-token", nil
	})
	poller.Register(providerquota.ProviderRef{
		AccountID: "acct", ProviderID: "provider", Type: "codex-subscription", BaseURL: server.URL,
	})
	return poller
}

func TestWaitForQuotaChecksJoinsInflightCheck(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plan_type":  "plus",
			"rate_limit": map[string]any{"primary_window": map[string]any{"used_percent": 42.0}},
		})
	}))
	defer upstream.Close()
	poller := newQuotaWaitPoller(upstream)
	if !poller.TriggerIfDue("acct", "provider", time.Now()) {
		t.Fatal("failed to start quota check")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("quota check did not start")
	}

	server := &Server{quota: poller}
	req := httptest.NewRequest("GET", "/api/admin/quota?wait=1", nil)
	waitDone := make(chan struct{})
	go func() {
		server.waitForQuotaChecks(req, "acct")
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("wait returned before the in-flight check completed")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("wait did not return after the quota check completed")
	}
	if snap, ok := poller.Snapshot("acct", "provider"); !ok || !snap.Available {
		t.Fatalf("snapshot after wait = %+v, present=%v; want successful quota", snap, ok)
	}
}

func TestWaitForQuotaChecksReturnsOnTimeout(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer upstream.Close()
	poller := newQuotaWaitPoller(upstream)
	if !poller.TriggerIfDue("acct", "provider", time.Now()) {
		t.Fatal("failed to start quota check")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("quota check did not start")
	}

	oldTimeout := quotaWaitTimeout
	quotaWaitTimeout = 20 * time.Millisecond
	defer func() { quotaWaitTimeout = oldTimeout }()
	server := &Server{quota: poller}
	startedAt := time.Now()
	server.waitForQuotaChecks(httptest.NewRequest("GET", "/api/admin/quota?wait=1", nil), "acct")
	if elapsed := time.Since(startedAt); elapsed < 15*time.Millisecond || elapsed > time.Second {
		t.Fatalf("wait duration = %v; expected bounded timeout near 20ms", elapsed)
	}
	if status := poller.PollStatesForAccount("acct")["provider"]; !status.Refreshing {
		t.Fatalf("timeout should leave the upstream check in flight, status=%+v", status)
	}
	close(release)
}
