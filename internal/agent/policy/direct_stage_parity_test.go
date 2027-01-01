package policy

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

type riskStubTool struct {
	name string
	risk tools.RiskLevel
}

func (s riskStubTool) Name() string                                             { return s.name }
func (s riskStubTool) Description() string                                      { return "stub" }
func (s riskStubTool) Risk() tools.RiskLevel                                    { return s.risk }
func (s riskStubTool) ParameterSchema() json.RawMessage                         { return json.RawMessage(`{}`) }
func (s riskStubTool) Execute(context.Context, string, *tools.Context) (*tools.Result, error) {
	return &tools.Result{}, nil
}

// Verify EvaluateDirectStage matches Engine.EvaluateWithTools across every
// (AuthorityLevel, RiskLevel) pair, so direct stages cannot drift from authorityRule (#451).
func TestEvaluateDirectStage_MatchesEngineAuthorityRule(t *testing.T) {
	eng := NewEngine(DefaultConfig())
	reg := tools.NewRegistry()

	risks := []struct {
		name string
		risk tools.RiskLevel
	}{
		{"safe_tool", tools.RiskSafe},
		{"caution_tool", tools.RiskCaution},
		{"dangerous_tool", tools.RiskDangerous},
		{"forbidden_tool", tools.RiskForbidden},
	}
	for _, r := range risks {
		reg.Register(riskStubTool{name: r.name, risk: r.risk})
	}

	authorities := []core.AuthorityLevel{
		core.AuthorityExternal,
		core.AuthorityPeer,
		core.AuthoritySelfGenerated,
		core.AuthorityOperator,
	}

	for _, auth := range authorities {
		claim := &core.SecurityClaim{Channel: "api", Authority: auth}
		for _, r := range risks {
			engineDec := eng.EvaluateWithTools(&ToolCallRequest{
				ToolName:      r.name,
				Arguments:     `{}`,
				Authority:     auth,
				SecurityClaim: claim,
			}, reg)
			directDec := EvaluateDirectStage(claim, r.risk, false)
			if engineDec.Allowed != directDec.Allowed || engineDec.Rule != directDec.Rule {
				t.Errorf("authority=%v risk=%v: engine=%+v direct=%+v",
					auth, r.risk, engineDec, directDec)
			}
		}
	}
}

func TestEvaluateDirectStage_ReadOnlyAndOperatorOnly(t *testing.T) {
	// Operator-only refusal blocks even RiskSafe stages for a non-operator messaging sender.
	refused := &core.SecurityClaim{
		Authority: core.AuthorityPeer,
		Channel:   "telegram",
	}
	if dec := EvaluateDirectStage(refused, tools.RiskSafe, false); !dec.Denied() || dec.Rule != "operator_only" {
		t.Errorf("expected operator_only denial for refused claim, got %+v", dec)
	}

	// ReadOnlyToolSurface blocks RiskCaution+ even for Operator, but permits RiskSafe.
	op := &core.SecurityClaim{Authority: core.AuthorityOperator}
	if dec := EvaluateDirectStage(op, tools.RiskCaution, true); !dec.Denied() || dec.Rule != "read_only_surface" {
		t.Errorf("expected read_only_surface denial for RiskCaution on read-only turn, got %+v", dec)
	}
	if dec := EvaluateDirectStage(op, tools.RiskSafe, true); !dec.Allowed {
		t.Errorf("expected RiskSafe to remain allowed on read-only turn, got %+v", dec)
	}
}

func TestCheckProtectedPath_BlocksProtectedFilesAndTraversal(t *testing.T) {
	blocked := []string{
		".env",
		"subdir/.env.local",
		"roboticus.toml",
		"config-overrides.toml",
		"wallet.json",
		"/etc/passwd",
		"../outside.md",
	}
	for _, p := range blocked {
		if dec := CheckProtectedPath(p); !dec.Denied() || dec.Rule != "path_protection" {
			t.Errorf("CheckProtectedPath(%q) = %+v, want path_protection denial", p, dec)
		}
	}

	allowed := []string{
		"notes/summary.md",
		"reports/weekly-2026-12-27.md",
	}
	for _, p := range allowed {
		if dec := CheckProtectedPath(p); !dec.Allowed {
			t.Errorf("CheckProtectedPath(%q) = %+v, want Allow", p, dec)
		}
	}
}
