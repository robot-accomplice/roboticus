// Code organization: test file split by responsibility (~500-line cap).
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------- mock process runner for ScriptPlugin tests ----------

type mockRunner struct {
	stdout []byte
	stderr []byte
	err    error
}

func (m *mockRunner) Run(_ context.Context, name string, args []string, dir string, env []string) ([]byte, []byte, error) {
	return m.stdout, m.stderr, m.err
}

func portableMockShebang(t *testing.T) string {
	t.Helper()
	interpreter := filepath.Join(t.TempDir(), "bash")
	if err := os.WriteFile(interpreter, []byte{}, 0o755); err != nil {
		t.Fatalf("write mock interpreter: %v", err)
	}
	return "#!" + filepath.ToSlash(interpreter) + "\n"
}

// ---------- ScriptPlugin: ExecuteTool via mock runner ----------

func TestScriptPlugin_ExecuteTool_Success(t *testing.T) {
	dir := t.TempDir()
	// Create a script file so discoverScripts finds it.
	scriptPath := filepath.Join(dir, "greet.sh")
	_ = os.WriteFile(scriptPath, []byte(portableMockShebang(t)+"echo hello"), 0o755)

	manifest := Manifest{
		Name:    "mock-plugin",
		Version: "1.0.0",
		Tools:   []ManifestTool{{Name: "greet", Description: "say hello"}},
	}

	runner := &mockRunner{stdout: []byte("hello from script"), stderr: nil, err: nil}
	sp := NewScriptPluginWithRunner(manifest, dir, runner)

	result, err := sp.ExecuteTool(context.Background(), "greet", json.RawMessage(`{"prompt":"hi"}`))
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if !result.Success {
		t.Errorf("expected success, got: %s", result.Output)
	}
	if result.Output != "hello from script" {
		t.Errorf("output = %q", result.Output)
	}
}

func TestScriptPlugin_ExecuteTool_ScriptError(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "fail.sh")
	_ = os.WriteFile(scriptPath, []byte(portableMockShebang(t)+"exit 1"), 0o755)

	manifest := Manifest{
		Name:    "fail-plugin",
		Version: "1.0.0",
		Tools:   []ManifestTool{{Name: "fail", Description: "fails"}},
	}

	runner := &mockRunner{
		stdout: nil,
		stderr: []byte("something went wrong"),
		err:    errors.New("exit status 1"),
	}
	sp := NewScriptPluginWithRunner(manifest, dir, runner)

	result, err := sp.ExecuteTool(context.Background(), "fail", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ExecuteTool should not return error, got: %v", err)
	}
	if result.Success {
		t.Error("result should be failure")
	}
	if !strings.Contains(result.Output, "exit status 1") {
		t.Errorf("output should contain error: %s", result.Output)
	}
	if !strings.Contains(result.Output, "something went wrong") {
		t.Errorf("output should contain stderr: %s", result.Output)
	}
}

func TestScriptPlugin_ExecuteTool_LargeOutputTruncated(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "big.sh"), []byte(portableMockShebang(t)), 0o755)

	manifest := Manifest{
		Name:    "big-plugin",
		Version: "1.0.0",
		Tools:   []ManifestTool{{Name: "big", Description: "big output"}},
	}

	// Create output larger than 10MB.
	bigOutput := make([]byte, 11*1024*1024)
	for i := range bigOutput {
		bigOutput[i] = 'A'
	}

	runner := &mockRunner{stdout: bigOutput, err: nil}
	sp := NewScriptPluginWithRunner(manifest, dir, runner)

	result, err := sp.ExecuteTool(context.Background(), "big", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success {
		t.Error("expected success even with truncation")
	}
	if !strings.Contains(result.Output, "truncated") {
		t.Error("large output should be truncated")
	}
}

func TestScriptPlugin_ExecuteTool_ToolNotFound(t *testing.T) {
	dir := t.TempDir()
	manifest := Manifest{Name: "sp", Version: "1.0.0"}
	sp := NewScriptPluginWithRunner(manifest, dir, &mockRunner{})

	_, err := sp.ExecuteTool(context.Background(), "no-such-tool", nil)
	if err == nil {
		t.Error("expected error for missing tool")
	}
}

// ---------- ScriptPlugin: Init with requirements ----------

func TestScriptPlugin_Init_MissingRequiredCommand(t *testing.T) {
	manifest := Manifest{
		Name:    "req-plugin",
		Version: "1.0.0",
		Requirements: []Requirement{
			{Name: "missing-tool", Command: "this-command-does-not-exist-12345", InstallHint: "install it"},
		},
	}
	sp := NewScriptPlugin(manifest, t.TempDir())
	err := sp.Init()
	if err == nil {
		t.Error("should fail when required command not found")
	}
	if !strings.Contains(err.Error(), "missing requirement") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestScriptPlugin_Init_OptionalMissingCommand(t *testing.T) {
	manifest := Manifest{
		Name:    "opt-plugin",
		Version: "1.0.0",
		Requirements: []Requirement{
			{Name: "optional-tool", Command: "this-command-does-not-exist-99999", Optional: true},
		},
	}
	sp := NewScriptPlugin(manifest, t.TempDir())
	err := sp.Init()
	if err != nil {
		t.Errorf("optional requirement should not cause failure: %v", err)
	}
}

func TestScriptPlugin_Init_EmptyCommand(t *testing.T) {
	manifest := Manifest{
		Name:    "empty-cmd",
		Version: "1.0.0",
		Requirements: []Requirement{
			{Name: "noop", Command: ""},
		},
	}
	sp := NewScriptPlugin(manifest, t.TempDir())
	if err := sp.Init(); err != nil {
		t.Errorf("empty command should be skipped: %v", err)
	}
}

// ---------- ScriptPlugin: WithTimeout, WithEnv, Shutdown, Hash ----------

func TestScriptPlugin_WithTimeout(t *testing.T) {
	manifest := Manifest{Name: "to", Version: "1.0.0"}
	sp := NewScriptPlugin(manifest, t.TempDir())
	sp.WithTimeout(5 * time.Second)
	if sp.timeout != 5*time.Second {
		t.Errorf("timeout = %v, want 5s", sp.timeout)
	}
}

func TestScriptPlugin_WithEnv(t *testing.T) {
	manifest := Manifest{Name: "env", Version: "1.0.0"}
	sp := NewScriptPlugin(manifest, t.TempDir())
	sp.WithEnv(map[string]string{"FOO": "bar", "BAZ": "qux"})
	if sp.env["FOO"] != "bar" || sp.env["BAZ"] != "qux" {
		t.Errorf("env not set correctly: %v", sp.env)
	}
}

func TestScriptPlugin_Shutdown(t *testing.T) {
	sp := NewScriptPlugin(Manifest{Name: "s", Version: "1.0.0"}, t.TempDir())
	if err := sp.Shutdown(); err != nil {
		t.Errorf("shutdown should succeed: %v", err)
	}
}

func TestScriptPlugin_Hash(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "script.sh"), []byte("#!/bin/sh\necho hi"), 0o644)

	sp := NewScriptPlugin(Manifest{Name: "h", Version: "1.0.0"}, dir)
	hash, err := sp.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" {
		t.Error("hash should not be empty")
	}
}

func TestScriptPlugin_CustomTimeout(t *testing.T) {
	manifest := Manifest{Name: "ct", Version: "1.0.0", TimeoutSeconds: 10}
	sp := NewScriptPlugin(manifest, t.TempDir())
	if sp.timeout != 10*time.Second {
		t.Errorf("timeout = %v, want 10s", sp.timeout)
	}
}

// ---------- ScriptPlugin: Tools() with dangerous flag and custom schema ----------

func TestScriptPlugin_Tools_DangerousAndSchema(t *testing.T) {
	manifest := Manifest{
		Name:    "schema-plugin",
		Version: "1.0.0",
		Tools: []ManifestTool{
			{
				Name:             "safe-tool",
				Description:      "a safe tool",
				Dangerous:        false,
				Permissions:      []string{"read"},
				ParametersSchema: `{"type":"object","properties":{"x":{"type":"string"}}}`,
			},
			{
				Name:        "danger-tool",
				Description: "a dangerous tool",
				Dangerous:   true,
			},
		},
	}

	sp := NewScriptPlugin(manifest, t.TempDir())
	tools := sp.Tools()
	if len(tools) != 2 {
		t.Fatalf("tools count = %d, want 2", len(tools))
	}

	// safe-tool checks
	if tools[0].RiskLevel != "safe" {
		t.Errorf("safe tool risk = %s", tools[0].RiskLevel)
	}
	if !strings.Contains(string(tools[0].Parameters), `"x"`) {
		t.Error("custom schema not applied")
	}
	if len(tools[0].Permissions) != 1 || tools[0].Permissions[0] != "read" {
		t.Errorf("permissions = %v", tools[0].Permissions)
	}

	// danger-tool checks
	if tools[1].RiskLevel != "high" {
		t.Errorf("danger tool risk = %s, want high", tools[1].RiskLevel)
	}
	// Should have default schema.
	if !strings.Contains(string(tools[1].Parameters), `"prompt"`) {
		t.Error("default schema not applied to tool without custom schema")
	}
}

// ---------- ScriptPlugin: discoverScripts with various extensions ----------

func TestScriptPlugin_DiscoverScripts_Extensions(t *testing.T) {
	dir := t.TempDir()
	shebang := portableMockShebang(t)

	// Create script files with different extensions.
	_ = os.WriteFile(filepath.Join(dir, "bash-tool.sh"), []byte(shebang), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "python-tool.py"), []byte(shebang), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "ruby-tool.rb"), []byte(shebang), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "node-tool.js"), []byte(shebang), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "noext-tool"), []byte(shebang), 0o755)

	manifest := Manifest{
		Name:    "multi-ext",
		Version: "1.0.0",
		Tools: []ManifestTool{
			{Name: "bash-tool"},
			{Name: "python-tool"},
			{Name: "ruby-tool"},
			{Name: "node-tool"},
			{Name: "noext-tool"},
			{Name: "missing-tool"},
		},
	}

	sp := NewScriptPlugin(manifest, dir)
	// Verify discovered scripts via ExecuteTool availability.
	runner := &mockRunner{stdout: []byte("ok")}
	sp.runner = runner

	for _, name := range []string{"bash-tool", "python-tool", "ruby-tool", "node-tool", "noext-tool"} {
		result, err := sp.ExecuteTool(context.Background(), name, nil)
		if err != nil {
			t.Errorf("tool %s should be found: %v", name, err)
			continue
		}
		if !result.Success {
			t.Errorf("tool %s should succeed", name)
		}
	}

	// missing-tool should fail.
	_, err := sp.ExecuteTool(context.Background(), "missing-tool", nil)
	if err == nil {
		t.Error("missing-tool should not be found")
	}
}

// ---------- ScriptPlugin: WithEnv propagated to runner ----------

func TestScriptPlugin_ExecuteTool_WithEnv(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "envtool.sh"), []byte(portableMockShebang(t)), 0o755)

	manifest := Manifest{
		Name:    "env-exec",
		Version: "1.0.0",
		Tools:   []ManifestTool{{Name: "envtool"}},
	}

	var capturedEnv []string
	runner := &envCapturingRunner{captured: &capturedEnv, stdout: []byte("ok")}
	sp := NewScriptPluginWithRunner(manifest, dir, runner)
	sp.WithEnv(map[string]string{"CUSTOM_VAR": "custom_value"})

	_, err := sp.ExecuteTool(context.Background(), "envtool", json.RawMessage(`{"prompt":"test"}`))
	if err != nil {
		t.Fatal(err)
	}

	found := false
	for _, e := range capturedEnv {
		if e == "CUSTOM_VAR=custom_value" {
			found = true
		}
	}
	if !found {
		t.Error("CUSTOM_VAR should be in environment")
	}

	// Also check ROBOTICUS_INPUT is set.
	foundInput := false
	for _, e := range capturedEnv {
		if strings.HasPrefix(e, "ROBOTICUS_INPUT=") {
			foundInput = true
		}
	}
	if !foundInput {
		t.Error("ROBOTICUS_INPUT should be in environment")
	}
}

type envCapturingRunner struct {
	captured *[]string
	stdout   []byte
}

func (r *envCapturingRunner) Run(_ context.Context, name string, args []string, dir string, env []string) ([]byte, []byte, error) {
	*r.captured = env
	return r.stdout, nil, nil
}
