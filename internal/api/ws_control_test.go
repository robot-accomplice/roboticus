package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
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
