package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListDirectoryTool_Execute(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "file1.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "file2.go"), []byte("package main"), 0o644)
	_ = os.MkdirAll(filepath.Join(ws, "subdir"), 0o755)

	tool := &ListDirectoryTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"path": "."}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output == "" {
		t.Error("should list directory contents")
	}
	if !strings.Contains(result.Output, "file1.txt (5 bytes, modified ") {
		t.Errorf("expected file1.txt size and UTC modification time, got: %q", result.Output)
	}
}

func TestSearchFilesTool_Execute(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nfunc main() {}"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "util.go"), []byte("package main\nfunc helper() {}"), 0o644)

	tool := &SearchFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"pattern": "helper", "path": "."}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output == "" {
		t.Error("should find matches")
	}
}

func TestSearchFilesTool_NoMatch(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "file.txt"), []byte("hello world"), 0o644)

	tool := &SearchFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"pattern": "nonexistent_string_xyz", "path": "."}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	// Should return no results but not error.
	_ = result
}

func TestGlobFilesTool_Execute(t *testing.T) {
	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "a.go"), []byte("go"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "b.go"), []byte("go"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "c.txt"), []byte("txt"), 0o644)

	tool := &GlobFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"pattern": "*.go"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output == "" {
		t.Error("should find .go files")
	}
}

func TestGlobFilesTool_NoMatchListsSmallWorkspace(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("# readme"), 0o644); err != nil {
		t.Fatalf("seed README.md: %v", err)
	}

	tool := &GlobFilesTool{}
	res, err := tool.Execute(context.Background(), `{"pattern": "**/*.yaml"}`, &Context{Workspace: ws})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(res.Output, "no files matched") || !strings.Contains(res.Output, "README.md") {
		t.Fatalf("expected small workspace listing on no-match, got: %q", res.Output)
	}
}

func TestGlobFilesTool_ExecuteRecursiveDoubleStar(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "docs", "plans"), 0o755); err != nil {
		t.Fatalf("mkdir plans: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "docs", "architecture"), 0o755); err != nil {
		t.Fatalf("mkdir architecture: %v", err)
	}
	for _, path := range []string{
		filepath.Join(ws, "docs", "README.md"),
		filepath.Join(ws, "docs", "plans", "v1.0.8-roadmap.md"),
		filepath.Join(ws, "docs", "architecture", "rules.md"),
	} {
		if err := os.WriteFile(path, []byte("md"), 0o644); err != nil {
			t.Fatalf("seed %s: %v", path, err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "docs", "notes.txt"), []byte("txt"), 0o644); err != nil {
		t.Fatalf("seed txt: %v", err)
	}

	tool := &GlobFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"path":"docs","pattern":"**/*.md","limit":10}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, want := range []string{
		"docs/README.md",
		"docs/plans/v1.0.8-roadmap.md",
		"docs/architecture/rules.md",
	} {
		if !strings.Contains(filepath.ToSlash(result.Output), want) {
			t.Fatalf("recursive glob output missing %s:\n%s", want, result.Output)
		}
	}
	if strings.Contains(result.Output, "notes.txt") {
		t.Fatalf("recursive glob returned non-matching file:\n%s", result.Output)
	}

	proof, ok := ParseInspectionProof(result.Metadata)
	if !ok {
		t.Fatal("expected inspection proof metadata")
	}
	if proof.Count != 3 || proof.Empty {
		t.Fatalf("proof count/empty = %+v", proof)
	}
}

func TestGlobFilesTool_ExecuteRecursiveDoubleStarStopsAtLimit(t *testing.T) {
	ws := t.TempDir()
	for i := 0; i < 20; i++ {
		dir := filepath.Join(ws, "tree", fmt.Sprintf("dir-%02d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte("md"), 0o644); err != nil {
			t.Fatalf("seed %s: %v", dir, err)
		}
	}

	tool := &GlobFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"path":"tree","pattern":"**/*.md","limit":2}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(result.Output, "matched at least 2 files; showing first 2 due to limit") {
		t.Fatalf("recursive glob should report bounded enumeration, got:\n%s", result.Output)
	}
	proof, ok := ParseInspectionProof(result.Metadata)
	if !ok {
		t.Fatal("expected inspection proof metadata")
	}
	if proof.Count != 2 || proof.Empty {
		t.Fatalf("proof count/empty = %+v", proof)
	}
}

func TestGlobFilesWithPatternBoundedStopsAtVisitedEntryLimit(t *testing.T) {
	ws := t.TempDir()
	for i := 0; i < 10; i++ {
		if err := os.WriteFile(filepath.Join(ws, fmt.Sprintf("file-%02d.txt", i)), []byte("txt"), 0o644); err != nil {
			t.Fatalf("seed txt %d: %v", i, err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "late.md"), []byte("md"), 0o644); err != nil {
		t.Fatalf("seed md: %v", err)
	}

	matches, bounded, err := globFilesWithPatternBounded(OSFileSystem{}, ws, "**/*.md", 50, 3)
	if err != nil {
		t.Fatalf("bounded glob: %v", err)
	}
	if !bounded {
		t.Fatal("expected visited-entry limit to mark the result bounded")
	}
	if len(matches) != 0 {
		t.Fatalf("matches = %v, want none before visited limit", matches)
	}
}

func TestResolvePath_Relative(t *testing.T) {
	ws := t.TempDir()
	resolved, err := resolvePath(ws, "subdir/file.txt", nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	expected := filepath.Clean(filepath.Join(ws, "subdir/file.txt"))
	if resolved != expected {
		t.Errorf("resolved = %s, want %s", resolved, expected)
	}
}

func TestResolvePath_ParentTraversal(t *testing.T) {
	ws := t.TempDir()
	_, err := resolvePath(ws, "../../../etc/passwd", nil)
	if err == nil {
		t.Error("parent traversal should be blocked")
	}
}
