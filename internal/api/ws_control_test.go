package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/plugin"
	"roboticus/testutil"
)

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

	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, payload)
	if msg.Type != "agency.config.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	if !cfg.Agency.Enabled || cfg.Agency.AgencyLevel != core.AgencyLevelBalanced {
		t.Fatalf("in-memory config not refreshed: %#v", cfg.Agency)
	}
	loaded, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatalf("load written config: %v", err)
	}
	if loaded.Agency.AutonomyLevel != core.AutonomyLevelAskForWrites {
		t.Fatalf("autonomy level = %q, want %q", loaded.Agency.AutonomyLevel, core.AutonomyLevelAskForWrites)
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
	if _, err := os.Stat(filepath.Join(cfg.Plugins.Dir, "web-research", "manifest.toml")); err != nil {
		t.Fatalf("installed manifest missing: %v", err)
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
	cfg := core.DefaultConfig()
	body, err := core.MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	path := core.ConfigFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}
