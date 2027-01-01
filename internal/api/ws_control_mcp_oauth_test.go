package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

// The mcp.oauth.start control returns the authorization URL the dashboard opens, resolved
// through the real dispatch switch with request_id correlation. The OAuth flow itself is
// stubbed via the mcpAuthorizeWithAuthURL seam so the control is testable without network.
func TestWebSocketControl_MCPOAuthStart(t *testing.T) {
	// Isolate config so the background persist never touches the real config file.
	core.SetConfigFilePathOverride(filepath.Join(t.TempDir(), "config.toml"))
	defer core.SetConfigFilePathOverride("")

	orig := mcpAuthorizeWithAuthURL
	defer func() { mcpAuthorizeWithAuthURL = orig }()
	mcpAuthorizeWithAuthURL = func(_ context.Context, entry core.MCPServerEntry, _ *keystore.Keystore, onAuthURL func(string)) (core.MCPServerEntry, error) {
		onAuthURL("https://auth.example/authorize?client_id=cid&state=xyz")
		return entry, nil
	}

	cfg := &core.Config{}
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", URL: "https://mcp.notion.example", Enabled: true}}
	deps := WSHandlerDeps{Config: cfg, Keystore: &keystore.Keystore{}}

	payload, _ := json.Marshal(ControlCommand{Command: "mcp.oauth.start", Patch: map[string]any{"request_id": "r1", "name": "notion"}})
	msg := handleWebSocketControl(context.Background(), deps, payload)
	if msg.Type != "mcp.oauth.start.response" {
		t.Fatalf("type = %q, data = %#v", msg.Type, msg.Data)
	}
	data, _ := msg.Data.(map[string]any)
	if data["request_id"] != "r1" {
		t.Fatalf("request_id not echoed: %#v", data)
	}
	if data["authorize_url"] != "https://auth.example/authorize?client_id=cid&state=xyz" {
		t.Fatalf("authorize_url = %v", data["authorize_url"])
	}
}

// Guard paths: an unknown server and a missing keystore return typed control errors, not
// the success response.
func TestWebSocketControl_MCPOAuthStart_GuardPaths(t *testing.T) {
	cfg := &core.Config{}
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", URL: "https://mcp.notion.example", Enabled: true}}

	unknown, _ := json.Marshal(ControlCommand{Command: "mcp.oauth.start", Patch: map[string]any{"request_id": "r2", "name": "ghost"}})
	if msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: cfg, Keystore: &keystore.Keystore{}}, unknown); msg.Type != "mcp.oauth.start.error" {
		t.Fatalf("unknown server: type = %q", msg.Type)
	}

	noKS, _ := json.Marshal(ControlCommand{Command: "mcp.oauth.start", Patch: map[string]any{"request_id": "r3", "name": "notion"}})
	if msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: cfg}, noKS); msg.Type != "mcp.oauth.start.error" {
		t.Fatalf("no keystore: type = %q", msg.Type)
	}
}
