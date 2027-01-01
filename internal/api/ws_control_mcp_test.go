// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func TestWebSocketControl_DeadLetterReplayUsesCentralService(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO delivery_queue (id, channel, recipient_id, content, status, attempts, max_attempts, last_error) VALUES ('dl-web-1', 'telegram', 'chat-1', 'msg', 'dead_letter', 3, 3, 'boom')`); err != nil {
		t.Fatalf("seed dead letter: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlDeadLetterReplay,
		Patch: map[string]any{
			"request_id": "r-dead-letter",
			"id":         "dl-web-1",
		},
	})
	if err != nil {
		t.Fatalf("marshal replay: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "dead_letter.replay.response" {
		t.Fatalf("message type = %q data=%#v", msg.Type, msg.Data)
	}
	var status string
	var lastError *string
	if err := store.QueryRowContext(context.Background(), `SELECT status, last_error FROM delivery_queue WHERE id = 'dl-web-1'`).Scan(&status, &lastError); err != nil {
		t.Fatalf("query replayed dead letter: %v", err)
	}
	if status != "pending" || lastError != nil {
		t.Fatalf("dead-letter row = status:%q last_error:%v", status, lastError)
	}
}

func TestWebSocketControl_MCPControlsUseCentralServices(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.MCP.Servers = []core.MCPServerEntry{{
		Name:      "bad-server",
		Transport: "unsupported",
		Enabled:   true,
	}}
	testPayload, err := json.Marshal(ControlCommand{
		Command: controlMCPServerTest,
		Patch: map[string]any{
			"request_id": "r-mcp-test",
			"name":       "bad-server",
		},
	})
	if err != nil {
		t.Fatalf("marshal mcp test: %v", err)
	}
	testMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, testPayload)
	if testMsg.Type != "mcp.server.test.response" {
		t.Fatalf("test message type = %q data=%#v", testMsg.Type, testMsg.Data)
	}
	testData, ok := testMsg.Data.(map[string]any)
	if !ok {
		t.Fatalf("test data type = %T", testMsg.Data)
	}
	if testData["ok"] != false {
		t.Fatalf("mcp test ok = %v, want false", testData["ok"])
	}

	refreshPayload, err := json.Marshal(ControlCommand{
		Command: controlMCPToolsRefresh,
		Patch: map[string]any{
			"request_id": "r-mcp-refresh",
			"name":       "bad-server",
		},
	})
	if err != nil {
		t.Fatalf("marshal mcp refresh: %v", err)
	}
	refreshMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{}, refreshPayload)
	if refreshMsg.Type != "mcp.tools.refresh.error" {
		t.Fatalf("refresh message type = %q data=%#v", refreshMsg.Type, refreshMsg.Data)
	}
	refreshData, ok := refreshMsg.Data.(map[string]any)
	if !ok {
		t.Fatalf("refresh data type = %T", refreshMsg.Data)
	}
	if refreshData["code"] != "unavailable" {
		t.Fatalf("refresh error code = %v, want unavailable", refreshData["code"])
	}
}

func TestWebSocketControl_MCPCatalogListUsesCentralService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/registry/mcp-servers.json" {
			t.Fatalf("path = %q, want /registry/mcp-servers.json", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"servers": []map[string]any{{
				"id":          "filesystem",
				"name":        "Filesystem",
				"description": "Local file server",
				"transport":   "stdio",
			}},
		})
	}))
	defer server.Close()

	cfg := core.DefaultConfig()
	cfg.Update.Registries = []string{server.URL + "/registry"}
	payload, err := json.Marshal(ControlCommand{
		Command: controlMCPCatalogList,
		Patch: map[string]any{
			"request_id": "r-mcp-catalog",
		},
	})
	if err != nil {
		t.Fatalf("marshal mcp catalog: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, payload)
	if msg.Type != "mcp.catalog.list.response" {
		t.Fatalf("message type = %q data=%#v", msg.Type, msg.Data)
	}
	data, ok := msg.Data.(map[string]any)
	if !ok {
		t.Fatalf("data type = %T", msg.Data)
	}
	servers, ok := data["servers"].([]any)
	if !ok || len(servers) != 1 {
		t.Fatalf("servers = %#v, want one row", data["servers"])
	}
	row, ok := servers[0].(map[string]any)
	if !ok {
		t.Fatalf("server row type = %T", servers[0])
	}
	if row["id"] != "filesystem" {
		t.Fatalf("server id = %v, want filesystem", row["id"])
	}
}

func TestWebSocketControl_ThemeCatalogControlsUseCentralService(t *testing.T) {
	store := testutil.TempStore(t)
	installPayload, err := json.Marshal(ControlCommand{
		Command: controlThemeInstall,
		Patch: map[string]any{
			"request_id": "r-theme-install",
			"id":         "dracula",
		},
	})
	if err != nil {
		t.Fatalf("marshal theme install: %v", err)
	}
	installMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, installPayload)
	if installMsg.Type != "theme.install.response" {
		t.Fatalf("install message type = %q data=%#v", installMsg.Type, installMsg.Data)
	}
	var installedCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM installed_themes WHERE id = 'dracula'`).Scan(&installedCount); err != nil {
		t.Fatalf("query installed theme: %v", err)
	}
	if installedCount != 1 {
		t.Fatalf("installed theme count = %d, want 1", installedCount)
	}

	uninstallPayload, err := json.Marshal(ControlCommand{
		Command: controlThemeUninstall,
		Patch: map[string]any{
			"request_id": "r-theme-uninstall",
			"id":         "dracula",
		},
	})
	if err != nil {
		t.Fatalf("marshal theme uninstall: %v", err)
	}
	uninstallMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, uninstallPayload)
	if uninstallMsg.Type != "theme.uninstall.response" {
		t.Fatalf("uninstall message type = %q data=%#v", uninstallMsg.Type, uninstallMsg.Data)
	}
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM installed_themes WHERE id = 'dracula'`).Scan(&installedCount); err != nil {
		t.Fatalf("query uninstalled theme: %v", err)
	}
	if installedCount != 0 {
		t.Fatalf("installed theme count after uninstall = %d, want 0", installedCount)
	}
}

func TestWebSocketControl_SubagentLifecycleUsesCentralService(t *testing.T) {
	store := testutil.TempStore(t)
	createPayload, err := json.Marshal(ControlCommand{
		Command: controlSubagentCreate,
		Patch: map[string]any{
			"request_id":      "r-subagent-create",
			"name":            "researcher",
			"display_name":    "Researcher",
			"model":           "deepseek/deepseek-chat",
			"role":            "subagent",
			"fixed_skills":    []any{"web-research"},
			"fallback_models": []any{"ollama/qwen3:8b"},
			"description":     "Finds source material.",
		},
	})
	if err != nil {
		t.Fatalf("marshal create: %v", err)
	}
	createMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, createPayload)
	if createMsg.Type != "subagent.create.response" {
		t.Fatalf("create type = %q data=%#v", createMsg.Type, createMsg.Data)
	}

	updatePayload, err := json.Marshal(ControlCommand{
		Command: controlSubagentUpdate,
		Patch: map[string]any{
			"request_id":  "r-subagent-update",
			"name":        "researcher",
			"model":       "moonshot/kimi-k2",
			"description": "Updated source researcher.",
		},
	})
	if err != nil {
		t.Fatalf("marshal update: %v", err)
	}
	updateMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, updatePayload)
	if updateMsg.Type != "subagent.update.response" {
		t.Fatalf("update type = %q data=%#v", updateMsg.Type, updateMsg.Data)
	}

	togglePayload, err := json.Marshal(ControlCommand{
		Command: controlSubagentToggle,
		Patch: map[string]any{
			"request_id": "r-subagent-toggle",
			"name":       "researcher",
		},
	})
	if err != nil {
		t.Fatalf("marshal toggle: %v", err)
	}
	toggleMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, togglePayload)
	if toggleMsg.Type != "subagent.toggle.response" {
		t.Fatalf("toggle type = %q data=%#v", toggleMsg.Type, toggleMsg.Data)
	}

	var model, description string
	var enabled int
	if err := store.QueryRowContext(context.Background(), `SELECT model, description, enabled FROM sub_agents WHERE name = 'researcher'`).Scan(&model, &description, &enabled); err != nil {
		t.Fatalf("query subagent: %v", err)
	}
	if model != "moonshot/kimi-k2" || description != "Updated source researcher." || enabled != 0 {
		t.Fatalf("subagent row = model:%q description:%q enabled:%d", model, description, enabled)
	}

	deletePayload, err := json.Marshal(ControlCommand{
		Command: controlSubagentDelete,
		Patch: map[string]any{
			"request_id": "r-subagent-delete",
			"name":       "researcher",
		},
	})
	if err != nil {
		t.Fatalf("marshal delete: %v", err)
	}
	deleteMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, deletePayload)
	if deleteMsg.Type != "subagent.delete.response" {
		t.Fatalf("delete type = %q data=%#v", deleteMsg.Type, deleteMsg.Data)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sub_agents WHERE name = 'researcher'`).Scan(&count); err != nil {
		t.Fatalf("count subagent: %v", err)
	}
	if count != 0 {
		t.Fatalf("subagent row still exists, count=%d", count)
	}
}
