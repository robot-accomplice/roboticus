package api

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/db"
)

// The dashboard RBAC controls flow through the real dispatch switch. This exercises
// grant -> snapshot -> policy-clear -> remove end to end, plus the unknown-role guard,
// so the wiring (constant, dispatch case, handler, request_id echo) is proven together.
func TestWebSocketControl_RBAC(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/rbac.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	deps := WSHandlerDeps{Store: store}
	ctx := context.Background()

	call := func(command string, patch map[string]any) map[string]any {
		t.Helper()
		patch["request_id"] = "r1"
		payload, err := json.Marshal(ControlCommand{Command: command, Patch: patch})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		msg := handleWebSocketControl(ctx, deps, payload)
		data, ok := msg.Data.(map[string]any)
		if !ok {
			t.Fatalf("%s: unexpected data shape: %#v", command, msg.Data)
		}
		if data["request_id"] != "r1" {
			t.Fatalf("%s: request_id not echoed: %#v", command, data)
		}
		return data
	}

	// Grant the assistant preset -> role bound + starting tool policy installed.
	g := call("rbac.grant", map[string]any{"channel": "telegram", "sender_id": "42", "role": "assistant"})
	if g["granted"] != true || g["policy"] != "installed" {
		t.Fatalf("grant: %#v", g)
	}

	// Snapshot reflects the user (role + derived authority), the policy, and presets.
	snap := call("rbac.access.snapshot", map[string]any{})
	users, _ := snap["users"].([]map[string]any)
	if len(users) != 1 || users[0]["role"] != "assistant" || users[0]["authority"] != "peer" {
		t.Fatalf("snapshot users: %#v", snap["users"])
	}
	userID, _ := users[0]["id"].(string)
	if pols, _ := snap["policies"].([]map[string]any); len(pols) != 1 || pols[0]["role"] != "assistant" {
		t.Fatalf("snapshot policies: %#v", snap["policies"])
	}
	if presets, _ := snap["presets"].([]map[string]any); len(presets) == 0 {
		t.Fatalf("snapshot must list presets: %#v", snap["presets"])
	}

	// An unknown role is refused (never binds a dead role string).
	if e := call("rbac.grant", map[string]any{"channel": "telegram", "sender_id": "9", "role": "wizard"}); e["code"] != "unknown_role" {
		t.Fatalf("unknown role must error: %#v", e)
	}

	// Clear the role policy -> gone from the next snapshot.
	if c := call("rbac.role_policy.set", map[string]any{"role": "assistant", "clear": true}); c["cleared"] != true {
		t.Fatalf("clear policy: %#v", c)
	}
	if pols, _ := call("rbac.access.snapshot", map[string]any{})["policies"].([]map[string]any); len(pols) != 0 {
		t.Fatalf("policy must be cleared, got %#v", pols)
	}

	// Remove the user -> gone from the next snapshot.
	if r := call("rbac.user.remove", map[string]any{"user_id": userID}); r["removed"] != true {
		t.Fatalf("remove: %#v", r)
	}
	if u, _ := call("rbac.access.snapshot", map[string]any{})["users"].([]map[string]any); len(u) != 0 {
		t.Fatalf("user must be removed, got %#v", u)
	}
}
