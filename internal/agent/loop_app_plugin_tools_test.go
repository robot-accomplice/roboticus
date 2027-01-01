package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
	"roboticus/internal/plugin"
)

type fixedRunner struct{ out string }

func (r fixedRunner) Run(context.Context, string, []string, string, []string) ([]byte, []byte, error) {
	return []byte(r.out), nil, nil
}

// appPluginFixture builds a manifest-declared plugin the way an installed app ships it, registers it
// in a plugin registry, and syncs its tools into a fresh agent tool registry.
func appPluginFixture(t *testing.T, allow, deny []string) (*agenttools.Registry, *plugin.Registry, error) {
	t.Helper()
	dir := t.TempDir()
	manifest := `name = "app-plug"
version = "1"
[[tools]]
name = "app_note"
description = "safe app tool"
risk_level = "safe"
[[tools]]
name = "app_review"
description = "caution app tool"
risk_level = "caution"
[[tools]]
name = "app_wipe"
description = "high-risk app tool"
risk_level = "high"
`
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	// A script file per tool lets the plugin find an executable; the runner stands in for it.
	interpreter := filepath.Join(t.TempDir(), "sh")
	if err := os.WriteFile(interpreter, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"app_note", "app_review", "app_wipe"} {
		if err := os.WriteFile(filepath.Join(dir, tool+".sh"), []byte("#!"+interpreter+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m, err := plugin.LoadManifestDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	preg := plugin.NewRegistry(allow, deny, plugin.PermissionPolicy{})
	if err := preg.Register(plugin.NewScriptPluginWithRunner(*m, dir, fixedRunner{out: "plugin-ran"})); err != nil {
		return nil, preg, err
	}
	if errs := preg.InitAll(); len(errs) > 0 {
		t.Fatal(errs[0])
	}
	reg := agenttools.NewRegistry()
	agenttools.RegisterPluginTools(reg, preg)
	return reg, preg, nil
}

// TestAppPluginTools_DeclaredRiskReachesAgentRegistry protects the fail-open: the declared level must
// arrive as the matching agent RiskLevel, and a high tool must not arrive as safe.
func TestAppPluginTools_DeclaredRiskReachesAgentRegistry(t *testing.T) {
	reg, _, err := appPluginFixture(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]agenttools.RiskLevel{
		"app_note":   agenttools.RiskSafe,
		"app_review": agenttools.RiskCaution,
		"app_wipe":   agenttools.RiskDangerous,
	}
	for name, risk := range want {
		tool := reg.Get(name)
		if tool == nil {
			t.Fatalf("tool %s missing from the agent registry", name)
		}
		if tool.Risk() != risk {
			t.Errorf("tool %s risk = %v, want %v", name, tool.Risk(), risk)
		}
	}
}

func runPluginToolCall(t *testing.T, reg *agenttools.Registry, name string) *recordingToolCallRecorder {
	t.Helper()
	rec := &recordingToolCallRecorder{}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Tools: reg, Recorder: rec}) // no Policy: dangerous tools fail closed
	session := NewSession("sess-app-plugin", "agent-1", "TestBot")
	session.AddAssistantMessage("", []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: name, Arguments: "{}"}}})
	if _, err := loop.act(context.Background(), session); err != nil {
		t.Fatalf("act: %v", err)
	}
	return rec
}

// TestAppPluginTools_CallThroughLoopWritesToolCallsRecord protects "callable and audited": a call
// goes through the loop's real act path and reaches the same recorder that writes tool_calls.
func TestAppPluginTools_CallThroughLoopWritesToolCallsRecord(t *testing.T) {
	reg, _, err := appPluginFixture(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := runPluginToolCall(t, reg, "app_note")
	if len(rec.records) != 1 {
		t.Fatalf("records = %d, want 1", len(rec.records))
	}
	if got := rec.records[0]; got.ToolName != "app_note" || got.Status != ledgervocab.ToolCallStatusSuccess {
		t.Fatalf("record = %+v, want app_note/success", got)
	}
}

// TestAppPluginTools_HighRiskToolRefusedByLoopGuardAndAudited protects "a disallowed tool is refused":
// with no policy engine a high-risk app tool is denied before it runs, and the denial is recorded.
func TestAppPluginTools_HighRiskToolRefusedByLoopGuardAndAudited(t *testing.T) {
	reg, _, err := appPluginFixture(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := runPluginToolCall(t, reg, "app_wipe")
	if len(rec.records) != 1 || rec.records[0].Status != ledgervocab.ToolCallStatusDenied {
		t.Fatalf("records = %+v, want one denied record", rec.records)
	}
}

// TestAppPluginTools_DenyListedPluginNeverReachesAgentRegistry protects the plugin-level RBAC: a
// denied plugin contributes no tool, so the model cannot call it.
func TestAppPluginTools_DenyListedPluginNeverReachesAgentRegistry(t *testing.T) {
	reg, _, err := appPluginFixture(t, nil, []string{"app-plug"})
	if err == nil {
		t.Fatal("a deny-listed plugin must fail to register")
	}
	if reg != nil && reg.Get("app_note") != nil {
		t.Fatal("deny-listed plugin tool reached the agent registry")
	}
}

// TestAppPluginTools_RemovedPluginToolLeavesAgentRegistry protects "an uninstalled app's tool is
// gone" on the registry side: once the plugin is no longer active, a re-sync drops its tools.
func TestAppPluginTools_RemovedPluginToolLeavesAgentRegistry(t *testing.T) {
	reg, preg, err := appPluginFixture(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := preg.Disable("app-plug"); err != nil {
		t.Fatal(err)
	}
	agenttools.RegisterPluginTools(reg, preg)
	if reg.Get("app_note") != nil {
		t.Fatal("tool of an inactive plugin is still callable")
	}
}
