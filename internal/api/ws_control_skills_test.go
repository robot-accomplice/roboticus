// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/plugin"
	"roboticus/internal/testutil"
)

func TestWebSocketControl_RosterModelPatchUsesCentralService(t *testing.T) {
	writeDefaultConfigForWSControlTest(t)
	cfg := core.DefaultConfig()
	cfg.Agent.Name = "Duncan"
	cfg.Models.Primary = "openrouter/old"
	store := testutil.TempStore(t)
	payload, err := json.Marshal(ControlCommand{
		Command: controlRosterModelPatch,
		Patch: map[string]any{
			"agent":     "duncan",
			"model":     "deepseek/deepseek-chat",
			"fallbacks": []any{"ollama/qwen3:8b"},
		},
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Store: store}, payload)
	if msg.Type != "roster.model.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	if cfg.Models.Primary != "deepseek/deepseek-chat" {
		t.Fatalf("primary model = %q", cfg.Models.Primary)
	}
	if len(cfg.Models.Fallback) != 1 || cfg.Models.Fallback[0] != "ollama/qwen3:8b" {
		t.Fatalf("fallbacks = %#v", cfg.Models.Fallback)
	}
}

func TestWebSocketControl_PluginCatalogInstallUsesCentralService(t *testing.T) {
	tmp := t.TempDir()
	testutil.SetHome(t, tmp)
	cfg := core.DefaultConfig()
	cfg.Plugins.Dir = filepath.Join(tmp, "plugins")
	sourceDir := filepath.Join(tmp, "source-plugin")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatalf("mkdir source plugin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "manifest.toml"), []byte("name = \"web-research\"\nversion = \"1.0.0\"\n"), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	reg := plugin.NewRegistry(nil, nil, plugin.PermissionPolicy{})
	payload, err := json.Marshal(ControlCommand{
		Command: controlPluginInstall,
		Patch: map[string]any{
			"request_id":  "r-plugin-install",
			"name":        "web-research",
			"source_path": sourceDir,
		},
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Plugins: reg}, payload)
	if msg.Type != "plugin.install.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-plugin-install" {
		t.Fatalf("request id = %v, want r-plugin-install", data["request_id"])
	}
	if _, err := os.Stat(filepath.Join(cfg.Plugins.Dir, "web-research", "manifest.toml")); err != nil {
		t.Fatalf("installed manifest missing: %v", err)
	}
}

func TestWebSocketControl_SkillsReloadUsesRuntimeCallback(t *testing.T) {
	called := false
	payload, err := json.Marshal(ControlCommand{
		Command: controlSkillsReload,
		Patch:   map[string]any{"request_id": "r-skills-reload"},
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{
		ReloadSkills: func(context.Context) error {
			called = true
			return nil
		},
	}, payload)
	if msg.Type != "skills.reload.response" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	if !called {
		t.Fatal("reload callback was not called")
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-skills-reload" {
		t.Fatalf("request id = %v, want r-skills-reload", data["request_id"])
	}
}

// TestWebSocketControl_ProvisionEmbedderRebindsAndReturnsTier proves the
// dashboard's provision button reaches the live reprovision through the
// websocket control seam (the dashboard runtime-blocks direct /api/ fetches) and
// gets the resulting tier back so it can report what the embedder activated to.
func TestWebSocketControl_ProvisionEmbedderRebindsAndReturnsTier(t *testing.T) {
	called := false
	payload, err := json.Marshal(ControlCommand{
		Command: controlProvisionEmbedder,
		Patch:   map[string]any{"request_id": "r-provision"},
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{
		ReprovisionEmbedder: func(context.Context) (llm.EmbeddingTier, error) {
			called = true
			return llm.EmbeddingTier{Mode: llm.EmbedModeProvider, Provider: "ollama", Model: "nomic-embed-text"}, nil
		},
	}, payload)
	if !called {
		t.Fatal("reprovision callback was not invoked")
	}
	if msg.Type != "models.provision-embedder.response" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-provision" {
		t.Fatalf("request id = %v, want r-provision", data["request_id"])
	}
	tier, ok := data["embedding"].(llm.EmbeddingTier)
	if !ok {
		t.Fatalf("embedding payload type = %T, want llm.EmbeddingTier", data["embedding"])
	}
	if tier.Mode != llm.EmbedModeProvider || tier.Model != "nomic-embed-text" {
		t.Fatalf("returned tier = %#v, want semantic nomic-embed-text", tier)
	}
}

// TestWebSocketControl_ProvisionEmbedderSurfacesError verifies a failed pull is
// surfaced as a control error (never silently swallowed) so the dashboard can
// tell the user provisioning failed instead of falsely reporting success.
func TestWebSocketControl_ProvisionEmbedderSurfacesError(t *testing.T) {
	payload, err := json.Marshal(ControlCommand{
		Command: controlProvisionEmbedder,
		Patch:   map[string]any{"request_id": "r-provision-fail"},
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{
		ReprovisionEmbedder: func(context.Context) (llm.EmbeddingTier, error) {
			return llm.EmbeddingTier{}, context.DeadlineExceeded
		},
	}, payload)
	if msg.Type != "models.provision-embedder.error" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["code"] != "provision_failed" {
		t.Fatalf("error code = %v, want provision_failed", data["code"])
	}
}

// TestWebSocketControl_ProvisionEmbedderUnavailable verifies the control reports
// unavailability honestly when no reprovision callback is wired.
func TestWebSocketControl_ProvisionEmbedderUnavailable(t *testing.T) {
	payload, err := json.Marshal(ControlCommand{
		Command: controlProvisionEmbedder,
		Patch:   map[string]any{"request_id": "r-provision-na"},
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{}, payload)
	if msg.Type != "models.provision-embedder.error" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	if msg.Data.(map[string]any)["code"] != "provision_unavailable" {
		t.Fatalf("error code = %v, want provision_unavailable", msg.Data.(map[string]any)["code"])
	}
}

func TestWebSocketControl_SkillInstallUsesCentralService(t *testing.T) {
	tmp := t.TempDir()
	testutil.SetHome(t, tmp)
	cfg := core.DefaultConfig()
	cfg.Skills.Directory = filepath.Join(tmp, "skills")
	store := testutil.TempStore(t)
	payload, err := json.Marshal(ControlCommand{
		Command: controlSkillInstall,
		Patch: map[string]any{
			"request_id": "r-skill-install",
			"name":       "web-research",
			"content":    "---\nname: web-research\ndescription: Web research\n---\n\nUse web search carefully.\n",
		},
	})
	if err != nil {
		t.Fatalf("marshal skill install: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Store: store}, payload)
	if msg.Type != "skill.install.response" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-skill-install" || data["status"] != "installed" || data["name"] != "web-research" {
		t.Fatalf("data = %#v", data)
	}
	path, _ := data["path"].(string)
	if path == "" {
		t.Fatalf("data missing path: %#v", data)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("installed skill file missing: %v", err)
	}
}

func TestWebSocketControl_SkillMutationsUseCentralService(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, description, source_path, content_hash, enabled, version, risk_level)
		 VALUES ('skill-1', 'web-research', 'instruction', 'old', '/tmp/web-research.md', 'hash', 0, '1.0.0', 'Caution')`); err != nil {
		t.Fatalf("seed skill: %v", err)
	}

	updatePayload, err := json.Marshal(ControlCommand{
		Command: controlSkillUpdate,
		Patch: map[string]any{
			"request_id":  "r-skill-update",
			"id":          "skill-1",
			"description": "new description",
			"risk_level":  "Safe",
		},
	})
	if err != nil {
		t.Fatalf("marshal skill update: %v", err)
	}
	updateMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, updatePayload)
	if updateMsg.Type != "skill.update.response" {
		t.Fatalf("update type = %q data=%#v", updateMsg.Type, updateMsg.Data)
	}

	activatePayload, err := json.Marshal(ControlCommand{
		Command: controlSkillActivate,
		Patch: map[string]any{
			"request_id": "r-skill-activate",
			"name":       "web-research",
		},
	})
	if err != nil {
		t.Fatalf("marshal skill activate: %v", err)
	}
	activateMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, activatePayload)
	if activateMsg.Type != "skill.activate.response" {
		t.Fatalf("activate type = %q data=%#v", activateMsg.Type, activateMsg.Data)
	}

	togglePayload, err := json.Marshal(ControlCommand{
		Command: controlSkillToggle,
		Patch: map[string]any{
			"request_id": "r-skill-toggle",
			"id":         "skill-1",
		},
	})
	if err != nil {
		t.Fatalf("marshal skill toggle: %v", err)
	}
	toggleMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, togglePayload)
	if toggleMsg.Type != "skill.toggle.response" {
		t.Fatalf("toggle type = %q data=%#v", toggleMsg.Type, toggleMsg.Data)
	}

	var description, riskLevel string
	var enabled int
	if err := store.QueryRowContext(context.Background(), `SELECT description, risk_level, enabled FROM skills WHERE id = 'skill-1'`).Scan(&description, &riskLevel, &enabled); err != nil {
		t.Fatalf("query skill: %v", err)
	}
	if description != "new description" || riskLevel != "Safe" || enabled != 0 {
		t.Fatalf("skill row = description:%q risk:%q enabled:%d", description, riskLevel, enabled)
	}

	deletePayload, err := json.Marshal(ControlCommand{
		Command: controlSkillDelete,
		Patch: map[string]any{
			"request_id": "r-skill-delete",
			"id":         "skill-1",
		},
	})
	if err != nil {
		t.Fatalf("marshal skill delete: %v", err)
	}
	deleteMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, deletePayload)
	if deleteMsg.Type != "skill.delete.response" {
		t.Fatalf("delete type = %q data=%#v", deleteMsg.Type, deleteMsg.Data)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM skills WHERE id = 'skill-1'`).Scan(&count); err != nil {
		t.Fatalf("count deleted skill: %v", err)
	}
	if count != 0 {
		t.Fatalf("skill row still exists, count=%d", count)
	}
}

func TestWebSocketControl_SkillSourceControlsUseConfinedSkillState(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Skills.Directory = filepath.Join(tmp, "skills")
	if err := os.MkdirAll(cfg.Skills.Directory, 0o755); err != nil {
		t.Fatalf("mkdir skills dir: %v", err)
	}
	sourcePath := filepath.Join(cfg.Skills.Directory, "web-research.md")
	initial := "---\nname: web-research\n---\n\nUse web search.\n"
	if err := os.WriteFile(sourcePath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write skill source: %v", err)
	}
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, description, source_path, content_hash, enabled, version, risk_level)
		 VALUES ('skill-source-1', 'web-research', 'instruction', 'old', ?, 'oldhash', 1, '1.0.0', 'Caution')`, sourcePath); err != nil {
		t.Fatalf("seed skill: %v", err)
	}

	readPayload, err := json.Marshal(ControlCommand{
		Command: controlSkillSourceRead,
		Patch: map[string]any{
			"request_id": "r-skill-source-read",
			"id":         "skill-source-1",
		},
	})
	if err != nil {
		t.Fatalf("marshal source read: %v", err)
	}
	readMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Store: store}, readPayload)
	if readMsg.Type != "skill.source.read.response" {
		t.Fatalf("read type = %q data=%#v", readMsg.Type, readMsg.Data)
	}
	readData := readMsg.Data.(map[string]any)
	if readData["content"] != initial {
		t.Fatalf("read content = %#v", readData["content"])
	}

	updated := "---\nname: web-research\n---\n\nUse web search carefully.\n"
	updatePayload, err := json.Marshal(ControlCommand{
		Command: controlSkillSourceUpdate,
		Patch: map[string]any{
			"request_id": "r-skill-source-update",
			"id":         "skill-source-1",
			"content":    updated,
		},
	})
	if err != nil {
		t.Fatalf("marshal source update: %v", err)
	}
	updateMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Store: store}, updatePayload)
	if updateMsg.Type != "skill.source.update.response" {
		t.Fatalf("update type = %q data=%#v", updateMsg.Type, updateMsg.Data)
	}
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read updated source: %v", err)
	}
	if string(data) != updated {
		t.Fatalf("updated source = %q", string(data))
	}
	var hash string
	if err := store.QueryRowContext(context.Background(), `SELECT content_hash FROM skills WHERE id = 'skill-source-1'`).Scan(&hash); err != nil {
		t.Fatalf("query content hash: %v", err)
	}
	if hash == "" || hash == "oldhash" {
		t.Fatalf("content hash was not refreshed: %q", hash)
	}
}
