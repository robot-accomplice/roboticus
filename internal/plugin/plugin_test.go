package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testPlugin struct {
	name    string
	version string
	tools   []ToolDef
}

func (p *testPlugin) Name() string     { return p.name }
func (p *testPlugin) Version() string  { return p.version }
func (p *testPlugin) Tools() []ToolDef { return p.tools }
func (p *testPlugin) Init() error      { return nil }
func (p *testPlugin) ExecuteTool(ctx context.Context, toolName string, input json.RawMessage) (*ToolResult, error) {
	return &ToolResult{Success: true, Output: "executed: " + toolName}, nil
}
func (p *testPlugin) Shutdown() error { return nil }

func TestRegistry_RegisterAndExecute(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})

	p := &testPlugin{
		name:    "test-plugin",
		version: "1.0.0",
		tools: []ToolDef{
			{Name: "greet", Description: "Says hello"},
		},
	}

	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}

	errs := reg.InitAll()
	if len(errs) > 0 {
		t.Fatalf("init errors: %v", errs)
	}

	result, err := reg.ExecuteTool(context.Background(), "greet", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success {
		t.Error("expected success")
	}
	if result.Output != "executed: greet" {
		t.Errorf("unexpected output: %q", result.Output)
	}
}

func TestRegistry_DenyList(t *testing.T) {
	reg := NewRegistry(nil, []string{"bad-plugin"}, PermissionPolicy{})

	p := &testPlugin{name: "bad-plugin", version: "1.0.0"}
	err := reg.Register(p)
	if err == nil {
		t.Error("denied plugin should be rejected")
	}
}

func TestRegistry_AllowList(t *testing.T) {
	reg := NewRegistry([]string{"approved"}, nil, PermissionPolicy{})

	err := reg.Register(&testPlugin{name: "unapproved", version: "1.0.0"})
	if err == nil {
		t.Error("unapproved plugin should be rejected")
	}

	err = reg.Register(&testPlugin{name: "approved", version: "1.0.0"})
	if err != nil {
		t.Errorf("approved plugin should be accepted: %v", err)
	}
}

func TestRegistry_InvalidName(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})

	err := reg.Register(&testPlugin{name: "../escape", version: "1.0.0"})
	if err == nil {
		t.Error("path traversal in name should be rejected")
	}
}

func TestRegistry_EnableDisable(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})
	_ = reg.Register(&testPlugin{
		name: "toggle", version: "1.0.0",
		tools: []ToolDef{{Name: "tool1"}},
	})
	reg.InitAll()

	if err := reg.Disable("toggle"); err != nil {
		t.Fatal(err)
	}

	_, err := reg.ExecuteTool(context.Background(), "tool1", nil)
	if err == nil {
		t.Error("disabled plugin tools should not execute")
	}

	_ = reg.Enable("toggle")
	_, err = reg.ExecuteTool(context.Background(), "tool1", nil)
	if err != nil {
		t.Errorf("re-enabled plugin should work: %v", err)
	}
}

func TestValidateManifest(t *testing.T) {
	valid := &Manifest{Name: "my-plugin", Version: "1.0.0"}
	if err := ValidateManifest(valid); err != nil {
		t.Errorf("valid manifest rejected: %v", err)
	}

	invalid := &Manifest{Name: "../bad", Version: "1.0.0"}
	if err := ValidateManifest(invalid); err == nil {
		t.Error("path traversal should be rejected")
	}

	empty := &Manifest{Name: "", Version: "1.0.0"}
	if err := ValidateManifest(empty); err == nil {
		t.Error("empty name should be rejected")
	}
}

// TestValidateManifest_RejectsUnknownRiskLevel protects against a typo such as "hgih" reaching the
// agent registry, where an unknown level maps to safe.
func TestValidateManifest_RejectsUnknownRiskLevel(t *testing.T) {
	bad := &Manifest{Name: "p", Version: "1", Tools: []ManifestTool{{Name: "t", RiskLevel: "hgih"}}}
	if err := ValidateManifest(bad); err == nil {
		t.Fatal("unknown risk_level must be rejected")
	}
	for _, level := range []string{"", "safe", "caution", "high"} {
		ok := &Manifest{Name: "p", Version: "1", Tools: []ManifestTool{{Name: "t", RiskLevel: level}}}
		if err := ValidateManifest(ok); err != nil {
			t.Errorf("risk_level %q must stay valid: %v", level, err)
		}
	}
}

// TestScriptPluginTools_RiskLevelPrecedenceAndDangerousFloor protects all three halves of the
// mapping: an explicit risk_level wins (caution is unreachable from the boolean), a standalone plugin
// that omits it keeps today's dangerous-flag behaviour, and dangerous = true is a FLOOR. A manifest
// that sets dangerous = true and risk_level = "safe" states two contradictory things; the dangerous
// flag must not be silently lowered by the field added beside it.
func TestScriptPluginTools_RiskLevelPrecedenceAndDangerousFloor(t *testing.T) {
	m := Manifest{Name: "p", Version: "1", Tools: []ManifestTool{
		{Name: "explicit", RiskLevel: RiskLevelCaution},
		{Name: "raises-over-flag", RiskLevel: RiskLevelHigh, Dangerous: false},
		{Name: "cannot-lower-flag", RiskLevel: RiskLevelSafe, Dangerous: true},
		{Name: "cannot-lower-flag-caution", RiskLevel: RiskLevelCaution, Dangerous: true},
		{Name: "flag-high", Dangerous: true},
		{Name: "flag-none"},
	}}
	want := map[string]string{
		"explicit":                  RiskLevelCaution,
		"raises-over-flag":          RiskLevelHigh,
		"cannot-lower-flag":         RiskLevelHigh,
		"cannot-lower-flag-caution": RiskLevelHigh,
		"flag-high":                 RiskLevelHigh,
		"flag-none":                 RiskLevelSafe,
	}
	for _, td := range NewScriptPlugin(m, t.TempDir()).Tools() {
		if td.RiskLevel != want[td.Name] {
			t.Errorf("tool %s risk = %q, want %q", td.Name, td.RiskLevel, want[td.Name])
		}
	}
}

// TestLoadManifestDir_TomlToolDeclarationReachesToolDef protects the ticket's declaration fields:
// the TOML decoder matches snake_case keys only through tags, so without them a TOML manifest's
// parameters_schema and risk_level were silently dropped and the tool got the default schema.
func TestLoadManifestDir_TomlToolDeclarationReachesToolDef(t *testing.T) {
	dir := t.TempDir()
	body := "name = \"p\"\nversion = \"1\"\n[[tools]]\nname = \"t\"\ndescription = \"d\"\nrisk_level = \"caution\"\n" +
		"parameters_schema = '{\"type\":\"object\",\"properties\":{\"city\":{\"type\":\"string\"}}}'\n"
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifestDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	td := NewScriptPlugin(*m, dir).Tools()[0]
	if td.RiskLevel != RiskLevelCaution {
		t.Errorf("risk = %q, want caution", td.RiskLevel)
	}
	if !strings.Contains(string(td.Parameters), "city") {
		t.Errorf("declared parameter schema was dropped: %s", td.Parameters)
	}
}
