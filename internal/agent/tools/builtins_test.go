package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestReadFileTool_Execute(t *testing.T) {
	ws := t.TempDir()
	mfs := newMockFS()
	resolved := filepath.Clean(filepath.Join(ws, "test.txt"))
	mfs.files[resolved] = []byte("hello world")

	tool := &ReadFileTool{}
	tctx := &Context{Workspace: ws, FS: mfs}

	result, err := tool.Execute(context.Background(), `{"path": "test.txt"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output != "hello world" {
		t.Errorf("output = %q", result.Output)
	}
}

func TestReadFileTool_NotFound(t *testing.T) {
	mfs := newMockFS()
	tool := &ReadFileTool{}
	tctx := &Context{Workspace: t.TempDir(), FS: mfs}

	_, err := tool.Execute(context.Background(), `{"path": "missing.txt"}`, tctx)
	if err == nil {
		t.Error("should error for missing file")
	}
}

func TestFilesystemInspectionTools_AdvertiseAbsoluteAllowedPaths(t *testing.T) {
	read := &ReadFileTool{}
	if !strings.Contains(read.Description(), "absolute path inside allowed_paths") {
		t.Fatalf("read_file description = %q", read.Description())
	}
	if !strings.Contains(string(read.ParameterSchema()), "absolute allowed path") {
		t.Fatalf("read_file schema = %s", string(read.ParameterSchema()))
	}

	list := &ListDirectoryTool{}
	if !strings.Contains(list.Description(), "absolute directory inside allowed_paths") {
		t.Fatalf("list_directory description = %q", list.Description())
	}
	if !strings.Contains(string(list.ParameterSchema()), "absolute allowed directory") {
		t.Fatalf("list_directory schema = %s", string(list.ParameterSchema()))
	}

	glob := &GlobFilesTool{}
	if !strings.Contains(glob.Description(), "absolute path inside allowed_paths") {
		t.Fatalf("glob_files description = %q", glob.Description())
	}
	if !strings.Contains(string(glob.ParameterSchema()), "absolute allowed directory") {
		t.Fatalf("glob_files schema = %s", string(glob.ParameterSchema()))
	}
	if !strings.Contains(glob.Description(), "**/*.md") {
		t.Fatalf("glob_files description should advertise actual extension examples, got %q", glob.Description())
	}
	if !strings.Contains(string(glob.ParameterSchema()), "**/*.md") {
		t.Fatalf("glob_files schema should advertise actual extension examples, got %s", string(glob.ParameterSchema()))
	}

	write := &WriteFileTool{}
	if !strings.Contains(write.Description(), "absolute path inside allowed_paths") {
		t.Fatalf("write_file description = %q", write.Description())
	}
	if !strings.Contains(string(write.ParameterSchema()), "absolute allowed path") {
		t.Fatalf("write_file schema = %s", string(write.ParameterSchema()))
	}

	edit := &EditFileTool{}
	if !strings.Contains(edit.Description(), "absolute path inside allowed_paths") {
		t.Fatalf("edit_file description = %q", edit.Description())
	}
	if !strings.Contains(string(edit.ParameterSchema()), "absolute allowed path") {
		t.Fatalf("edit_file schema = %s", string(edit.ParameterSchema()))
	}
}

func TestListDirectoryTool_Execute_EmitsInspectionProof(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "alpha.txt"), []byte("A"), 0o644); err != nil {
		t.Fatalf("seed alpha: %v", err)
	}
	if err := os.Mkdir(filepath.Join(ws, "nested"), 0o755); err != nil {
		t.Fatalf("seed nested dir: %v", err)
	}

	tool := &ListDirectoryTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"path":"."}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	proof, ok := ParseInspectionProof(result.Metadata)
	if !ok {
		t.Fatal("expected inspection proof metadata")
	}
	if proof.ToolName != "list_directory" || proof.InspectionKind != "directory_listing" {
		t.Fatalf("proof = %+v", proof)
	}
	if proof.Count != 2 || proof.Empty {
		t.Fatalf("proof count/empty = %+v", proof)
	}
}

func TestInspectionReadTools_AnchorRelativePathsToActiveRoot(t *testing.T) {
	workspace := t.TempDir()
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, "docs"), 0o755); err != nil {
		t.Fatalf("seed docs dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(project, "ARCHITECTURE.md"), []byte("architecture"), 0o644); err != nil {
		t.Fatalf("seed architecture doc: %v", err)
	}

	tctx := &Context{
		Workspace:    workspace,
		PathAnchor:   project,
		AllowedPaths: []string{project},
	}
	if _, err := (&ListDirectoryTool{}).Execute(context.Background(), `{"path":"docs"}`, tctx); err != nil {
		t.Fatalf("list_directory should resolve relative path under inspection root: %v", err)
	}
	partiallyQualifiedDocs := filepath.Join(filepath.Base(filepath.Dir(project)), filepath.Base(project), "docs")
	if _, err := (&ListDirectoryTool{}).Execute(context.Background(), `{"path":`+strconv.Quote(partiallyQualifiedDocs)+`}`, tctx); err != nil {
		t.Fatalf("list_directory should normalize duplicated inspection-root suffix %q: %v", partiallyQualifiedDocs, err)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("UserHomeDir() failed: %v", err)
	}
	homeProject := filepath.Join(home, "code", "roboticus-test-anchor")
	tctx.PathAnchor = homeProject
	tctx.AllowedPaths = []string{filepath.Join(home, "code")}
	resolved, err := tctx.ResolveReadPath("~/code/roboticus-test-anchor/docs")
	if err != nil {
		t.Fatalf("ResolveReadPath should normalize tilde shorthand under active inspection root: %v", err)
	}
	if resolved != filepath.Join(homeProject, "docs") {
		t.Fatalf("resolved tilde shorthand = %q, want %q", resolved, filepath.Join(homeProject, "docs"))
	}
	tctx.PathAnchor = project
	tctx.AllowedPaths = []string{project}
	read, err := (&ReadFileTool{}).Execute(context.Background(), `{"path":"ARCHITECTURE.md"}`, tctx)
	if err != nil {
		t.Fatalf("read_file should resolve relative file under inspection root: %v", err)
	}
	if !strings.Contains(read.Output, "architecture") {
		t.Fatalf("read output = %q", read.Output)
	}
}

func TestFilesystemPathAliases_NormalizeAllowedTildeBeforePolicy(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("UserHomeDir() failed: %v", err)
	}
	root, err := os.MkdirTemp(home, ".roboticus-tilde-alias-*")
	if err != nil {
		t.Fatalf("create home temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(root) }()

	tctx := &Context{
		Workspace:    t.TempDir(),
		AllowedPaths: []string{root},
	}
	tildePath := "~/" + filepath.Base(root) + "/ARCHITECTURE.md"
	normalized, ok := tctx.NormalizeAllowedFilesystemPathAliases("read_file", `{"path":`+strconv.Quote(tildePath)+`}`)
	if !ok {
		t.Fatal("expected allowed tilde path to normalize")
	}
	if strings.Contains(normalized, "~") {
		t.Fatalf("normalized args still contain tilde: %q", normalized)
	}
	var normalizedFields map[string]string
	if err := json.Unmarshal([]byte(normalized), &normalizedFields); err != nil {
		t.Fatalf("normalized args are not valid JSON: %v", err)
	}
	if normalizedFields["path"] != filepath.Join(root, "ARCHITECTURE.md") {
		t.Fatalf("normalized args = %q, want absolute allowed path under %q", normalized, root)
	}

	resolved, err := tctx.ResolveReadPath(tildePath)
	if err != nil {
		t.Fatalf("ResolveReadPath should accept allowed tilde alias without PathAnchor: %v", err)
	}
	if resolved != filepath.Join(root, "ARCHITECTURE.md") {
		t.Fatalf("resolved = %q, want %q", resolved, filepath.Join(root, "ARCHITECTURE.md"))
	}
}

func TestFilesystemPathAliases_LeaveUnallowedTildeDenied(t *testing.T) {
	tctx := &Context{
		Workspace:    t.TempDir(),
		AllowedPaths: []string{t.TempDir()},
	}
	args := `{"path":"~/not-under-allowed-root/ARCHITECTURE.md"}`
	normalized, ok := tctx.NormalizeAllowedFilesystemPathAliases("read_file", args)
	if ok {
		t.Fatalf("unexpected normalization for unallowed tilde path: %q", normalized)
	}
	if normalized != args {
		t.Fatalf("args changed for unallowed path: %q", normalized)
	}
	if _, err := tctx.ResolveReadPath("~/not-under-allowed-root/ARCHITECTURE.md"); err == nil {
		t.Fatal("unallowed tilde path should still be rejected")
	}
}

func TestFilesystemPathAliases_NormalizeExpectedArtifactLeadingSlash(t *testing.T) {
	ws := t.TempDir()
	tctx := &Context{
		Workspace:             ws,
		ExpectedArtifactPaths: []string{"tmp/web-source-artifact-soak.md"},
	}

	inputPath := "/tmp/web-source-artifact-soak.md"
	if filepath.Separator == '\\' {
		inputPath = `\tmp\web-source-artifact-soak.md`
	}
	payload, err := json.Marshal(map[string]string{
		"path":    inputPath,
		"content": "# Acme Interview Prep",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	normalized, ok := tctx.NormalizeAllowedFilesystemPathAliases("write_file", string(payload))
	if !ok {
		t.Fatal("expected leading-slash artifact path to normalize")
	}
	if !strings.Contains(normalized, `"path":"tmp/web-source-artifact-soak.md"`) {
		t.Fatalf("normalized args = %q, want workspace-relative expected path", normalized)
	}
	resolved, err := tctx.ResolveReadPath("tmp/web-source-artifact-soak.md")
	if err != nil {
		t.Fatalf("normalized expected artifact should resolve under workspace: %v", err)
	}
	want := filepath.Join(ws, "tmp", "web-source-artifact-soak.md")
	if resolved != want {
		t.Fatalf("resolved = %q, want %q", resolved, want)
	}
}

func TestFilesystemPathAliases_DoNotNormalizeUnexpectedAbsoluteArtifactPath(t *testing.T) {
	tctx := &Context{
		Workspace:             t.TempDir(),
		ExpectedArtifactPaths: []string{"tmp/web-source-artifact-soak.md"},
	}

	for _, args := range []string{
		`{"path":"/tmp/unexpected.md","content":"x"}`,
		`{"path":"/etc/passwd","content":"x"}`,
	} {
		normalized, ok := tctx.NormalizeAllowedFilesystemPathAliases("write_file", args)
		if ok {
			t.Fatalf("unexpected normalization for %s -> %s", args, normalized)
		}
		if normalized != args {
			t.Fatalf("args changed for unapproved absolute path: %q", normalized)
		}
	}
}

func TestGlobFilesTool_Execute_EmitsInspectionProof(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "alpha.md"), []byte("A"), 0o644); err != nil {
		t.Fatalf("seed alpha: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "beta.txt"), []byte("B"), 0o644); err != nil {
		t.Fatalf("seed beta: %v", err)
	}

	tool := &GlobFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"path":".","pattern":"*.md"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	proof, ok := ParseInspectionProof(result.Metadata)
	if !ok {
		t.Fatal("expected inspection proof metadata")
	}
	if proof.ToolName != "glob_files" || proof.InspectionKind != "file_glob" {
		t.Fatalf("proof = %+v", proof)
	}
	if proof.Count != 1 || proof.Empty {
		t.Fatalf("proof count/empty = %+v", proof)
	}
	if proof.Pattern != "*.md" {
		t.Fatalf("pattern = %q", proof.Pattern)
	}
}

func TestGlobFilesTool_Execute_TruncatedOutputPreservesTotalProofCount(t *testing.T) {
	ws := t.TempDir()
	for _, name := range []string{"alpha.md", "beta.md", "gamma.md"} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte("A"), 0o644); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}

	tool := &GlobFilesTool{}
	tctx := &Context{Workspace: ws}
	result, err := tool.Execute(context.Background(), `{"path":".","pattern":"*.md","limit":2}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	proof, ok := ParseInspectionProof(result.Metadata)
	if !ok {
		t.Fatal("expected inspection proof metadata")
	}
	if proof.Count != 3 {
		t.Fatalf("proof count = %d, want total matches 3", proof.Count)
	}
	if !strings.Contains(result.Output, "matched 3 files; showing first 2 due to limit") {
		t.Fatalf("output should report bounded display with total matches, got %q", result.Output)
	}
}
