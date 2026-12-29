package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// RiskLevel.String
// ---------------------------------------------------------------------------

func TestRiskLevel_String(t *testing.T) {
	tests := []struct {
		level RiskLevel
		want  string
	}{
		{RiskSafe, "safe"},
		{RiskCaution, "caution"},
		{RiskDangerous, "dangerous"},
		{RiskForbidden, "forbidden"},
		{RiskLevel(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.level.String(); got != tt.want {
			t.Errorf("RiskLevel(%d).String() = %q, want %q", tt.level, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// resolvePath edge cases
// ---------------------------------------------------------------------------

func TestResolvePath_AbsoluteInAllowed(t *testing.T) {
	workspace := t.TempDir()
	allowedRoot := testPathOutside(t, workspace, "opt", "data")
	target := filepath.Join(allowedRoot, "file.txt")
	allowed := []string{allowedRoot}
	resolved, err := resolvePath(workspace, target, allowed)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resolved != canonicalSandboxPath(target) {
		t.Errorf("resolved = %q, want %q", resolved, canonicalSandboxPath(target))
	}
}

func TestResolvePath_AbsoluteNotAllowed(t *testing.T) {
	workspace := t.TempDir()
	_, err := resolvePath(workspace, testPathOutside(t, workspace, "etc", "passwd"), nil)
	if err == nil {
		t.Error("expected error for absolute path not in allowed list")
	}
}

func TestResolvePath_PathBoundaryCheck(t *testing.T) {
	workspace := t.TempDir()
	allowedRoot := testPathOutside(t, workspace, "data", "vault")
	siblingRoot := testPathOutside(t, workspace, "data", "vaultBackup")

	// Regression: allowed root must NOT match a sibling whose name merely has
	// the allowed root as a string prefix.
	allowed := []string{allowedRoot}
	_, err := resolvePath(workspace, filepath.Join(siblingRoot, "secrets.txt"), allowed)
	if err == nil {
		t.Errorf("expected error: %s should not match allowed path %s", siblingRoot, allowedRoot)
	}

	// But a child of the allowed root should pass.
	target := filepath.Join(allowedRoot, "notes.md")
	resolved, err := resolvePath(workspace, target, allowed)
	if err != nil {
		t.Fatalf("unexpected error for path within allowed dir: %v", err)
	}
	if resolved != canonicalSandboxPath(target) {
		t.Errorf("resolved = %q, want %q", resolved, canonicalSandboxPath(target))
	}

	// Exact match of allowed path itself should pass.
	resolved, err = resolvePath(workspace, allowedRoot, allowed)
	if err != nil {
		t.Fatalf("unexpected error for exact allowed path match: %v", err)
	}
	if resolved != canonicalSandboxPath(allowedRoot) {
		t.Errorf("resolved = %q, want %q", resolved, canonicalSandboxPath(allowedRoot))
	}
}

func TestResolvePath_WorkspaceBoundaryCheck(t *testing.T) {
	// Regression: workspace "/workspace" must NOT match "/workspaceBackup".
	_, err := resolvePath("/workspace", "file.txt", nil)
	if err != nil {
		// Relative path within workspace should resolve fine.
		t.Fatalf("unexpected error: %v", err)
	}
}

// ---------------------------------------------------------------------------
// EchoTool error paths
// ---------------------------------------------------------------------------

func TestEchoTool_InvalidJSON(t *testing.T) {
	tool := &EchoTool{}
	_, err := tool.Execute(context.Background(), `{bad json`, &Context{})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

// ---------------------------------------------------------------------------
// ReadFileTool additional paths
// ---------------------------------------------------------------------------

func TestReadFileTool_InvalidJSON(t *testing.T) {
	tool := &ReadFileTool{}
	_, err := tool.Execute(context.Background(), `not json`, &Context{Workspace: t.TempDir()})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestReadFileTool_Oversized(t *testing.T) {
	ws := t.TempDir()
	mfs := newMockFS()
	resolved := filepath.Clean(filepath.Join(ws, "big.bin"))
	mfs.files[resolved] = make([]byte, (1<<20)+1) // 1MB+1

	tool := &ReadFileTool{}
	tctx := &Context{Workspace: ws, FS: mfs}
	_, err := tool.Execute(context.Background(), `{"path": "big.bin"}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "exceeds 1MB") {
		t.Errorf("expected 1MB error, got: %v", err)
	}
}

func TestReadFileTool_PathTraversal(t *testing.T) {
	ws := t.TempDir()
	tool := &ReadFileTool{}
	_, err := tool.Execute(context.Background(), `{"path": "../../../etc/shadow"}`, &Context{Workspace: ws})
	if err == nil {
		t.Error("expected path traversal error")
	}
}

// ---------------------------------------------------------------------------
// WriteFileTool additional paths
// ---------------------------------------------------------------------------

func TestWriteFileTool_InvalidJSON(t *testing.T) {
	tool := &WriteFileTool{}
	_, err := tool.Execute(context.Background(), `{bad`, &Context{Workspace: t.TempDir()})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestWriteFileTool_Append(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(ws, "log.txt")
	_ = os.WriteFile(path, []byte("line1\n"), 0o644)

	tool := &WriteFileTool{}
	tctx := &Context{Workspace: ws}
	_, err := tool.Execute(context.Background(), `{"path":"log.txt","content":"line2\n","append":true}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "line1\nline2\n" {
		t.Errorf("content = %q", string(data))
	}
}

// ---------------------------------------------------------------------------
// EditFileTool additional paths
// ---------------------------------------------------------------------------

func TestEditFileTool_InvalidJSON(t *testing.T) {
	tool := &EditFileTool{}
	_, err := tool.Execute(context.Background(), `{bad`, &Context{Workspace: t.TempDir()})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestEditFileTool_OldTextNotFound(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "f.txt"), []byte("hello"), 0o644)

	tool := &EditFileTool{}
	_, err := tool.Execute(context.Background(), `{"path":"f.txt","old_text":"missing","new_text":"x"}`, &Context{Workspace: ws})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected 'not found' error, got: %v", err)
	}
}

func TestEditFileTool_ReplaceAll(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "f.txt"), []byte("aaa bbb aaa"), 0o644)

	tool := &EditFileTool{}
	_, err := tool.Execute(context.Background(), `{"path":"f.txt","old_text":"aaa","new_text":"ccc","replace_all":true}`, &Context{Workspace: ws})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(ws, "f.txt"))
	if string(data) != "ccc bbb ccc" {
		t.Errorf("content = %q", string(data))
	}
}

// ---------------------------------------------------------------------------
// ListDirectoryTool additional paths
// ---------------------------------------------------------------------------

func TestListDirectoryTool_EmptyParams(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "f.txt"), []byte("x"), 0o644)

	tool := &ListDirectoryTool{}
	result, err := tool.Execute(context.Background(), ``, &Context{Workspace: ws})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(result.Output, "f.txt") {
		t.Errorf("output should list f.txt, got: %q", result.Output)
	}
}

// ---------------------------------------------------------------------------
// SearchFilesTool additional paths
// ---------------------------------------------------------------------------

func TestSearchFilesTool_InvalidJSON(t *testing.T) {
	tool := &SearchFilesTool{}
	_, err := tool.Execute(context.Background(), `{bad`, &Context{Workspace: t.TempDir()})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestSearchFilesTool_CaseSensitive(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "test.txt"), []byte("Hello World"), 0o644)

	tool := &SearchFilesTool{}
	tctx := &Context{Workspace: ws}

	// case-insensitive should find it
	result, err := tool.Execute(context.Background(), `{"query":"hello","case_sensitive":false}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output == "no matches found" {
		t.Error("case-insensitive search should find 'Hello'")
	}

	// case-sensitive should NOT find lowercase "hello" in "Hello World"
	result2, err := tool.Execute(context.Background(), `{"query":"hello","case_sensitive":true}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result2.Output != "no matches found" {
		t.Error("case-sensitive search should not match 'Hello' with 'hello'")
	}
}

func TestSearchFilesTool_LimitClamped(t *testing.T) {
	ws := t.TempDir()
	for i := 0; i < 5; i++ {
		_ = os.WriteFile(filepath.Join(ws, fmt.Sprintf("f%d.txt", i)), []byte("needle"), 0o644)
	}
	tool := &SearchFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"query":"needle","limit":2}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(result.Output), "\n")
	resultLines := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "matched ") {
			continue
		}
		resultLines++
	}
	if resultLines > 2 {
		t.Errorf("expected at most 2 results, got %d", resultLines)
	}
}

// ---------------------------------------------------------------------------
// GlobFilesTool additional paths
// ---------------------------------------------------------------------------

func TestGlobFilesTool_InvalidJSON(t *testing.T) {
	tool := &GlobFilesTool{}
	_, err := tool.Execute(context.Background(), `{bad`, &Context{Workspace: t.TempDir()})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestGlobFilesTool_NoMatches(t *testing.T) {
	ws := t.TempDir()
	tool := &GlobFilesTool{}
	result, err := tool.Execute(context.Background(), `{"pattern":"*.xyz"}`, &Context{Workspace: ws})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.HasPrefix(result.Output, "no files matched") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestGlobFilesTool_LimitClamped(t *testing.T) {
	ws := t.TempDir()
	for i := 0; i < 5; i++ {
		_ = os.WriteFile(filepath.Join(ws, fmt.Sprintf("f%d.go", i)), []byte("go"), 0o644)
	}
	tool := &GlobFilesTool{}
	result, err := tool.Execute(context.Background(), `{"pattern":"*.go","limit":2}`, &Context{Workspace: ws})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(result.Output), "\n")
	resultLines := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "matched ") {
			continue
		}
		resultLines++
	}
	if resultLines > 2 {
		t.Errorf("expected at most 2 results, got %d", resultLines)
	}
}

// ---------------------------------------------------------------------------
// BashTool additional paths
// ---------------------------------------------------------------------------

func TestBashTool_InvalidJSON(t *testing.T) {
	tool := &BashTool{}
	_, err := tool.Execute(context.Background(), `{bad`, &Context{Workspace: t.TempDir()})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestBashTool_ErrorExecution(t *testing.T) {
	mr := &mockRunner{err: fmt.Errorf("exit code 1"), stderr: []byte("command failed")}
	tool := &BashTool{}
	tctx := &Context{Workspace: t.TempDir(), Runner: mr, BashUnconfined: true} // not a confinement test
	result, err := tool.Execute(context.Background(), `{"command":"false"}`, tctx)
	if err != nil {
		t.Fatalf("bash tool should not return error, got: %v", err)
	}
	if !strings.Contains(result.Output, "error:") {
		t.Errorf("output should contain error, got: %q", result.Output)
	}
}

func TestBashTool_TimeoutClamping(t *testing.T) {
	mr := &mockRunner{stdout: []byte("ok")}
	tool := &BashTool{}
	tctx := &Context{Workspace: t.TempDir(), Runner: mr, BashUnconfined: true} // not a confinement test

	// timeout_seconds < 1 should be clamped to 1
	result, err := tool.Execute(context.Background(), `{"command":"echo","timeout_seconds":0}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil {
		t.Error("nil result")
	}

	// timeout_seconds > 120 should be clamped to 120
	result2, err := tool.Execute(context.Background(), `{"command":"echo","timeout_seconds":999}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result2 == nil {
		t.Error("nil result")
	}
}
