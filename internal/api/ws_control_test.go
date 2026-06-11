package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/plugin"
	"roboticus/testutil"
)

func TestWebSocketControlAccessRequiresLoopbackWhenAPIKeyEmpty(t *testing.T) {
	if !websocketControlAccessAllowed("", "127.0.0.1:12345") {
		t.Fatal("empty API key should allow loopback websocket control")
	}
	if websocketControlAccessAllowed("", "203.0.113.10:12345") {
		t.Fatal("empty API key must reject non-loopback websocket control")
	}
}

func TestWebSocketOriginPatternsExcludeWildcardBindAddress(t *testing.T) {
	for _, pattern := range websocketOriginPatterns() {
		if pattern == "0.0.0.0:*" {
			t.Fatal("websocket origins must not include wildcard bind address")
		}
	}
}

func TestWebSocketControl_AgencyConfigPatchRequiresAuthorityConfirmation(t *testing.T) {
	writeDefaultConfigForWSControlTest(t)
	cfg := core.DefaultConfig()
	patch := map[string]any{
		"agency": map[string]any{
			"enabled":              true,
			"agency_level":         core.AgencyLevelAggressive,
			"autonomy_level":       core.AutonomyLevelNeverAsk,
			"cadence_minutes":      5,
			"max_concurrent_tasks": 4,
		},
	}
	payload, err := json.Marshal(ControlCommand{
		Command:       controlAgencyConfigPatch,
		Patch:         patch,
		ConfirmUnsafe: true,
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, payload)
	if msg.Type != "agency.config.confirmation_required" {
		t.Fatalf("message type = %q, want confirmation required", msg.Type)
	}
	if cfg.Agency.Enabled {
		t.Fatal("in-memory config mutated without authority confirmation")
	}
}

func TestWebSocketControl_AgencyConfigPatchUsesCentralConfigService(t *testing.T) {
	writeDefaultConfigForWSControlTest(t)
	cfg := core.DefaultConfig()
	applied := false
	patch := map[string]any{
		"agency": map[string]any{
			"enabled":                true,
			"agency_level":           core.AgencyLevelBalanced,
			"autonomy_level":         core.AutonomyLevelAskForWrites,
			"cadence_minutes":        30,
			"max_concurrent_tasks":   2,
			"allowed_scopes":         []string{"scheduler", "tasks"},
			"allowed_action_classes": []string{"observe", "summarize"},
			"notification_policy":    core.AgencyNotificationEveryAction,
		},
	}
	payload, err := json.Marshal(ControlCommand{
		Command:          controlAgencyConfigPatch,
		Patch:            patch,
		ConfirmAuthority: true,
		ConfirmationText: authorityConfirmation,
		ConfirmUnsafe:    true,
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{
		Config: &cfg,
		ApplyAgencyRuntimeConfig: func(ctx context.Context, agencyCfg core.AgencyConfig) (map[string]any, error) {
			applied = true
			if !agencyCfg.Enabled || agencyCfg.AgencyLevel != core.AgencyLevelBalanced {
				t.Fatalf("runtime apply received stale agency config: %#v", agencyCfg)
			}
			return map[string]any{
				"status":           "applied",
				"restart_required": false,
				"loop_active":      true,
			}, nil
		},
	}, payload)
	if msg.Type != "agency.config.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	if !applied {
		t.Fatal("agency config patch persisted config but did not invoke live runtime apply")
	}
	if !cfg.Agency.Enabled || cfg.Agency.AgencyLevel != core.AgencyLevelBalanced {
		t.Fatalf("in-memory config not refreshed: %#v", cfg.Agency)
	}
	data := msg.Data.(map[string]any)
	runtimeStatus, ok := data["runtime"].(map[string]any)
	if !ok {
		t.Fatalf("data missing runtime status: %#v", data)
	}
	if runtimeStatus["restart_required"] != false || runtimeStatus["loop_active"] != true {
		t.Fatalf("runtime status = %#v, want live apply without restart", runtimeStatus)
	}
	loaded, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatalf("load written config: %v", err)
	}
	if loaded.Agency.AutonomyLevel != core.AutonomyLevelAskForWrites {
		t.Fatalf("autonomy level = %q, want %q", loaded.Agency.AutonomyLevel, core.AutonomyLevelAskForWrites)
	}
}

func TestWebSocketControl_AgencyConfigPatchUsesEffectiveConfigPath(t *testing.T) {
	writeDefaultConfigForWSControlTest(t)
	cfg := core.DefaultConfig()
	isolatedConfigPath := filepath.Join(t.TempDir(), "roboticus.toml")
	writeDefaultConfigAtPathForWSControlTest(t, isolatedConfigPath)
	patch := map[string]any{
		"agency": map[string]any{
			"enabled":              true,
			"agency_level":         core.AgencyLevelConservative,
			"autonomy_level":       core.AutonomyLevelAskForWrites,
			"cadence_minutes":      15,
			"max_concurrent_tasks": 1,
		},
	}
	payload, err := json.Marshal(ControlCommand{
		Command:          controlAgencyConfigPatch,
		Patch:            patch,
		ConfirmAuthority: true,
		ConfirmationText: authorityConfirmation,
		ConfirmUnsafe:    true,
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{
		Config:     &cfg,
		ConfigPath: isolatedConfigPath,
		ApplyAgencyRuntimeConfig: func(ctx context.Context, agencyCfg core.AgencyConfig) (map[string]any, error) {
			return map[string]any{"status": "applied", "restart_required": false, "loop_active": true}, nil
		},
	}, payload)
	if msg.Type != "agency.config.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["path"] != isolatedConfigPath {
		t.Fatalf("config path = %q, want isolated path %q", data["path"], isolatedConfigPath)
	}
	loaded, err := core.LoadConfigFromFile(isolatedConfigPath)
	if err != nil {
		t.Fatalf("load isolated config: %v", err)
	}
	if loaded.Agency.AgencyLevel != core.AgencyLevelConservative {
		t.Fatalf("isolated agency level = %q", loaded.Agency.AgencyLevel)
	}
	defaultLoaded, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatalf("load default config: %v", err)
	}
	if defaultLoaded.Agency.Enabled {
		t.Fatal("default config mutated instead of explicit isolated config path")
	}
}

func TestWebSocketControl_AgencyConfigPatchPersistsAuthorityAudit(t *testing.T) {
	writeDefaultConfigForWSControlTest(t)
	cfg := core.DefaultConfig()
	store := testutil.TempStore(t)
	payload, err := json.Marshal(ControlCommand{
		Command: controlAgencyConfigPatch,
		Patch: map[string]any{
			"agency": map[string]any{
				"enabled":        true,
				"agency_level":   core.AgencyLevelBalanced,
				"autonomy_level": core.AutonomyLevelAskForWrites,
			},
		},
		ConfirmAuthority: true,
		ConfirmationText: authorityConfirmation,
		ConfirmUnsafe:    true,
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Store: store}, payload)
	if msg.Type != "agency.config.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}

	var raw string
	if err := store.QueryRowContext(context.Background(), `SELECT value FROM identity WHERE key = 'config_patch:latest'`).Scan(&raw); err != nil {
		t.Fatalf("query config audit: %v", err)
	}
	var audit map[string]any
	if err := json.Unmarshal([]byte(raw), &audit); err != nil {
		t.Fatalf("unmarshal audit: %v", err)
	}
	if audit["authority_mutation_allowed"] != true {
		t.Fatalf("authority audit = %#v, want authority_mutation_allowed=true", audit)
	}
	patch, ok := audit["patch"].(map[string]any)
	if !ok {
		t.Fatalf("audit patch = %T %#v", audit["patch"], audit["patch"])
	}
	if _, ok := patch["agency"]; !ok {
		t.Fatalf("audit patch missing agency section: %#v", audit)
	}
}

func TestWebSocketControl_ConfigPatchRejectsAuthorityMutation(t *testing.T) {
	writeDefaultConfigForWSControlTest(t)
	cfg := core.DefaultConfig()
	payload, err := json.Marshal(ControlCommand{
		Command: controlConfigPatch,
		Patch: map[string]any{
			"request_id": "r-config-authority",
			"agency": map[string]any{
				"enabled":        true,
				"agency_level":   core.AgencyLevelAggressive,
				"autonomy_level": core.AutonomyLevelNeverAsk,
			},
		},
		ConfirmUnsafe: true,
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, payload)
	if msg.Type != "config.patch.error" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-config-authority" || data["code"] != "authority_surface_required" {
		t.Fatalf("data = %#v, want request id and authority_surface_required", data)
	}
	if cfg.Agency.Enabled {
		t.Fatal("authority-bearing agency config mutated through generic config control")
	}
}

func TestWebSocketControl_ConfigPatchUsesCentralConfigService(t *testing.T) {
	writeDefaultConfigForWSControlTest(t)
	cfg := core.DefaultConfig()
	payload, err := json.Marshal(ControlCommand{
		Command: controlConfigPatch,
		Patch: map[string]any{
			"request_id": "r-config-patch",
			"models": map[string]any{
				"primary": "deepseek/deepseek-chat",
			},
		},
		ConfirmUnsafe: true,
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, payload)
	if msg.Type != "config.patch.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	if cfg.Models.Primary != "deepseek/deepseek-chat" {
		t.Fatalf("primary model = %q", cfg.Models.Primary)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-config-patch" {
		t.Fatalf("data = %#v, want request id", data)
	}
}

func TestWebSocketControl_ProviderKeySetDeleteUsesKeystore(t *testing.T) {
	tmp := t.TempDir()
	ks, err := core.OpenKeystore(core.KeystoreConfig{
		Path:       filepath.Join(tmp, "keystore.enc"),
		Passphrase: "test-passphrase",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	setPayload, err := json.Marshal(ControlCommand{
		Command: controlProviderKeySet,
		Patch: map[string]any{
			"request_id": "r-provider-set",
			"provider":   "Venice",
			"key":        "secret-value",
		},
	})
	if err != nil {
		t.Fatalf("marshal provider set: %v", err)
	}

	setMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Keystore: ks}, setPayload)
	if setMsg.Type != "provider.key.updated" {
		t.Fatalf("set type = %q, data = %#v", setMsg.Type, setMsg.Data)
	}
	if got, err := ks.Get("venice_api_key"); err != nil || got != "secret-value" {
		t.Fatalf("stored provider key = %q err=%v", got, err)
	}

	deletePayload, err := json.Marshal(ControlCommand{
		Command: controlProviderKeyDelete,
		Patch: map[string]any{
			"request_id": "r-provider-delete",
			"provider":   "venice",
		},
	})
	if err != nil {
		t.Fatalf("marshal provider delete: %v", err)
	}
	deleteMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Keystore: ks}, deletePayload)
	if deleteMsg.Type != "provider.key.updated" {
		t.Fatalf("delete type = %q, data = %#v", deleteMsg.Type, deleteMsg.Data)
	}
	if _, err := ks.Get("venice_api_key"); err == nil {
		t.Fatal("provider key still exists after delete")
	}
}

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
	t.Setenv("HOME", tmp)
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
	t.Setenv("HOME", tmp)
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

func TestWebSocketControl_SessionLifecycleUsesSharedProducers(t *testing.T) {
	store := testutil.TempStore(t)
	createPayload, err := json.Marshal(ControlCommand{
		Command: controlSessionsCreate,
		Patch: map[string]any{
			"request_id": "r-create",
			"agent_id":   "duncan",
			"scope":      "dashboard",
		},
	})
	if err != nil {
		t.Fatalf("marshal create: %v", err)
	}
	createMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, createPayload)
	if createMsg.Type != "sessions.create.response" {
		t.Fatalf("create type = %q data=%#v", createMsg.Type, createMsg.Data)
	}
	createData := createMsg.Data.(map[string]any)
	sessionID, _ := createData["session_id"].(string)
	if sessionID == "" || createData["request_id"] != "r-create" {
		t.Fatalf("create data = %#v", createData)
	}

	detailPayload, err := json.Marshal(ControlCommand{
		Command: controlSessionsDetail,
		Patch: map[string]any{
			"request_id": "r-detail",
			"session_id": sessionID,
		},
	})
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	detailMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, detailPayload)
	if detailMsg.Type != "sessions.detail.response" {
		t.Fatalf("detail type = %q data=%#v", detailMsg.Type, detailMsg.Data)
	}
	detailData := detailMsg.Data.(map[string]any)
	if detailData["request_id"] != "r-detail" || detailData["session"] == nil {
		t.Fatalf("detail data = %#v", detailData)
	}

	archivePayload, err := json.Marshal(ControlCommand{
		Command: controlSessionsArchive,
		Patch:   map[string]any{"session_id": sessionID},
	})
	if err != nil {
		t.Fatalf("marshal archive: %v", err)
	}
	archiveMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, archivePayload)
	if archiveMsg.Type != "sessions.archive.response" {
		t.Fatalf("archive type = %q data=%#v", archiveMsg.Type, archiveMsg.Data)
	}
}

func TestWebSocketControl_CronLifecycleUsesSharedProducers(t *testing.T) {
	store := testutil.TempStore(t)
	createPayload, err := json.Marshal(ControlCommand{
		Command: controlCronCreate,
		Patch: map[string]any{
			"request_id":    "r-cron-create",
			"name":          "daily-brief",
			"schedule_kind": "cron",
			"schedule_expr": "0 8 * * *",
			"agent_id":      "duncan",
			"payload_json":  `{"action":"agent_task","task":"brief me"}`,
		},
	})
	if err != nil {
		t.Fatalf("marshal cron create: %v", err)
	}
	createMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, createPayload)
	if createMsg.Type != "cron.create.response" {
		t.Fatalf("create type = %q data=%#v", createMsg.Type, createMsg.Data)
	}
	cronID, _ := createMsg.Data.(map[string]any)["id"].(string)
	if cronID == "" {
		t.Fatalf("create data missing id: %#v", createMsg.Data)
	}

	updatePayload, err := json.Marshal(ControlCommand{
		Command: controlCronUpdate,
		Patch: map[string]any{
			"request_id":    "r-cron-update",
			"id":            cronID,
			"name":          "daily-security-briefing",
			"schedule_kind": "cron",
			"schedule_expr": "0 9 * * *",
			"payload_json":  `{"action":"agent_task","task":"security brief"}`,
		},
	})
	if err != nil {
		t.Fatalf("marshal cron update: %v", err)
	}
	updateMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, updatePayload)
	if updateMsg.Type != "cron.update.response" {
		t.Fatalf("update type = %q data=%#v", updateMsg.Type, updateMsg.Data)
	}

	payload, err := cronstate.ReadJobs(context.Background(), store)
	if err != nil {
		t.Fatalf("read cron jobs: %v", err)
	}
	jobs := payload["jobs"].([]any)
	if len(jobs) != 1 || jobs[0].(map[string]any)["name"] != "daily-security-briefing" {
		t.Fatalf("cron jobs = %#v", jobs)
	}

	deletePayload, err := json.Marshal(ControlCommand{
		Command: controlCronDelete,
		Patch:   map[string]any{"request_id": "r-cron-delete", "id": cronID},
	})
	if err != nil {
		t.Fatalf("marshal cron delete: %v", err)
	}
	deleteMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, deletePayload)
	if deleteMsg.Type != "cron.delete.response" {
		t.Fatalf("delete type = %q data=%#v", deleteMsg.Type, deleteMsg.Data)
	}
}

func TestWebSocketControl_CronRunUsesWorkerLifecycle(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
		 VALUES ('cron-run', 'run me', 1, 'cron', '0 * * * *', 'agent1', '{"task":"run"}')`); err != nil {
		t.Fatalf("insert cron job: %v", err)
	}
	runner := &recordingRunner{outcome: &pipeline.Outcome{
		SessionID: "s-cron",
		MessageID: "m-cron",
		TurnID:    "t-cron",
		Content:   "ran",
		Model:     "test/model",
	}}
	runPayload, err := json.Marshal(ControlCommand{
		Command: controlCronRun,
		Patch:   map[string]any{"request_id": "r-cron-run", "id": "cron-run"},
	})
	if err != nil {
		t.Fatalf("marshal cron run: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, Pipeline: runner, AgentName: "Duncan"}, runPayload)
	if msg.Type != "cron.run.response" {
		t.Fatalf("run type = %q data=%#v", msg.Type, msg.Data)
	}
	if runner.cfg.ChannelLabel != "cron" {
		t.Fatalf("channel label = %q, want cron", runner.cfg.ChannelLabel)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-cron-run" || data["output_text"] != "ran" {
		t.Fatalf("run data = %#v", data)
	}
	var runCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM cron_runs WHERE job_id = 'cron-run'`).Scan(&runCount); err != nil {
		t.Fatalf("query cron runs: %v", err)
	}
	if runCount != 1 {
		t.Fatalf("cron run count = %d, want 1", runCount)
	}
}

func TestWebSocketControl_AgentMessageUsesDashboardPreset(t *testing.T) {
	runner := &recordingRunner{outcome: &pipeline.Outcome{
		SessionID: "s1",
		MessageID: "m1",
		Content:   "hello",
		Model:     "test/model",
	}}
	payload, err := json.Marshal(ControlCommand{
		Command: controlAgentMessageSend,
		Patch: map[string]any{
			"request_id": "r-send",
			"content":    "hello",
			"session_id": "s1",
			"agent_id":   "duncan",
		},
	})
	if err != nil {
		t.Fatalf("marshal send: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Pipeline: runner, AgentName: "Duncan"}, payload)
	if msg.Type != "agent.message.response" {
		t.Fatalf("message type = %q data=%#v", msg.Type, msg.Data)
	}
	if runner.cfg.ChannelLabel != "dashboard" {
		t.Fatalf("channel label = %q, want dashboard", runner.cfg.ChannelLabel)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-send" {
		t.Fatalf("response data = %#v", data)
	}
}

func TestWebSocketControl_AgentMessageCarriesMediaThroughPipeline(t *testing.T) {
	runner := &recordingRunner{outcome: &pipeline.Outcome{
		SessionID: "s1",
		MessageID: "m1",
		Content:   "described",
		Model:     "test/model",
	}}
	payload, err := json.Marshal(ControlCommand{
		Command: controlAgentMessageSend,
		Patch: map[string]any{
			"request_id": "r-send",
			"content":    "Describe this image.",
			"session_id": "s1",
			"agent_id":   "duncan",
			"media": []map[string]any{{
				"type":         "image",
				"filename":     "scene.jpg",
				"content_type": "image/jpeg",
				"data":         "aW1hZ2UtYnl0ZXM=",
			}},
		},
	})
	if err != nil {
		t.Fatalf("marshal send: %v", err)
	}
	cfg := core.DefaultConfig()
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, Pipeline: runner, AgentName: "Duncan"}, payload)
	if msg.Type != "agent.message.response" {
		t.Fatalf("message type = %q data=%#v", msg.Type, msg.Data)
	}
	if runner.input.Content != "Describe this image." {
		t.Fatalf("content = %q", runner.input.Content)
	}
	if len(runner.input.ContentParts) != 2 {
		t.Fatalf("content parts len = %d, want text + image", len(runner.input.ContentParts))
	}
	if runner.input.ContentParts[1].Type != "image_base64" || runner.input.ContentParts[1].Name != "scene.jpg" {
		t.Fatalf("image part = %#v", runner.input.ContentParts[1])
	}
}

func TestWebSocketReadLimitAllowsConfiguredMediaPayloads(t *testing.T) {
	cfg := core.DefaultConfig()
	got := websocketReadLimitBytes(&cfg)
	mediaBytes := cfg.Multimodal.MaxImageSizeBytes +
		cfg.Multimodal.MaxAudioSizeBytes +
		cfg.Multimodal.MaxVideoSizeBytes +
		cfg.Multimodal.MaxDocumentSizeBytes
	wantMin := int64(float64(mediaBytes)*base64ExpansionRatio) + websocketReadLimitOverheadBytes
	if got < wantMin {
		t.Fatalf("read limit = %d, want at least configured media payload budget %d", got, wantMin)
	}
}

func TestWebSocketControl_TurnFeedbackUsesSessionState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(), `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlTurnFeedback,
		Patch: map[string]any{
			"request_id": "r-feedback",
			"turn_id":    "t1",
			"session_id": "s1",
			"grade":      4,
			"comment":    "useful",
		},
	})
	if err != nil {
		t.Fatalf("marshal feedback: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "turn.feedback.response" {
		t.Fatalf("feedback type = %q data=%#v", msg.Type, msg.Data)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM turn_feedback WHERE turn_id = 't1' AND grade = 4 AND comment = 'useful'`).Scan(&count); err != nil {
		t.Fatalf("query feedback: %v", err)
	}
	if count != 1 {
		t.Fatalf("feedback count = %d, want 1", count)
	}
}

func TestWebSocketControl_TurnAnalyzeUsesTurnState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 'test/model', 100, 50, 0.01)`); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlTurnAnalyze,
		Patch:   map[string]any{"request_id": "r-analyze", "turn_id": "t1"},
	})
	if err != nil {
		t.Fatalf("marshal analyze: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "turn.analyze.response" {
		t.Fatalf("analyze type = %q data=%#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-analyze" {
		t.Fatalf("analyze data = %#v", data)
	}
	if data["turn_id"] != "t1" {
		t.Fatalf("turn id = %#v, want t1", data["turn_id"])
	}
}

func TestWebSocketControl_TurnDetailUsesTurnState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 'test/model', 5001, 25, 0.01)`); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO context_snapshots (turn_id, complexity_level, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, model)
		 VALUES ('t1', 'L1', 4096, 100, 200, 300, 4, 'test/model')`); err != nil {
		t.Fatalf("insert context snapshot: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, created_at)
		 VALUES ('tc1', 't1', 'read_file', '{}', 'ok', 'success', 7, datetime('now'))`); err != nil {
		t.Fatalf("insert tool call: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json)
		 VALUES ('ms1', 't1', 's1', 'a1', 'web', 'test/model', 'routed', 'test/model', 'hello', '["test/model"]')`); err != nil {
		t.Fatalf("insert model selection: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlTurnDetail,
		Patch:   map[string]any{"request_id": "r-detail", "turn_id": "t1"},
	})
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "turn.detail.response" {
		t.Fatalf("detail type = %q data=%#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-detail" || data["turn_id"] != "t1" {
		t.Fatalf("detail data = %#v", data)
	}
	if data["context"] == nil || data["tools"] == nil || data["tips"] == nil || data["model_selection"] == nil {
		t.Fatalf("detail missing expected sections: %#v", data)
	}
}

func TestWebSocketControl_RecommendationsGenerateUsesStatsState(t *testing.T) {
	store := testutil.TempStore(t)
	payload, err := json.Marshal(ControlCommand{
		Command: controlRecommendations,
		Patch:   map[string]any{"request_id": "r-rec", "period": "7d"},
	})
	if err != nil {
		t.Fatalf("marshal recommendations: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "recommendations.generate.response" {
		t.Fatalf("recommendations type = %q data=%#v", msg.Type, msg.Data)
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-rec" {
		t.Fatalf("recommendations data = %#v", data)
	}
	if data["analysis_generated_at"] == "" || data["message"] == "" {
		t.Fatalf("recommendations generation missing visible analysis data: %#v", data)
	}
	if _, ok := data["actions"].([]any); !ok {
		t.Fatalf("actions = %#v, want array", data["actions"])
	}
}

func TestWebSocketControl_ServiceTaskTransitionUsesWalletState(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO service_requests (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at)
		 VALUES ('svc1', 'token-swap', 'user', '{}', 'pending', 1.25, 'USDC', '0xabc', datetime('now', '+1 hour'))`); err != nil {
		t.Fatalf("seed service request: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlServiceTask,
		Patch:   map[string]any{"request_id": "r-service", "id": "svc1", "status": "in_progress"},
	})
	if err != nil {
		t.Fatalf("marshal service transition: %v", err)
	}
	bus := NewEventBus(1)
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store, Bus: bus}, payload)
	if msg.Type != "service_task.transition.response" {
		t.Fatalf("service transition type = %q data=%#v", msg.Type, msg.Data)
	}
	select {
	case raw := <-events:
		var event map[string]any
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatalf("unmarshal services event: %v", err)
		}
		if event["type"] != TopicServices+".changed" {
			t.Fatalf("event type = %v, want %s.changed", event["type"], TopicServices)
		}
	case <-time.After(time.Second):
		t.Fatal("service transition did not notify services topic")
	}
	var status string
	if err := store.QueryRowContext(context.Background(), `SELECT status FROM service_requests WHERE id = 'svc1'`).Scan(&status); err != nil {
		t.Fatalf("query service status: %v", err)
	}
	if status != "in_progress" {
		t.Fatalf("service status = %q, want in_progress", status)
	}
	snapshots := BuildTopicSnapshots(&AppState{Store: store})
	services := snapshots[TopicServices]().(map[string]any)
	swaps := services["swaps"].(map[string]any)
	tasks := swaps["swap_tasks"].([]map[string]any)
	if len(tasks) != 1 || tasks[0]["status"] != "in_progress" {
		t.Fatalf("refreshed service snapshot tasks = %#v, want in_progress", tasks)
	}
}

func TestWebSocketControl_ServiceTaskTransitionPersistsEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO service_requests (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at)
		 VALUES ('svc-evidence', 'token-swap', 'user', '{}', 'pending', 1.25, 'USDC', '0xabc', datetime('now', '+1 hour'))`); err != nil {
		t.Fatalf("seed service request: %v", err)
	}
	payload, err := json.Marshal(ControlCommand{
		Command: controlServiceTask,
		Patch: map[string]any{
			"id":              "svc-evidence",
			"status":          "payment_verified",
			"payment_tx_hash": "0xabc123",
		},
	})
	if err != nil {
		t.Fatalf("marshal service transition: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Store: store}, payload)
	if msg.Type != "service_task.transition.response" {
		t.Fatalf("service transition type = %q data=%#v", msg.Type, msg.Data)
	}
	var status, txHash, verifiedAt string
	if err := store.QueryRowContext(context.Background(), `SELECT status, COALESCE(payment_tx_hash, ''), COALESCE(payment_verified_at, '') FROM service_requests WHERE id = 'svc-evidence'`).Scan(&status, &txHash, &verifiedAt); err != nil {
		t.Fatalf("query service evidence: %v", err)
	}
	if status != "payment_verified" || txHash != "0xabc123" || verifiedAt == "" {
		t.Fatalf("service evidence = status:%q tx:%q verified:%q", status, txHash, verifiedAt)
	}
}

type recordingRunner struct {
	cfg     pipeline.Config
	input   pipeline.Input
	outcome *pipeline.Outcome
}

func (r *recordingRunner) Run(_ context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.cfg = cfg
	r.input = input
	return r.outcome, nil
}

func writeDefaultConfigForWSControlTest(t *testing.T) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	path := core.ConfigFilePath()
	writeDefaultConfigAtPathForWSControlTest(t, path)
}

func writeDefaultConfigAtPathForWSControlTest(t *testing.T, path string) {
	t.Helper()
	cfg := core.DefaultConfig()
	body, err := core.MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}
