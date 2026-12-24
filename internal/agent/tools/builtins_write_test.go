// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

	normalized, ok := tctx.NormalizeSourceReadArguments("http_fetch", `{"url":"https://kopos.ai"}`)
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

	result, err := tool.Execute(context.Background(), fmt.Sprintf(`{"vault_path":%q,"path":"People/Jordan Kessler","content":"# Public Dossier"}`, explicitVault), tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if _, err := os.Stat(filepath.Join(configuredVault, "People", "Jordan Kessler.md")); !os.IsNotExist(err) {
		t.Fatalf("configured vault should not receive explicit destination write, stat err=%v", err)
	}
	data, err := os.ReadFile(filepath.Join(explicitVault, "People", "Jordan Kessler.md"))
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
	wantResolved, err := filepath.EvalSymlinks(filepath.Join(explicitVault, "People", "Jordan Kessler.md"))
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

	_, err := tool.Execute(context.Background(), `{"path":"Jordan Kessler - Public Footprint","content":"# Public Footprint"}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if _, err := os.Stat(filepath.Join(configuredVault, "Jordan Kessler - Public Footprint.md")); !os.IsNotExist(err) {
		t.Fatalf("configured vault should not receive active destination write, stat err=%v", err)
	}
	data, err := os.ReadFile(filepath.Join(destinationVault, "Jordan Kessler - Public Footprint.md"))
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

func TestWriteAndEditFileTool_RejectForbiddenWritePathsNormalized(t *testing.T) {
	ws := t.TempDir()
	mainPath := filepath.Join(ws, "main.go")
	orig := "package main\nfunc main() {}\n"
	if err := os.WriteFile(mainPath, []byte(orig), 0o644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}

	cases := []struct {
		name      string
		forbidden string
		targets   []string
	}{
		{
			name:      "relative forbidden blocks relative, traversal, and absolute",
			forbidden: "./main.go",
			targets:   []string{"./main.go", "main.go", "sub/../main.go", mainPath},
		},
		{
			name:      "absolute forbidden blocks relative and absolute",
			forbidden: mainPath,
			targets:   []string{"main.go", "./main.go", mainPath},
		},
	}

	writeTool := &WriteFileTool{}
	editTool := &EditFileTool{}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tctx := &Context{
				Workspace:           ws,
				AllowedPaths:        []string{ws},
				ForbiddenWritePaths: []string{tc.forbidden},
			}
			for _, target := range tc.targets {
				_, err := writeTool.Execute(context.Background(), fmt.Sprintf(`{"path":%q,"content":"mutated"}`, target), tctx)
				if err == nil {
					t.Fatalf("WriteFileTool(%q) succeeded, want error for forbidden path %q", target, tc.forbidden)
				}
				if !strings.Contains(err.Error(), "user asked not to change") {
					t.Fatalf("WriteFileTool(%q) error = %q, want user-forbade wording", target, err.Error())
				}

				_, err = editTool.Execute(context.Background(), fmt.Sprintf(`{"path":%q,"old_text":"main() {}","new_text":"main() { panic(1) }"}`, target), tctx)
				if err == nil {
					t.Fatalf("EditFileTool(%q) succeeded, want error for forbidden path %q", target, tc.forbidden)
				}
				if !strings.Contains(err.Error(), "user asked not to change") {
					t.Fatalf("EditFileTool(%q) error = %q, want user-forbade wording", target, err.Error())
				}
			}
		})
	}

	// Leading-slash "/main.go" with ExpectedArtifactPaths normalization must also be refused.
	t.Run("leading slash /main.go is refused", func(t *testing.T) {
		tctx := &Context{
			Workspace:             ws,
			AllowedPaths:          []string{ws},
			ExpectedArtifactPaths: []string{"./main.go"},
			ForbiddenWritePaths:   []string{"./main.go"},
		}
		if _, err := writeTool.Execute(context.Background(), `{"path":"/main.go","content":"mutated"}`, tctx); err == nil {
			t.Fatal("WriteFileTool(/main.go) succeeded, want error")
		}
		if _, err := editTool.Execute(context.Background(), `{"path":"/main.go","old_text":"main() {}","new_text":"main() { panic(1) }"}`, tctx); err == nil {
			t.Fatal("EditFileTool(/main.go) succeeded, want error")
		}
	})

	gotBytes, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if string(gotBytes) != orig {
		t.Fatalf("main.go was modified: got %q, want %q", string(gotBytes), orig)
	}
}

func TestObsidianWriteTool_RejectsForbiddenWritePathResolved(t *testing.T) {
	vault := t.TempDir()
	absNote := filepath.Join(vault, "Projects", "Daily Note.md")
	tool := &ObsidianWriteTool{VaultPath: vault}
	tctx := &Context{
		Workspace:           t.TempDir(),
		AllowedPaths:        []string{vault},
		ForbiddenWritePaths: []string{absNote},
	}
	_, err := tool.Execute(context.Background(), `{"path":"Projects/Daily Note","content":"# mutated"}`, tctx)
	if err == nil {
		t.Fatal("expected ObsidianWriteTool to reject forbidden absolute path via relative spelling")
	}
	if !strings.Contains(err.Error(), "user asked not to change") {
		t.Fatalf("error = %v, want user-forbade wording", err)
	}
}
