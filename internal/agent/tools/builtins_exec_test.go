// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEditFileTool_Execute(t *testing.T) {
	ws := t.TempDir()
	// Seed a file to edit.
	_ = os.WriteFile(filepath.Join(ws, "code.go"), []byte("func old() {}"), 0o644)

	tool := &EditFileTool{}
	tctx := &Context{Workspace: ws} // real FS for edit

	result, err := tool.Execute(context.Background(), `{"path": "code.go", "old_text": "old", "new_text": "new"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil {
		t.Fatal("nil result")
	}
	data, _ := os.ReadFile(filepath.Join(ws, "code.go"))
	if string(data) != "func new() {}" {
		t.Errorf("edited = %q", string(data))
	}
	proof, ok := ParseArtifactProof(result.Metadata)
	if !ok {
		t.Fatal("expected artifact proof metadata")
	}
	if proof.Path != "code.go" || proof.ArtifactKind != "workspace_file" {
		t.Fatalf("proof = %+v", proof)
	}
	if !proof.ExactContentIncluded || proof.Content != "func new() {}" {
		t.Fatalf("proof exact content = %+v", proof)
	}
	if !strings.Contains(result.Output, `"proof_type":"artifact_write"`) {
		t.Fatalf("result output should carry structured proof, got %q", result.Output)
	}
}

func TestEditFileTool_RejectsMissingPathBeforeFilesystemRead(t *testing.T) {
	tool := &EditFileTool{}
	_, err := tool.Execute(context.Background(), `{"old_text":"a","new_text":"b"}`, &Context{Workspace: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "path is required") {
		t.Fatalf("error = %v, want path is required", err)
	}
}

func TestEditFileTool_RejectsMissingOldTextBeforeFilesystemRead(t *testing.T) {
	tool := &EditFileTool{}
	_, err := tool.Execute(context.Background(), `{"file_path":"out.md","new_text":"# new"}`, &Context{Workspace: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "old_text is required") {
		t.Fatalf("error = %v, want old_text is required", err)
	}
}

func TestBashTool_Execute(t *testing.T) {
	mr := &mockRunner{stdout: []byte("hello from shell\n")}
	tool := &BashTool{}
	tctx := &Context{Workspace: "/workspace", Runner: mr, BashUnconfined: true} // not a confinement test; see builtins_bash_confine_test.go
	params := `{"command": "echo hello", "timeout_seconds": 5}`

	result, err := tool.Execute(context.Background(), params, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output == "" {
		t.Error("should have output")
	}
	if len(mr.calls) != 1 {
		t.Errorf("calls = %d, want 1", len(mr.calls))
	}
}

func TestResolvePath_RejectsHomeShortcut(t *testing.T) {
	_, err := resolvePath("/workspace", "~/Downloads", nil)
	if err == nil {
		t.Fatal("expected home shortcut to be rejected")
	}
	if !strings.Contains(err.Error(), "home-directory shortcuts") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBashTool_Properties(t *testing.T) {
	tool := &BashTool{}
	if tool.Name() != "bash" {
		t.Errorf("name = %s", tool.Name())
	}
	if tool.Risk() != RiskDangerous {
		t.Errorf("risk = %v", tool.Risk())
	}
	schema := tool.ParameterSchema()
	var parsed map[string]any
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("schema not valid JSON: %v", err)
	}
}

func TestEchoTool(t *testing.T) {
	tool := &EchoTool{}
	if tool.Name() != "echo" {
		t.Errorf("name = %s", tool.Name())
	}
	if tool.Risk() != RiskSafe {
		t.Errorf("risk = %v", tool.Risk())
	}
	result, err := tool.Execute(context.Background(), `{"message": "hello"}`, &Context{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output != "hello" {
		t.Errorf("output = %q", result.Output)
	}
}

func TestRuntimeContextTool(t *testing.T) {
	tool := &RuntimeContextTool{}
	if tool.Name() != "get_runtime_context" {
		t.Errorf("name = %s", tool.Name())
	}
	tctx := &Context{
		SessionID: "s1", AgentID: "a1", AgentName: "bot",
		Workspace: "/ws", Channel: "api",
		AllowedPaths:           []string{"/safe", "/vault"},
		ProtectedReadOnlyPaths: []string{"requirements.txt"},
	}
	result, err := tool.Execute(context.Background(), `{}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output == "" {
		t.Error("should have output")
	}
	if !strings.Contains(result.Output, "Effective Path Policy") {
		t.Fatalf("runtime context should expose effective path policy, got %q", result.Output)
	}
	if !strings.Contains(result.Output, "absolute paths must fall under an allowed path") {
		t.Fatalf("runtime context should expose absolute-path constraint, got %q", result.Output)
	}
	if !strings.Contains(result.Output, "allowed paths are roots") {
		t.Fatalf("runtime context should expose inherited allowed-root semantics, got %q", result.Output)
	}
	if !strings.Contains(result.Output, "requirements.txt") {
		t.Fatalf("runtime context should expose protected read-only inputs, got %q", result.Output)
	}
}

func TestAllToolProperties(t *testing.T) {
	tools := []Tool{
		&EchoTool{},
		&ReadFileTool{},
		&WriteFileTool{},
		&EditFileTool{},
		&ListDirectoryTool{},
		&SearchFilesTool{},
		&GlobFilesTool{},
		&BashTool{},
		&RuntimeContextTool{},
	}
	for _, tool := range tools {
		t.Run(tool.Name(), func(t *testing.T) {
			if tool.Name() == "" {
				t.Error("empty name")
			}
			if tool.Description() == "" {
				t.Error("empty description")
			}
			schema := tool.ParameterSchema()
			if len(schema) == 0 {
				t.Error("empty schema")
			}
			// Verify schema is valid JSON.
			var parsed any
			if err := json.Unmarshal(schema, &parsed); err != nil {
				t.Errorf("invalid schema JSON: %v", err)
			}
		})
	}
}

func TestContext_GetFS_Default(t *testing.T) {
	c := &Context{}
	fs := c.GetFS()
	if fs == nil {
		t.Fatal("default FS should not be nil")
	}
	if _, ok := fs.(OSFileSystem); !ok {
		t.Error("default should be OSFileSystem")
	}
}

func TestContext_GetFS_Custom(t *testing.T) {
	mfs := newMockFS()
	c := &Context{FS: mfs}
	if c.GetFS() != mfs {
		t.Error("should return custom FS")
	}
}

func TestContext_GetRunner_Default(t *testing.T) {
	c := &Context{}
	r := c.GetRunner()
	if r == nil {
		t.Fatal("default runner should not be nil")
	}
}

var _ = time.Second // keep time import for BashTool timeout
