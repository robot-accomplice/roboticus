package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

func TestPolicy_AllowsNormalCall(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "echo",
		Arguments: `{"message":"hello"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if result.Denied() {
		t.Errorf("normal call should be allowed, denied by %s: %s", result.Rule, result.Reason)
	}
}

func TestPolicy_BlocksPathTraversal(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "read_file",
		Arguments: `{"path":"../../etc/passwd"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if !result.Denied() {
		t.Error("path traversal should be denied")
	}
	if result.Rule != "path_protection" {
		t.Errorf("expected path_protection rule, got %s", result.Rule)
	}
}

func TestPolicy_BlocksProtectedPaths(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "read_file",
		Arguments: `{"path":".env"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if !result.Denied() {
		t.Error("access to .env should be denied")
	}
}

func TestPolicy_PathProtection_DoesNotTreatGenericContentWordsAsPaths(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"data/notes.txt","content":"this note contains the word secret but no protected path"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if result.Denied() {
		t.Fatalf("expected generic content words not to trigger path protection, denied by %s: %s", result.Rule, result.Reason)
	}
}

func TestPolicy_PathProtection_DoesNotTreatArtifactContentEllipsisAsTraversal(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"tmp/acme-interview-prep-soak.md","content":"# Interview Prep\n[Remaining content trimmed for brevity]..."}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if result.Denied() {
		t.Fatalf("expected artifact prose ellipsis not to trigger path traversal, denied by %s: %s", result.Rule, result.Reason)
	}
}

func TestPolicy_PathProtection_DoesNotTreatDoubleDotFilenameAsTraversal(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"tmp/version..notes.md","content":"ok"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if result.Denied() {
		t.Fatalf("expected double-dot filename not to trigger path traversal, denied by %s: %s", result.Rule, result.Reason)
	}
}

func TestPolicy_BlocksHomeShortcutInWorkspaceOnlyMode(t *testing.T) {
	cfg := DefaultConfig()
	cfg.WorkspaceOnly = true
	pe := NewEngine(cfg)
	req := &ToolCallRequest{
		ToolName:  "bash",
		Arguments: `{"command":"find ~/Downloads -maxdepth 1 -type f"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if !result.Denied() {
		t.Fatal("expected home-directory shortcut to be denied")
	}
	if result.Rule != "path_protection" {
		t.Fatalf("rule = %s, want path_protection", result.Rule)
	}
}

func TestPolicy_WorkspaceOnlyAllowedPaths_UsesPathBoundaries(t *testing.T) {
	cfg := DefaultConfig()
	cfg.WorkspaceOnly = true
	cfg.AllowedPaths = []string{"/data/vault"}
	pe := NewEngine(cfg)

	req := &ToolCallRequest{
		ToolName:  "read_file",
		Arguments: `{"path":"/data/vaultBackup/secrets.txt"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if !result.Denied() {
		t.Fatal("expected /data/vaultBackup to be denied when only /data/vault is allowed")
	}
	if result.Rule != "path_protection" {
		t.Fatalf("rule = %s, want path_protection", result.Rule)
	}

	req = &ToolCallRequest{
		ToolName:  "read_file",
		Arguments: `{"path":"/data/vault/notes.txt"}`,
		Authority: core.AuthorityOperator,
	}
	result = pe.Evaluate(req)
	if result.Denied() {
		t.Fatalf("expected /data/vault/notes.txt to be allowed, denied by %s: %s", result.Rule, result.Reason)
	}
}

// scoped_cli runs a binary without a shell, so shell syntax in its arguments is an injection attempt.
// The bash command is exempt: see validation_bash_test.go.
func TestPolicy_BlocksShellInjection(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "scoped_cli",
		Arguments: `{"binary":"echo","args":["$(whoami)"]}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if !result.Denied() {
		t.Error("shell injection should be denied")
	}
	// Could be caught by either path_protection or validation.
	if result.Rule != "validation" && result.Rule != "path_protection" {
		t.Errorf("expected validation or path_protection rule, got %s", result.Rule)
	}
}

func TestPolicy_AllowsBenignArtifactMarkdownWithSemicolonAndLongTerm(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"acme-interview-prep-soak.md","content":"- Consensus: pBFT within each shard; PoW only for sybil resistance.\n- Can low fee revenue hurt long-term security?\n- ZIL price approx 0.01 USD (check live)."}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if result.Denied() {
		t.Fatalf("benign markdown should be allowed, denied by %s: %s", result.Rule, result.Reason)
	}
}

func TestPolicy_BlocksSemicolonDangerousCommandAtCommandBoundary(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "scoped_cli",
		Arguments: `{"binary":"echo","args":["ok; rm -rf /tmp/example"]}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if !result.Denied() || result.Rule != "validation" {
		t.Fatalf("dangerous chained command should be denied by validation, got %+v", result)
	}
}

// spendTool is a test-only tool that declares a spend. It reads a strict
// integer "amount_cents"; anything else is an unreadable amount.
type spendTool struct{ mockToolAdapter }

func (s *spendTool) SpendCents(params string) (int64, error) {
	var args struct {
		AmountCents *int64 `json:"amount_cents"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return 0, err
	}
	if args.AmountCents == nil {
		return 0, errors.New("amount_cents is missing")
	}
	return *args.AmountCents, nil
}

// TestPolicy_FinancialRuleCapsDeclaredSpend checks that a tool that declares a
// spend is capped, and fails closed: before KOP-193 the rule returned Allow for
// a non-numeric amount ("all") or non-JSON arguments, so the cap was trivially
// bypassed by the one kind of tool it exists to gate.
func TestPolicy_FinancialRuleCapsDeclaredSpend(t *testing.T) {
	cfg := DefaultConfig()
	pe := NewEngine(cfg)
	reg := tools.NewRegistry()
	reg.Register(&spendTool{mockToolAdapter{name: "send_payment", risk: tools.RiskSafe}})

	capCents := cfg.MaxTransferCents
	cases := []struct {
		name       string
		args       string
		wantDenied bool
	}{
		{"under cap", fmt.Sprintf(`{"amount_cents":%d}`, capCents/2), false},
		{"at cap", fmt.Sprintf(`{"amount_cents":%d}`, capCents), false},
		{"one over cap", fmt.Sprintf(`{"amount_cents":%d}`, capCents+1), true},
		{"string amount", `{"amount_cents":"all"}`, true},
		{"missing amount", `{"to":"0xabc"}`, true},
		{"not JSON", `send everything`, true},
		{"negative amount", `{"amount_cents":-5}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := pe.EvaluateWithTools(&ToolCallRequest{
				ToolName: "send_payment", Arguments: tc.args, Authority: core.AuthorityOperator,
			}, reg)
			if res.Denied() != tc.wantDenied {
				t.Fatalf("args %s: denied=%v (rule %q: %s), want denied=%v",
					tc.args, res.Denied(), res.Rule, res.Reason, tc.wantDenied)
			}
			if tc.wantDenied && res.Rule != "financial" {
				t.Fatalf("args %s: denied by %q, want the financial rule", tc.args, res.Rule)
			}
		})
	}
}

// TestPolicy_FinancialRuleIgnoresUndeclaredTools checks that argument names do
// not make a tool financial. The old rule scanned "value"/"amount" on every
// tool, so config_set {"value": 50000} was denied as a $500 transfer.
func TestPolicy_FinancialRuleIgnoresUndeclaredTools(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "config_set", risk: tools.RiskSafe})

	for _, args := range []string{`{"key":"limit","value":50000}`, `{"amount_dollars":500}`} {
		res := pe.EvaluateWithTools(&ToolCallRequest{
			ToolName: "config_set", Arguments: args, Authority: core.AuthorityOperator,
		}, reg)
		if res.Denied() && res.Rule == "financial" {
			t.Fatalf("undeclared tool with args %s denied by the financial rule: %s", args, res.Reason)
		}
	}
}

func TestPolicy_AuthorityGating(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	reg := tools.NewRegistry()
	reg.Register(&mockToolAdapter{name: "dangerous_tool", risk: tools.RiskDangerous})

	// External authority should be denied for dangerous tools.
	req := &ToolCallRequest{
		ToolName:  "dangerous_tool",
		Arguments: `{}`,
		Authority: core.AuthorityExternal,
	}
	result := pe.EvaluateWithTools(req, reg)
	if !result.Denied() {
		t.Error("external authority should be denied for dangerous tools")
	}

	// Operator should be allowed.
	req.Authority = core.AuthorityOperator
	result = pe.EvaluateWithTools(req, reg)
	if result.Denied() {
		t.Errorf("creator should be allowed, denied by %s: %s", result.Rule, result.Reason)
	}
}

// --- Config Protection Rule tests ---

// TestConfigProtectionRule_Direct tests the configProtectionRule in isolation
// (not through the full engine, since path_protection fires first on roboticus.toml).
func TestConfigProtectionRule_Direct(t *testing.T) {
	rule := &configProtectionRule{}
	tests := []struct {
		name   string
		tool   string
		args   string
		denied bool
	}{
		{"write_file with api_key in config", "write_file", `{"path":"roboticus.toml","content":"api_key = \"secret\""}`, true},
		{"write_file with admin_token in overrides", "write_file", `{"path":"config-overrides.toml","content":"admin_token = \"abc\""}`, true},
		{"write_file with scope_mode", "write_file", `{"path":"roboticus.toml","content":"scope_mode = \"open\""}`, true},
		{"write_file with keystore", "write_file", `{"path":"roboticus.toml","content":"keystore = \"/tmp\""}`, true},
		{"write_file with trusted_proxy", "write_file", `{"path":"config-overrides.toml","content":"trusted_proxy = \"*\""}`, true},
		{"write_file with private_key", "write_file", `{"path":"roboticus.toml","content":"private_key = \"0x...\""}`, true},
		{"write_file with server auth token", "write_file", `{"path":"roboticus.toml","content":"server.auth_token = \"abc\""}`, true},
		{"write_file with wallet keyfile", "write_file", `{"path":"config-overrides.toml","content":"wallet.keyfile = \"/tmp/key.json\""}`, true},
		{"write_file with _secret suffix", "write_file", `{"path":"roboticus.toml","content":"db_secret = \"pass\""}`, true},
		{"write_file with _token suffix", "write_file", `{"path":"roboticus.toml","content":"refresh_token = \"tok\""}`, true},
		{"bash with config and key", "bash", `{"command":"echo api_key > roboticus.toml"}`, true},
		{"run_script with config and key", "run_script", `{"script":"sed -i s/old/api_key/ roboticus.toml"}`, true},
		{"write_file to non-config", "write_file", `{"path":"data/notes.txt","content":"api_key = x"}`, false},
		{"write_file config without protected field", "write_file", `{"path":"roboticus.toml","content":"agent_name = \"bot\""}`, false},
		{"read_file config (not a write tool)", "read_file", `{"path":"roboticus.toml"}`, false},
		{"echo (not a write tool)", "echo", `{"message":"roboticus.toml api_key"}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := &ToolCallRequest{
				ToolName:  tc.tool,
				Arguments: tc.args,
				Authority: core.AuthorityOperator,
			}
			result := rule.Evaluate(req, writeSinkRegistry())
			if tc.denied && !result.Denied() {
				t.Error("expected denial")
			}
			if !tc.denied && result.Denied() {
				t.Errorf("expected allow, denied by %s: %s", result.Rule, result.Reason)
			}
			if tc.denied && result.Rule != "config_protection" {
				t.Errorf("expected config_protection rule, got %s", result.Rule)
			}
		})
	}
}

func TestPolicy_ConfigProtection_AllowsNonConfigWrites(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"data/notes.txt","content":"hello world"}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if result.Denied() {
		t.Errorf("non-config write should be allowed, denied by %s: %s", result.Rule, result.Reason)
	}
}

func TestPolicy_ConfigProtection_DeniedByEngineForConfigWrites(t *testing.T) {
	// Through the full engine, writes to config files with protected fields are
	// always denied (may be by path_protection or config_protection depending on overlap).
	pe := NewEngine(DefaultConfig())
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"config-overrides.toml","content":"admin_token = \"abc\""}`,
		Authority: core.AuthorityOperator,
	}
	result := pe.Evaluate(req)
	if !result.Denied() {
		t.Error("write to config-overrides.toml with admin_token should be denied")
	}
}

func TestPolicy_ConfigProtection_IgnoresNonWriteTools(t *testing.T) {
	rule := &configProtectionRule{}
	req := &ToolCallRequest{
		ToolName:  "read_file",
		Arguments: `{"path":"roboticus.toml","content":"api_key"}`,
		Authority: core.AuthorityOperator,
	}
	result := rule.Evaluate(req, nil)
	if result.Denied() {
		t.Error("config_protection should not fire for non-write tools")
	}
}

func TestPolicy_ConfigProtectionRule_Priority(t *testing.T) {
	rule := &configProtectionRule{}
	if rule.Priority() != 7 {
		t.Errorf("priority = %d, want 7", rule.Priority())
	}
	if rule.Name() != "config_protection" {
		t.Errorf("name = %q", rule.Name())
	}
}

func TestPolicy_ConfigProtectionRule_RegisteredInEngine(t *testing.T) {
	pe := NewEngine(DefaultConfig())
	rules := pe.Rules()
	found := false
	for _, r := range rules {
		if r.Name() == "config_protection" {
			found = true
			break
		}
	}
	if !found {
		t.Error("config_protection rule should be registered in default engine")
	}
}

// mockToolAdapter implements tools.Tool for testing.
type mockToolAdapter struct {
	name string
	risk tools.RiskLevel
}

func (m *mockToolAdapter) Name() string                     { return m.name }
func (m *mockToolAdapter) Description() string              { return "mock" }
func (m *mockToolAdapter) Risk() tools.RiskLevel            { return m.risk }
func (m *mockToolAdapter) ParameterSchema() json.RawMessage { return nil }
func (m *mockToolAdapter) Execute(_ context.Context, _ string, _ *tools.Context) (*tools.Result, error) {
	return &tools.Result{Output: "ok"}, nil
}
