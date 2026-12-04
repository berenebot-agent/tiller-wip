package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tiller-router/tiller-router/internal/database"
	"github.com/tiller-router/tiller-router/internal/store"
)

const activityStorageTestPath = "/api/admin/activity/storage"

func TestLocalActivityStorage(t *testing.T) {
	t.Parallel()
	api, _, clientID, _ := loggingTestHarness(t, mockUpstream(t))
	ctx := context.Background()
	sc := api.server.scopeFor(database.LocalAccountID)
	other := api.server.scopeFor("another-account")
	request, response := "request €", strings.Repeat("response", 2048)
	upstream, attempt := "upstream error", "retry error"

	insert := func(scope *store.Scope, id string, status int, errorBody *string) {
		t.Helper()
		err := scope.InsertRequestLog(ctx, store.RequestLogInsert{
			ID: id, ClientKeyID: clientID, ClientRequestID: id, RequestedModel: "model-a",
			Protocol: "chat", HTTPStatus: status, CreatedAt: database.Now(),
			RequestBody: &request, RequestBodyTruncated: true,
			ResponseBody: &response, ResponseBodyTruncated: true,
			ErrorBody: errorBody, ErrorBodyTruncated: errorBody != nil,
			Attempts: []store.RequestAttemptInsert{{
				Provider: "provider-a", Model: "model-a", Result: "failed",
				HTTPStatus: 502, ErrorBody: &attempt, ErrorBodyTruncated: true,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(sc, "success", 200, nil)
	insert(sc, "failure", 502, &upstream)
	insert(other, "other", 502, &upstream)

	assertSizes := func(path string, errorBytes, messageBytes int, hasActivity bool) float64 {
		t.Helper()
		status, payload, headers := api.request(http.MethodGet, path, nil)
		if status != http.StatusOK || headers.Get("Cache-Control") != "no-store" ||
			payload["error_body_bytes"] != float64(errorBytes) ||
			payload["message_body_bytes"] != float64(messageBytes) ||
			payload["has_activity"] != hasActivity {
			t.Fatalf("Activity storage: status %d, payload %v", status, payload)
		}
		total, ok := payload["total_bytes"].(float64)
		if !ok || total <= float64(errorBytes+messageBytes) {
			t.Fatalf("total Activity storage = %v", payload["total_bytes"])
		}
		if stamp, _ := payload["calculated_at"].(string); stamp == "" {
			t.Fatal("missing calculation timestamp")
		} else if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
			t.Fatalf("invalid calculation timestamp: %v", err)
		}
		if payload["other_bytes"] != total-float64(errorBytes+messageBytes) {
			t.Fatalf("storage breakdown does not add up: %v", payload)
		}
		return total
	}
	assertCacheMiss := func() {
		t.Helper()
		status, _, _ := api.request(http.MethodGet, activityStorageTestPath+"?cached=1", nil)
		if status != http.StatusNoContent {
			t.Fatalf("empty Activity storage cache: status %d", status)
		}
	}
	deleteCategory := func(category string, wantStatus int) {
		t.Helper()
		status, _, _ := api.request(http.MethodDelete, activityStorageTestPath+"/"+category, nil)
		if status != wantStatus {
			t.Fatalf("clear %s: status %d, want %d", category, status, wantStatus)
		}
	}
	errorBytes := len(request) + len(upstream) + 2*len(attempt)
	messageBytes := len(request) + 2*len(response)
	assertCacheMiss()
	api.server.pruneRequestLogs(ctx)
	totalBeforeClear := assertSizes(activityStorageTestPath+"?cached=1", errorBytes, messageBytes, true)
	if api.server.cachedActivityStorage(other.AccountID()) != nil {
		t.Fatal("local snapshot leaked into another account's cache")
	}
	deleteCategory("invalid", http.StatusNotFound)
	csrf := api.csrf
	api.csrf = ""
	deleteCategory("total", http.StatusForbidden)
	api.csrf = csrf

	deleteCategory("messages", http.StatusNoContent)
	assertCacheMiss()
	if total := assertSizes(activityStorageTestPath, errorBytes, 0, true); total >= totalBeforeClear {
		t.Fatalf("clearing message bodies did not reduce used Activity pages: %v >= %v", total, totalBeforeClear)
	}
	okRow, err := sc.ActivityBodies(ctx, "success")
	if err != nil || okRow.RequestBody != nil || okRow.RequestBodyTruncated || okRow.ResponseBody != nil || okRow.ResponseBodyTruncated {
		t.Fatalf("success bodies or truncation flags remained after clear: %v", err)
	}
	failed, err := sc.ActivityBodies(ctx, "failure")
	if err != nil || failed.ResponseBody != nil || failed.ResponseBodyTruncated || failed.RequestBody == nil || failed.ErrorBody == nil {
		t.Fatalf("message clear affected the wrong failure bodies: %v", err)
	}

	insert(sc, "new-success", 200, nil)
	assertSizes(activityStorageTestPath+"?cached=1", errorBytes, 0, true)
	deleteCategory("errors", http.StatusNoContent)
	assertSizes(activityStorageTestPath, 0, len(request)+len(response), true)
	failed, err = sc.ActivityBodies(ctx, "failure")
	if err != nil || failed.RequestBody != nil || failed.ErrorBody != nil || failed.RequestBodyTruncated || failed.ErrorBodyTruncated {
		t.Fatalf("failure bodies or truncation flags remained after clear: %v", err)
	}
	attempts, err := sc.ListRequestAttempts(ctx, "success")
	if err != nil || len(attempts) != 1 || attempts[0].ErrorBody != nil || attempts[0].ErrorBodyTruncated {
		t.Fatalf("error clear did not preserve fallback attempt metadata and erase its body: %v", err)
	}

	deleteCategory("total", http.StatusNoContent)
	assertSizes(activityStorageTestPath, 0, 0, false)
	attempts, err = sc.ListRequestAttempts(ctx, "success")
	if err != nil || len(attempts) != 0 {
		t.Fatalf("total clear left local attempts: count %d, error %v", len(attempts), err)
	}
	otherSizes, err := other.ActivityStorage(ctx)
	if err != nil || !otherSizes.HasActivity || otherSizes.ErrorBodyBytes != int64(len(request)+len(upstream)+len(attempt)) || otherSizes.MessageBodyBytes != int64(len(response)) {
		t.Fatalf("clear affected another account: %+v, %v", otherSizes, err)
	}

	for _, request := range []struct{ method, path string }{
		{http.MethodGet, activityStorageTestPath},
		{http.MethodGet, activityStorageTestPath + "?cached=1"},
		{http.MethodDelete, activityStorageTestPath + "/total"},
	} {
		w := httptest.NewRecorder()
		api.server.Handler().ServeHTTP(w, httptest.NewRequest(request.method, request.path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s %s: status %d", request.method, request.path, w.Code)
		}
	}
}

func TestHostedActivityStorageUnavailable(t *testing.T) {
	t.Parallel()
	app, _, _ := newHostedCallbackHarness(t)
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, activityStorageTestPath},
		{http.MethodGet, activityStorageTestPath + "?cached=1"},
		{http.MethodDelete, activityStorageTestPath + "/total"},
	} {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest(request.method, request.path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("hosted %s %s: status %d", request.method, request.path, w.Code)
		}
	}
}
