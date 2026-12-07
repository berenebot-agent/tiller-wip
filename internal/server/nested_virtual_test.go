package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tiller-router/tiller-router/internal/database"
)

func TestVirtualNestedRouting(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var attempts []string
	api, db, clientID, secret := loggingTestHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"model-a"},{"id":"model-b"},{"id":"model-c"}]}`))
		case "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			attempts = append(attempts, body.Model)
			mu.Unlock()
			if body.Model != "model-c" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"answer","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
		default:
			http.NotFound(w, r)
		}
	})
	real := func(name string) virtualTargetInput {
		t.Helper()
		var id string
		if err := db.SQL.QueryRow(`SELECT id FROM provider_models WHERE upstream_model_id=?`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return virtualTargetInput{ProviderModelID: id, Enabled: true}
	}
	virtual := func(id string, enabled bool) virtualTargetInput {
		return virtualTargetInput{VirtualModelID: id, Enabled: enabled}
	}
	a, b, c := real("model-a"), real("model-b"), real("model-c")
	status, payload, _ := api.request("POST", "/api/admin/virtual-groups", map[string]any{"name": "nested"})
	if status != http.StatusCreated {
		t.Fatalf("create group: %d %v", status, payload)
	}
	group := payload["id"]
	create := func(name, mode string, targets ...virtualTargetInput) string {
		t.Helper()
		status, payload, _ := api.request("POST", "/api/admin/virtual-models", map[string]any{
			"group_id": group, "name": name, "routing_mode": mode, "targets": targets,
		})
		if status != http.StatusCreated {
			t.Fatalf("create %s: %d %v", name, status, payload)
		}
		return payload["id"].(string)
	}
	child := create("child", "ordered_fallback", a, b)
	parent := create("parent", "ordered_fallback", virtual(child, true), a, c)
	root := create("root", "fixed", virtual(parent, true))
	disabled := create("disabled", "ordered_fallback", c, virtual(root, false))

	status, payload, _ = api.request("GET", "/api/admin/virtual-target-options?model_id="+child, nil)
	if status != http.StatusOK {
		t.Fatalf("target options: %d %v", status, payload)
	}
	wantLoop := "nested/child → nested/disabled → nested/root → nested/parent → nested/child"
	if got := findObjectByID(t, payload["data"], disabled)["blocked"]; got != wantLoop {
		t.Fatalf("blocked path = %v, want %s", got, wantLoop)
	}
	for _, target := range []string{child, disabled} {
		status, payload, _ = api.request("PATCH", "/api/admin/virtual-models/"+child, map[string]any{
			"targets": []virtualTargetInput{a, virtual(target, false)},
		})
		if status != http.StatusBadRequest || payload["error"].(map[string]any)["code"] != "virtual_target_cycle" {
			t.Fatalf("cycle PATCH: %d %v", status, payload)
		}
	}

	status, payload, _ = api.request("PUT", "/api/admin/client-keys/"+clientID+"/permissions", map[string]any{
		"permissions": []any{
			map[string]any{"kind": "virtual", "model_id": root, "enabled": true},
			map[string]any{"kind": "real", "model_id": a.ProviderModelID, "enabled": false},
		},
	})
	if status != http.StatusNoContent {
		t.Fatalf("permissions: %d %v", status, payload)
	}
	for _, name := range []string{"nested/child", "nested/parent", "provider-a/model-a"} {
		resp, _ := clientCall(t, api.base, secret, "/v1/chat/completions", map[string]any{"model": name, "messages": []any{}})
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("direct request to %s: status %d", name, resp.StatusCode)
		}
	}
	resp, body := clientCall(t, api.base, secret, "/v1/chat/completions", map[string]any{"model": "nested/root", "messages": []any{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("nested request: status %d, body %v", resp.StatusCode, body)
	}
	mu.Lock()
	gotAttempts := slices.Clone(attempts)
	mu.Unlock()
	if !slices.Equal(gotAttempts, []string{"model-a", "model-b", "model-c"}) {
		t.Fatalf("nested attempt order = %v", gotAttempts)
	}

	status, payload, _ = api.request("GET", "/api/admin/virtual-models/"+root+"/activity", nil)
	if status != http.StatusOK {
		t.Fatalf("nested Activity: %d %v", status, payload)
	}
	activity := payload["data"].([]any)
	if len(activity) != 1 {
		t.Fatalf("nested Activity rows = %v", activity)
	}
	row := activity[0].(map[string]any)
	if row["requested_model"] != "nested/root" || row["resolved_model"] != "model-c" || row["attempt_count"] != float64(3) {
		t.Fatalf("nested Activity row = %v", row)
	}

	if _, err := db.SQL.Exec(`UPDATE provider_models SET context_length=32000 WHERE id IN (?,?,?)`, a.ProviderModelID, b.ProviderModelID, c.ProviderModelID); err != nil {
		t.Fatal(err)
	}
	entries, err := api.server.scopeFor(database.LocalAccountID).ListCatalogueEntries(t.Context(), clientID)
	if err != nil || len(entries) != 1 || entries[0].Canonical != "nested/root" {
		t.Fatalf("catalogue = %v, err=%v", entries, err)
	}
	status, payload, _ = api.request("GET", "/api/admin/virtual-models?search=nested/root", nil)
	if status != http.StatusOK {
		t.Fatalf("list virtuals: %d %v", status, payload)
	}
	view := findObjectByID(t, payload["data"], root)
	if view["context_length"] != float64(32000) || view["available"] != true {
		t.Fatalf("nested route capability summary = %v", view)
	}
	status, payload, _ = api.request("DELETE", "/api/admin/virtual-models/"+child, nil)
	if status != http.StatusConflict || !strings.Contains(payload["error"].(map[string]any)["message"].(string), "nested/parent") {
		t.Fatalf("delete referenced virtual: %d %v", status, payload)
	}
}
