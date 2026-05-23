package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// mockFS is an in-memory filesystem for testing tools.
type mockFS struct {
	files map[string][]byte
	dirs  map[string][]fs.DirEntry
}

func newMockFS() *mockFS {
	return &mockFS{files: make(map[string][]byte), dirs: make(map[string][]fs.DirEntry)}
}
func (m *mockFS) ReadFile(path string) ([]byte, error) {
	if data, ok := m.files[path]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}
func (m *mockFS) WriteFile(path string, data []byte, _ os.FileMode) error {
	m.files[path] = data
	return nil
}
func (m *mockFS) MkdirAll(_ string, _ os.FileMode) error { return nil }
func (m *mockFS) ReadDir(path string) ([]fs.DirEntry, error) {
	if entries, ok := m.dirs[path]; ok {
		return entries, nil
	}
	return nil, os.ErrNotExist
}
func (m *mockFS) Stat(path string) (fs.FileInfo, error) {
	if _, ok := m.files[path]; ok {
		return nil, nil // simplified
	}
	return nil, os.ErrNotExist
}
func (m *mockFS) Glob(_ string) ([]string, error)                           { return nil, nil }
func (m *mockFS) OpenFile(_ string, _ int, _ os.FileMode) (*os.File, error) { return nil, nil }
func (m *mockFS) Walk(_ string, _ filepath.WalkFunc) error                  { return nil }

// mockRunner records commands instead of executing them.
type mockRunner struct {
	stdout []byte
	stderr []byte
	err    error
	calls  []string
}

func (m *mockRunner) Run(_ context.Context, name string, args []string, _ string, _ []string) ([]byte, []byte, error) {
	m.calls = append(m.calls, name+" "+joinArgs(args))
	return m.stdout, m.stderr, m.err
}

func joinArgs(args []string) string {
	s := ""
	for _, a := range args {
		s += a + " "
	}
	return s
}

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

func TestWriteFileTool_Execute(t *testing.T) {
	ws := t.TempDir()
	tool := &WriteFileTool{}
	tctx := &Context{Workspace: ws} // real FS — write needs real file handles

	result, err := tool.Execute(context.Background(), `{"path": "out.txt", "content": "data"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
	// Verify via real filesystem.
	data, _ := os.ReadFile(filepath.Join(ws, "out.txt"))
	if string(data) != "data" {
		t.Errorf("written = %q", string(data))
	}
	proof, ok := ParseArtifactProof(result.Metadata)
	if !ok {
		t.Fatal("expected artifact proof metadata")
	}
	if proof.Path != "out.txt" || proof.ArtifactKind != "workspace_file" {
		t.Fatalf("proof = %+v", proof)
	}
	wantResolved, err := filepath.EvalSymlinks(filepath.Join(ws, "out.txt"))
	if err != nil {
		t.Fatalf("eval written path: %v", err)
	}
	gotResolved, err := filepath.EvalSymlinks(proof.ResolvedPath)
	if err != nil {
		t.Fatalf("eval proof path: %v", err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("resolved path = %q, want %q", gotResolved, wantResolved)
	}
	if !proof.ExactContentIncluded || proof.Content != "data" {
		t.Fatalf("proof exact content = %+v", proof)
	}
	if !strings.Contains(result.Output, `"proof_type":"artifact_write"`) {
		t.Fatalf("result output should carry structured proof, got %q", result.Output)
	}
}

func TestSourceReadArguments_NormalizeMissingURLFromExpectedSource(t *testing.T) {
	tctx := &Context{ExpectedSourceURLs: []string{"https://example.com"}}

	normalized, ok := tctx.NormalizeSourceReadArguments("http_fetch", `{}`)
	if !ok {
		t.Fatal("expected http_fetch args to be normalized")
	}
	if normalized != `{"url":"https://example.com"}` {
		t.Fatalf("normalized = %q", normalized)
	}
}

func TestSourceReadArguments_NormalizeMissingWebSearchQueryFromExpectedSource(t *testing.T) {
	tctx := &Context{ExpectedSourceURLs: []string{"https://example.com"}}

	normalized, ok := tctx.NormalizeSourceReadArguments("web_search", `{}`)
	if !ok {
		t.Fatal("expected web_search args to be normalized")
	}
	if normalized != `{"query":"https://example.com"}` {
		t.Fatalf("normalized = %q", normalized)
	}
}

func TestSourceReadArguments_DoesNotOverrideExistingTarget(t *testing.T) {
	tctx := &Context{ExpectedSourceURLs: []string{"https://example.com"}}

	normalized, ok := tctx.NormalizeSourceReadArguments("http_fetch", `{"url":"https://roboticus.ai"}`)
	if ok {
		t.Fatalf("unexpected normalization: %q", normalized)
	}
}

func TestArtifactWriteArguments_NormalizeSingleKeyPathMap(t *testing.T) {
	tctx := &Context{ExpectedArtifactPaths: []string{"tmp/acme-interview-prep-soak.md"}}

	normalized, ok := tctx.NormalizeArtifactWriteArguments("write_file", `{"/tmp/zzillia-interview-prep-soak.md":"# Acme"}`)
	if !ok {
		t.Fatal("expected malformed artifact write args to be normalized")
	}
	if normalized != `{"content":"# Acme","path":"tmp/acme-interview-prep-soak.md"}` {
		t.Fatalf("normalized = %q", normalized)
	}
}

func TestArtifactWriteArguments_NormalizeNestedContentArray(t *testing.T) {
	tctx := &Context{}

	normalized, ok := tctx.NormalizeArtifactWriteArguments("write_file", `{"path":"tmp/web-source-artifact-soak.md","content":[["# Acme Interview Prep\n"],["Agent workflows notes"]]}`)
	if !ok {
		t.Fatal("expected nested content array to normalize")
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(normalized), &got); err != nil {
		t.Fatalf("unmarshal normalized args: %v", err)
	}
	if got["path"] != "tmp/web-source-artifact-soak.md" {
		t.Fatalf("path = %q, want tmp/web-source-artifact-soak.md", got["path"])
	}
	if got["content"] != "# Acme Interview Prep\n\nAgent workflows notes" {
		t.Fatalf("content = %q", got["content"])
	}
}

func TestArtifactWriteArguments_FillsMissingExpectedPath(t *testing.T) {
	tctx := &Context{ExpectedArtifactPaths: []string{"tmp/web-source-artifact-soak.md"}}

	normalized, ok := tctx.NormalizeArtifactWriteArguments("write_file", `{"content":"# Acme Interview Prep\n\nAgent workflows notes."}`)
	if !ok {
		t.Fatal("expected missing artifact path to normalize from turn expectation")
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(normalized), &got); err != nil {
		t.Fatalf("unmarshal normalized args: %v", err)
	}
	if got["path"] != "tmp/web-source-artifact-soak.md" {
		t.Fatalf("path = %q, want tmp/web-source-artifact-soak.md", got["path"])
	}
	if got["content"] != "# Acme Interview Prep\n\nAgent workflows notes." {
		t.Fatalf("content = %q", got["content"])
	}
}

func TestArtifactWriteArguments_DoesNotNormalizeNonArtifactTool(t *testing.T) {
	tctx := &Context{ExpectedArtifactPaths: []string{"tmp/acme-interview-prep-soak.md"}}

	normalized, ok := tctx.NormalizeArtifactWriteArguments("http_fetch", `{"/tmp/out.md":"# Note"}`)
	if ok {
		t.Fatalf("unexpected normalization: %q", normalized)
	}
}

func TestWriteFileTool_AcceptsFilePathAlias(t *testing.T) {
	ws := t.TempDir()
	tool := &WriteFileTool{}
	tctx := &Context{Workspace: ws}

	result, err := tool.Execute(context.Background(), `{"file_path": "alias/out.md", "content": "# Alias"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
	data, err := os.ReadFile(filepath.Join(ws, "alias", "out.md"))
	if err != nil {
		t.Fatalf("read written alias path: %v", err)
	}
	if string(data) != "# Alias" {
		t.Fatalf("written = %q", string(data))
	}
	proof, ok := ParseArtifactProof(result.Metadata)
	if !ok {
		t.Fatal("expected artifact proof metadata")
	}
	if proof.Path != "alias/out.md" {
		t.Fatalf("proof path = %q, want alias/out.md", proof.Path)
	}
}

func TestWriteFileTool_RejectsMissingPath(t *testing.T) {
	tool := &WriteFileTool{}
	_, err := tool.Execute(context.Background(), `{"content":"data"}`, &Context{Workspace: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "path is required") {
		t.Fatalf("error = %v, want path is required", err)
	}
}

func TestWriteFileTool_RejectsProtectedSourceArtifact(t *testing.T) {
	ws := t.TempDir()
	tool := &WriteFileTool{}
	tctx := &Context{
		Workspace:              ws,
		ProtectedReadOnlyPaths: []string{"requirements.txt"},
	}

	_, err := tool.Execute(context.Background(), `{"path": "requirements.txt", "content": "mutated"}`, tctx)
	if err == nil {
		t.Fatal("expected protected source artifact rejection")
	}
	if !strings.Contains(err.Error(), "prompt-declared source artifact") {
		t.Fatalf("error = %v", err)
	}
}

func TestReadFileTool_Execute_EmitsArtifactReadProof(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "input.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	tool := &ReadFileTool{}
	tctx := &Context{Workspace: ws}

	result, err := tool.Execute(context.Background(), `{"path":"input.txt"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
	if result.Output != "hello" {
		t.Fatalf("output = %q, want hello", result.Output)
	}
	proof, ok := ParseArtifactReadProof(result.Metadata)
	if !ok {
		t.Fatal("expected artifact read proof metadata")
	}
	if proof.Path != "input.txt" || proof.ArtifactKind != "workspace_file" {
		t.Fatalf("proof = %+v", proof)
	}
	if !proof.ExactContentIncluded || proof.Content != "hello" {
		t.Fatalf("proof exact content = %+v", proof)
	}
}

func TestObsidianWriteTool_Execute(t *testing.T) {
	vault := t.TempDir()
	tool := &ObsidianWriteTool{VaultPath: vault}
	tctx := &Context{
		Workspace:    t.TempDir(),
		AllowedPaths: []string{vault},
	}

	result, err := tool.Execute(context.Background(), `{"path":"Projects/Daily Note","content":"# Notes"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
	data, err := os.ReadFile(filepath.Join(vault, "Projects", "Daily Note.md"))
	if err != nil {
		t.Fatalf("read written note: %v", err)
	}
	if string(data) != "# Notes" {
		t.Fatalf("written note = %q, want %q", string(data), "# Notes")
	}
	proof, ok := ParseArtifactProof(result.Metadata)
	if !ok {
		t.Fatal("expected artifact proof metadata")
	}
	if proof.Path != "Projects/Daily Note.md" || proof.ArtifactKind != "obsidian_note" {
		t.Fatalf("proof = %+v", proof)
	}
	wantResolved, err := filepath.EvalSymlinks(filepath.Join(vault, "Projects", "Daily Note.md"))
	if err != nil {
		t.Fatalf("eval written note path: %v", err)
	}
	gotResolved, err := filepath.EvalSymlinks(proof.ResolvedPath)
	if err != nil {
		t.Fatalf("eval proof path: %v", err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("resolved path = %q, want %q", gotResolved, wantResolved)
	}
	if !proof.ExactContentIncluded || proof.Content != "# Notes" {
		t.Fatalf("proof exact content = %+v", proof)
	}
}

func TestObsidianWriteTool_ExecuteExplicitAllowedVaultPath(t *testing.T) {
	configuredVault := t.TempDir()
	explicitVault := t.TempDir()
	tool := &ObsidianWriteTool{VaultPath: configuredVault}
	tctx := &Context{
		Workspace:    t.TempDir(),
		AllowedPaths: []string{explicitVault},
	}

	result, err := tool.Execute(context.Background(), fmt.Sprintf(`{"vault_path":%q,"path":"People/Jonathan Machen","content":"# Public Dossier"}`, explicitVault), tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if _, err := os.Stat(filepath.Join(configuredVault, "People", "Jonathan Machen.md")); !os.IsNotExist(err) {
		t.Fatalf("configured vault should not receive explicit destination write, stat err=%v", err)
	}
	data, err := os.ReadFile(filepath.Join(explicitVault, "People", "Jonathan Machen.md"))
	if err != nil {
		t.Fatalf("read explicit vault note: %v", err)
	}
	if string(data) != "# Public Dossier" {
		t.Fatalf("written note = %q, want explicit content", string(data))
	}
	proof, ok := ParseArtifactProof(result.Metadata)
	if !ok {
		t.Fatal("expected artifact proof metadata")
	}
	wantResolved, err := filepath.EvalSymlinks(filepath.Join(explicitVault, "People", "Jonathan Machen.md"))
	if err != nil {
		t.Fatalf("eval explicit path: %v", err)
	}
	gotResolved, err := filepath.EvalSymlinks(proof.ResolvedPath)
	if err != nil {
		t.Fatalf("eval proof path: %v", err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("resolved path = %q, want %q", gotResolved, wantResolved)
	}
}

func TestObsidianWriteTool_ExecuteExplicitAllowedVaultPathWithoutConfiguredDefault(t *testing.T) {
	explicitVault := t.TempDir()
	tool := &ObsidianWriteTool{}
	tctx := &Context{
		Workspace:    t.TempDir(),
		AllowedPaths: []string{explicitVault},
	}

	_, err := tool.Execute(context.Background(), fmt.Sprintf(`{"vault_path":%q,"path":"Research/Public Footprint","content":"# Public Footprint"}`, explicitVault), tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(explicitVault, "Research", "Public Footprint.md"))
	if err != nil {
		t.Fatalf("read explicit vault note: %v", err)
	}
	if string(data) != "# Public Footprint" {
		t.Fatalf("written note = %q, want explicit content", string(data))
	}
}

func TestObsidianWriteTool_UsesResolvedDestinationRootBeforeConfiguredVault(t *testing.T) {
	configuredVault := t.TempDir()
	destinationVault := t.TempDir()
	tool := &ObsidianWriteTool{VaultPath: configuredVault}
	tctx := &Context{
		Workspace:       t.TempDir(),
		DestinationRoot: destinationVault,
		AllowedPaths:    []string{destinationVault},
	}

	_, err := tool.Execute(context.Background(), `{"path":"Jonathan Machen - Public Footprint","content":"# Public Footprint"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if _, err := os.Stat(filepath.Join(configuredVault, "Jonathan Machen - Public Footprint.md")); !os.IsNotExist(err) {
		t.Fatalf("configured vault should not receive active destination write, stat err=%v", err)
	}
	data, err := os.ReadFile(filepath.Join(destinationVault, "Jonathan Machen - Public Footprint.md"))
	if err != nil {
		t.Fatalf("read destination note: %v", err)
	}
	if string(data) != "# Public Footprint" {
		t.Fatalf("written note = %q, want destination content", string(data))
	}
}

func TestObsidianWriteTool_RejectsExplicitUnallowedVaultPath(t *testing.T) {
	tool := &ObsidianWriteTool{VaultPath: t.TempDir()}
	tctx := &Context{
		Workspace:    t.TempDir(),
		AllowedPaths: []string{t.TempDir()},
	}
	unallowed := filepath.Join(t.TempDir(), "Vault")

	_, err := tool.Execute(context.Background(), fmt.Sprintf(`{"vault_path":%q,"path":"Note","content":"# Notes"}`, unallowed), tctx)
	if err == nil {
		t.Fatal("expected explicit unallowed vault_path to fail")
	}
	if !strings.Contains(err.Error(), "vault_path must be an explicit allowed absolute path") {
		t.Fatalf("error = %v", err)
	}
}

func TestObsidianWriteTool_RejectsProtectedSourceArtifact(t *testing.T) {
	vault := t.TempDir()
	tool := &ObsidianWriteTool{VaultPath: vault}
	tctx := &Context{
		Workspace:              t.TempDir(),
		AllowedPaths:           []string{vault},
		ProtectedReadOnlyPaths: []string{"Projects/Daily Note.md"},
	}

	_, err := tool.Execute(context.Background(), `{"path":"Projects/Daily Note","content":"# mutated"}`, tctx)
	if err == nil {
		t.Fatal("expected protected source artifact rejection")
	}
	if !strings.Contains(err.Error(), "prompt-declared source artifact") {
		t.Fatalf("error = %v", err)
	}
}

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
	tctx := &Context{Workspace: "/workspace", Runner: mr}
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
