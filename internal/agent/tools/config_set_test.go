package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/testutil"
)

// set_config writes a SAFE operational key through the validated core path: the value is
// coerced to its config type, validated, persisted, and reloadable.
func TestConfigSetTool_SetsSafeKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	core.SetConfigFilePathOverride(path)
	defer core.SetConfigFilePathOverride("")

	store := testutil.TempStore(t)
	tool := NewConfigSetTool(store)

	res, err := tool.Execute(context.Background(), `{"key":"context_budget.slow_route_budget","value":"8192"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res.Output, "Set context_budget.slow_route_budget") {
		t.Fatalf("expected success output, got: %q", res.Output)
	}
	cfg, err := core.LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if cfg.ContextBudget.SlowRouteBudget != 8192 {
		t.Errorf("persisted SlowRouteBudget = %d, want 8192 (int coercion + write)", cfg.ContextBudget.SlowRouteBudget)
	}
}

// The fund/secret/authority sections are refused outright — they stay operator-CLI-only,
// preserving the absence-of-capability guarantee. Refusal is a Result, not an error, and
// writes nothing (store nil proves no write path is reached).
func TestConfigSetTool_RefusesProtectedSections(t *testing.T) {
	tool := NewConfigSetTool(nil)
	for _, key := range []string{"wallet.address", "security.operator_sender_ids", "a2a.enabled", "server.port", "approvals.blocked_tools"} {
		res, err := tool.Execute(context.Background(), `{"key":"`+key+`","value":"x"}`, nil)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", key, err)
		}
		if !strings.Contains(strings.ToLower(res.Output), "refused") {
			t.Errorf("%s must be refused, got: %q", key, res.Output)
		}
	}
}

// Financial sections must be refused at the agent surface: treasury (autonomous-spend
// caps) and yield (pool_address is a live fund-destination the wallet supplies USDC to).
// If the agent could set these, prompt injection could raise/remove the spend backstop or
// redirect funds to an attacker address — exactly the fund-safety-by-absence guarantee the
// tool documents. WHY this test: these were missing from the blocklist (v1.4.0 ABORT
// finding); a passing test here is the recorded proof the fund surface stays operator-only.
func TestConfigSetTool_RefusesFinancialSections(t *testing.T) {
	tool := NewConfigSetTool(nil)
	for _, key := range []string{"treasury.daily_cap", "treasury.per_payment_cap", "yield.pool_address", "yield.protocol"} {
		res, err := tool.Execute(context.Background(), `{"key":"`+key+`","value":"1000000"}`, nil)
		if err != nil {
			t.Fatalf("%s: reached the write path instead of being refused at the section gate: %v", key, err)
		}
		if !strings.Contains(strings.ToLower(res.Output), "refused") {
			t.Errorf("%s must be refused (fund-moving section stays operator-only), got: %q", key, res.Output)
		}
	}
}

// An unknown top-level section (e.g. a case/whitespace/homoglyph variant of a real
// one) must report an honest "no change", never a misleading "validated" success —
// the phantom key is silently discarded by the typed unmarshal, so a "Set X = Y" reply
// would lie about a write that did not happen (fund-adjacent Rule-13 fail-loud gap).
func TestConfigSetTool_UnknownSectionReportsNoChange(t *testing.T) {
	tool := NewConfigSetTool(nil)
	for _, key := range []string{"Treasury.daily_cap", "notasection.x", "MECHANIC.foo", "MODELS.primary"} {
		res, err := tool.Execute(context.Background(), `{"key":"`+key+`","value":"x"}`, nil)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", key, err)
		}
		low := strings.ToLower(res.Output)
		if !strings.Contains(low, "no change") || !strings.Contains(low, "not a known config section") {
			t.Errorf("%s must report no-change for an unknown section, got: %q", key, res.Output)
		}
		if strings.Contains(low, "validated") {
			t.Errorf("%s must NOT claim a validated write for an unknown section, got: %q", key, res.Output)
		}
	}
}

// A dotted key into a map-typed section (providers) is refused, not written — a bare-leaf
// patch would replace the whole map and destroy the other providers. And a fail-open
// security toggle is refused. Both fail loud with store nil (no write path reached).
func TestConfigSetTool_RefusesMapSectionAndFailOpenToggle(t *testing.T) {
	tool := NewConfigSetTool(nil)

	res, err := tool.Execute(context.Background(), `{"key":"providers.deepseek.tier","value":"cheap"}`, nil)
	if err != nil {
		t.Fatalf("providers: unexpected error: %v", err)
	}
	if !strings.Contains(strings.ToLower(res.Output), "refused") || !strings.Contains(res.Output, "whole section") {
		t.Errorf("map-typed provider key must be refused to avoid wiping siblings, got: %q", res.Output)
	}

	res, err = tool.Execute(context.Background(), `{"key":"channels.whatsapp.allow_unsigned_webhooks","value":"true"}`, nil)
	if err != nil {
		t.Fatalf("toggle: unexpected error: %v", err)
	}
	if !strings.Contains(strings.ToLower(res.Output), "refused") || !strings.Contains(res.Output, "fail-open") {
		t.Errorf("fail-open security toggle must be refused, got: %q", res.Output)
	}
}

func TestCoerceConfigValue(t *testing.T) {
	if v := coerceConfigValue("8192"); v != int64(8192) {
		t.Errorf("int coercion = %#v, want int64(8192)", v)
	}
	if v := coerceConfigValue("true"); v != true {
		t.Errorf("bool coercion = %#v, want true", v)
	}
	if v := coerceConfigValue("0.6"); v != 0.6 {
		t.Errorf("float coercion = %#v, want 0.6", v)
	}
	if v := coerceConfigValue("qwen2.5-7b"); v != "qwen2.5-7b" {
		t.Errorf("string passthrough = %#v", v)
	}
}

func TestBuildNested(t *testing.T) {
	got := buildNested([]string{"a", "b"}, 5)
	outer, ok := got.(map[string]any)
	if !ok || outer["a"] == nil {
		t.Fatalf("buildNested outer = %#v", got)
	}
	inner, ok := outer["a"].(map[string]any)
	if !ok || inner["b"] != 5 {
		t.Fatalf("buildNested inner = %#v", outer["a"])
	}
}
