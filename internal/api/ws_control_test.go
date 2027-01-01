package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

func TestWebSocketControlAccessRequiresLoopbackWhenAPIKeyEmpty(t *testing.T) {
	if !DecideAccess(AccessRequest{Surface: AccessSurfaceWebSocket, RemoteAddr: "127.0.0.1:12345"}).Allowed {
		t.Fatal("empty API key should allow loopback websocket control")
	}
	if DecideAccess(AccessRequest{Surface: AccessSurfaceWebSocket, RemoteAddr: "203.0.113.10:12345"}).Allowed {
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
	holder := core.NewConfigHolder(&cfg)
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
		Config:       &cfg,
		ConfigHolder: holder,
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
	cur := holder.Current()
	if cur == nil || !cur.Agency.Enabled || cur.Agency.AgencyLevel != core.AgencyLevelBalanced {
		t.Fatalf("in-memory config snapshot not refreshed: %#v", cur)
	}
	if cfg.Agency.Enabled {
		t.Fatal("boot-time config struct was mutated in place instead of publishing a new snapshot")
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

	holder := core.NewConfigHolder(&cfg)
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg, ConfigHolder: holder}, payload)
	if msg.Type != "config.patch.updated" {
		t.Fatalf("message type = %q, data = %#v", msg.Type, msg.Data)
	}
	cur := holder.Current()
	if cur == nil || cur.Models.Primary != "deepseek/deepseek-chat" {
		t.Fatalf("primary model = %q", cur.Models.Primary)
	}
	if cfg.Models.Primary == "deepseek/deepseek-chat" {
		t.Fatal("boot-time config struct was mutated in place instead of publishing a new snapshot")
	}
	data := msg.Data.(map[string]any)
	if data["request_id"] != "r-config-patch" {
		t.Fatalf("data = %#v, want request id", data)
	}
}

func TestWebSocketControl_ProviderKeySetDeleteUsesKeystore(t *testing.T) {
	tmp := t.TempDir()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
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

// TestWebSocketControl_WalletKeyImport pins the security contract of the BYO
// self-custody import: a valid key imports and the response carries ONLY the
// derived address (never the key); a missing key and a locked keystore fail loud
// without touching the key. The no-echo assertion guards against a future refactor
// leaking the private key into the WS response.
func TestWebSocketControl_WalletKeyImport(t *testing.T) {
	tmp := t.TempDir()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(tmp, "keystore.enc"),
		Passphrase: "test-passphrase",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	cfg := core.DefaultConfig()
	cfg.Wallet.Path = filepath.Join(tmp, "wallet.key")

	const privKey = "0x1111111111111111111111111111111111111111111111111111111111111111"
	const keyBody = "1111111111111111111111111111111111111111111111111111111111111111"
	payload, err := json.Marshal(ControlCommand{
		Command: controlWalletKeyImport,
		Patch:   map[string]any{"request_id": "r-wallet-import", "key": privKey},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Keystore: ks, Config: &cfg}, payload)
	if msg.Type != "wallet.key.updated" {
		t.Fatalf("type = %q, data = %#v", msg.Type, msg.Data)
	}
	data, _ := msg.Data.(map[string]any)
	if data == nil || data["status"] != "imported" || data["address"] == nil || data["address"] == "" {
		t.Fatalf("expected imported status + address, got %#v", msg.Data)
	}
	// SECURITY: the private key must never appear in the serialized response.
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if strings.Contains(string(raw), keyBody) {
		t.Fatal("private key leaked into the wallet.key.import response")
	}

	// Missing key -> fail loud, no import.
	noKey, _ := json.Marshal(ControlCommand{Command: controlWalletKeyImport, Patch: map[string]any{"request_id": "r2"}})
	if m := handleWebSocketControl(context.Background(), WSHandlerDeps{Keystore: ks, Config: &cfg}, noKey); m.Type != "wallet.key.error" {
		t.Fatalf("missing key: type = %q, want wallet.key.error", m.Type)
	}

	// Locked keystore -> fail loud (must never reach the import).
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	locked, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(tmp, "locked.enc")})
	if err != nil {
		t.Fatalf("open locked keystore: %v", err)
	}
	if locked.IsUnlocked() {
		t.Skip("keystore unexpectedly unlocked (ROBOTICUS_MASTER_KEY set in env)")
	}
	cfg2 := core.DefaultConfig()
	cfg2.Wallet.Path = filepath.Join(tmp, "wallet2.key")
	lockedPayload, _ := json.Marshal(ControlCommand{Command: controlWalletKeyImport, Patch: map[string]any{"request_id": "r3", "key": privKey}})
	if m := handleWebSocketControl(context.Background(), WSHandlerDeps{Keystore: locked, Config: &cfg2}, lockedPayload); m.Type != "wallet.key.error" {
		t.Fatalf("locked keystore: type = %q, want wallet.key.error", m.Type)
	}
	if _, statErr := os.Stat(cfg2.Wallet.Path); statErr == nil {
		t.Fatal("locked keystore import wrote a wallet file — must not touch the key")
	}
}
