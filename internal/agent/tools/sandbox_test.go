package tools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidatePath(t *testing.T) {
	tmpDir := t.TempDir()

	tests := []struct {
		name      string
		path      string
		workspace string
		snapshot  *ToolSandboxSnapshot
		wantErr   bool
	}{
		{
			name:      "relative path within workspace",
			path:      "subdir/file.txt",
			workspace: tmpDir,
			wantErr:   false,
		},
		{
			name:      "absolute path within workspace",
			path:      filepath.Join(tmpDir, "subdir/file.txt"),
			workspace: tmpDir,
			wantErr:   false,
		},
		{
			name:      "path escapes workspace",
			path:      "../../../etc/passwd",
			workspace: tmpDir,
			wantErr:   true,
		},
		{
			name:      "absolute path outside workspace",
			path:      testPathOutside(t, tmpDir, "etc", "passwd"),
			workspace: tmpDir,
			wantErr:   true,
		},
		{
			name:      "workspace itself is valid",
			path:      ".",
			workspace: tmpDir,
			wantErr:   false,
		},
		{
			name:      "empty workspace errors",
			path:      "file.txt",
			workspace: "",
			wantErr:   true,
		},
		{
			name:      "allowed paths constraint - within",
			path:      filepath.Join(tmpDir, "allowed/file.txt"),
			workspace: tmpDir,
			snapshot: &ToolSandboxSnapshot{
				AllowedPaths: []string{filepath.Join(tmpDir, "allowed")},
			},
			wantErr: false,
		},
		{
			name:      "allowed paths do not narrow workspace root",
			path:      filepath.Join(tmpDir, "forbidden/file.txt"),
			workspace: tmpDir,
			snapshot: &ToolSandboxSnapshot{
				AllowedPaths: []string{filepath.Join(tmpDir, "allowed")},
			},
			wantErr: false,
		},
		{
			name:      "no snapshot means no extra restriction",
			path:      filepath.Join(tmpDir, "any/path.txt"),
			workspace: tmpDir,
			snapshot:  nil,
			wantErr:   false,
		},
		{
			name:      "dot-dot segments cleaned still escaping",
			path:      filepath.Join(tmpDir, "sub/../../.."),
			workspace: tmpDir,
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePath(tt.path, tt.workspace, tt.snapshot)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidatePath() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestResolvePathAndValidatePath_ShareAllowedAbsoluteSemantics(t *testing.T) {
	tmpDir := t.TempDir()
	allowedDir := filepath.Join(tmpDir, "..", "external-allowed")
	target := filepath.Join(allowedDir, "notes.txt")
	snapshot := &ToolSandboxSnapshot{AllowedPaths: []string{allowedDir}}

	resolved, err := ResolvePath(target, tmpDir, snapshot)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	if resolved != canonicalSandboxPath(target) {
		t.Fatalf("resolved = %q, want %q", resolved, canonicalSandboxPath(target))
	}

	if err := ValidatePath(target, tmpDir, snapshot); err != nil {
		t.Fatalf("ValidatePath: %v", err)
	}
}

func TestResolvePath_AbsoluteWorkspacePathSurvivesExtraAllowedPaths(t *testing.T) {
	workspace := t.TempDir()
	externalAllowed := t.TempDir()
	target := filepath.Join(workspace, "project")
	snapshot := &ToolSandboxSnapshot{AllowedPaths: []string{externalAllowed}}

	resolved, err := ResolvePath(target, workspace, snapshot)
	if err != nil {
		t.Fatalf("ResolvePath absolute workspace path with extra allowed paths: %v", err)
	}
	if resolved != canonicalSandboxPath(target) {
		t.Fatalf("resolved = %q, want %q", resolved, canonicalSandboxPath(target))
	}
}

func TestResolvePath_AllowsCaseVariantAbsolutePathWithinAllowedRoot(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("case-variant allowlist semantics only apply on case-insensitive platforms")
	}
	tmpDir := t.TempDir()
	allowedDir := filepath.Join(tmpDir, "AllowedRoot")
	if err := os.MkdirAll(allowedDir, 0o755); err != nil {
		t.Fatalf("mkdir allowed dir: %v", err)
	}
	allowedDir = canonicalSandboxPath(allowedDir)
	target := filepath.Join(allowedDir, "notes.txt")
	snapshot := &ToolSandboxSnapshot{AllowedPaths: []string{strings.ToLower(allowedDir)}}

	resolved, err := ResolvePath(target, tmpDir, snapshot)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	if resolved != filepath.Clean(target) {
		t.Fatalf("resolved = %q, want %q", resolved, filepath.Clean(target))
	}
}

func TestValidatePath_AllowsFutureChildUnderSymlinkedWorkspaceRoot(t *testing.T) {
	parent := t.TempDir()
	realRoot := filepath.Join(parent, "real-root")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatalf("mkdir real root: %v", err)
	}
	aliasRoot := filepath.Join(parent, "alias-root")
	if err := os.Symlink(realRoot, aliasRoot); err != nil {
		t.Skipf("symlink unsupported in this environment: %v", err)
	}

	target := filepath.Join(aliasRoot, "nested", "future.txt")
	if err := ValidatePath(target, aliasRoot, nil); err != nil {
		t.Fatalf("ValidatePath under symlinked workspace root: %v", err)
	}
}

func TestResolvePath_AllowsFutureChildUnderSymlinkedAllowedRoot(t *testing.T) {
	parent := t.TempDir()
	realRoot := filepath.Join(parent, "real-root")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatalf("mkdir real root: %v", err)
	}
	aliasRoot := filepath.Join(parent, "alias-root")
	if err := os.Symlink(realRoot, aliasRoot); err != nil {
		t.Skipf("symlink unsupported in this environment: %v", err)
	}

	workspace := filepath.Join(parent, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	target := filepath.Join(aliasRoot, "Projects", "Daily Note.md")
	snapshot := &ToolSandboxSnapshot{AllowedPaths: []string{aliasRoot}}
	resolved, err := ResolvePath(target, workspace, snapshot)
	if err != nil {
		t.Fatalf("ResolvePath under symlinked allowed root: %v", err)
	}
	if !pathWithinSandboxRoot(resolved, realRoot) {
		t.Fatalf("resolved path %q should stay under canonical real root %q", resolved, realRoot)
	}
}

func TestNormalizeWorkspaceRelPath(t *testing.T) {
	tmpDir := t.TempDir()

	tests := []struct {
		name      string
		path      string
		workspace string
		want      string
		wantErr   bool
	}{
		{
			name:      "relative path",
			path:      "subdir/file.txt",
			workspace: tmpDir,
			want:      filepath.Join(tmpDir, "subdir/file.txt"),
			wantErr:   false,
		},
		{
			name:      "absolute path in workspace",
			path:      filepath.Join(tmpDir, "file.txt"),
			workspace: tmpDir,
			want:      filepath.Join(tmpDir, "file.txt"),
			wantErr:   false,
		},
		{
			name:      "escaping relative path",
			path:      "../../etc/passwd",
			workspace: tmpDir,
			wantErr:   true,
		},
		{
			name:      "empty workspace",
			path:      "file.txt",
			workspace: "",
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeWorkspaceRelPath(tt.path, tt.workspace)
			if (err != nil) != tt.wantErr {
				t.Errorf("NormalizeWorkspaceRelPath() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("NormalizeWorkspaceRelPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSandboxConstants(t *testing.T) {
	if MaxFileBytes != 1<<20 {
		t.Errorf("MaxFileBytes = %d, want 1 MiB", MaxFileBytes)
	}
	if MaxSearchResults != 100 {
		t.Errorf("MaxSearchResults = %d, want 100", MaxSearchResults)
	}
	if MaxWalkFiles != 5000 {
		t.Errorf("MaxWalkFiles = %d, want 5000", MaxWalkFiles)
	}
}

func TestToolSandboxSnapshotFields(t *testing.T) {
	// Ensure ToolSandboxSnapshot is constructible with all fields.
	dir, _ := os.Getwd()
	s := ToolSandboxSnapshot{
		AllowedPaths:      []string{dir},
		MaxFileBytes:      MaxFileBytes,
		ReadOnly:          true,
		ScriptConfinement: true,
	}
	if !s.ReadOnly {
		t.Error("expected ReadOnly = true")
	}
	if s.MaxFileBytes != MaxFileBytes {
		t.Error("MaxFileBytes mismatch")
	}
}

// TestSandboxRefusalsAreTyped pins that a confinement refusal is identifiable as such
// WITHOUT reading its message.
//
// Every one of these refusals used to be an untyped fmt.Errorf, so by the time it reached the
// tool ledger it was status="error" -- the same bucket as a tool that genuinely broke -- and its
// only distinguishing feature was English prose. Downstream that produced a marker list
// (internal/pipeline: "absolute paths must be in allowed_paths list", "not in allowed paths",
// "home-directory shortcuts are not allowed", ...) re-deriving by substring match a fact this
// package already knew. Reword any message here and the match silently stops working.
//
// It is the same defect the exec-kill path removed by inspecting a typed *exec.ExitError instead
// of matching "signal: killed", and the same one removed from toolResultSignalsFailure. The
// benchmark needs it because a sandbox refusal is a FRAMEWORK fault, while a tool failing on the
// model's own bad arguments is a model fault, and scoring the first as the second is how a CODING
// baseline collapsed from 0.76 to 0.21 and was recorded as the model's quality.
func TestSandboxRefusalsAreTyped(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "elsewhere.txt")

	t.Run("refusals are ErrSandboxDenied", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
		}{
			{"home shortcut", secondArg(ResolvePath("~/secrets.txt", workspace, nil))},
			{"absolute outside allowed paths", secondArg(ResolvePath(outside, workspace, nil))},
			{"relative escape", ValidatePath("../../etc/passwd", workspace, nil)},
			{"resolves outside workspace", secondArg(NormalizeWorkspaceRelPath("../oops", workspace))},
			{"not in allowed paths", ValidatePath("sub/file.txt", workspace,
				&ToolSandboxSnapshot{AllowedPaths: []string{filepath.Join(workspace, "other")}})},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.err == nil {
					t.Fatal("expected a refusal, got nil; the case no longer exercises confinement")
				}
				if !errors.Is(tc.err, ErrSandboxDenied) {
					t.Errorf("error %q is not identifiable as a sandbox refusal without reading "+
						"its text, which is what forces callers into substring matching", tc.err)
				}
			})
		}
	})

	// Misconfiguration is NOT a refusal. Conflating them would have the benchmark report a
	// framework fault for what is a caller bug, and would let a real setup error hide inside a
	// category that means "confinement worked as designed".
	t.Run("misconfiguration is not a refusal", func(t *testing.T) {
		err := ValidatePath("anything", "", nil)
		if err == nil {
			t.Fatal("an empty workspace must still be an error")
		}
		if errors.Is(err, ErrSandboxDenied) {
			t.Error("an empty workspace is a caller bug, not confinement refusing a path")
		}
	})
}

// secondArg drops a (string, error) pair's value so the table above can hold the error alone.
func secondArg(_ string, err error) error { return err }

// A symlink inside the workspace that points outside it is clean lexically, so only symlink
// resolution catches it. Before the fix, "escape/secret" read a file outside the workspace while
// the same file by absolute path was refused: the two forms of one path got different answers.
func TestResolvePath_RelativePathThroughOutsideSymlinkIsDenied(t *testing.T) {
	ws, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, rel := range []string{"escape/secret", "escape", "escape/new-file"} {
		if _, err := ResolvePath(rel, ws, nil); !errors.Is(err, ErrSandboxDenied) {
			t.Errorf("ResolvePath(%q) err = %v, want ErrSandboxDenied", rel, err)
		}
		if err := ValidatePath(rel, ws, nil); !errors.Is(err, ErrSandboxDenied) {
			t.Errorf("ValidatePath(%q) err = %v, want ErrSandboxDenied", rel, err)
		}
	}
}

// The same symlink is allowed when its target is an allowed path: relative and absolute forms
// must agree, so the fix must not refuse what allowed_paths grants.
func TestResolvePath_RelativePathThroughSymlinkToAllowedPathIsAllowed(t *testing.T) {
	ws, allowed := t.TempDir(), t.TempDir()
	if err := os.Symlink(allowed, filepath.Join(ws, "shared")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	snap := &ToolSandboxSnapshot{AllowedPaths: []string{allowed}}
	got, err := ResolvePath("shared/file", ws, snap)
	if err != nil {
		t.Fatalf("ResolvePath err = %v", err)
	}
	if want := filepath.Join(ws, "shared", "file"); got != want {
		t.Errorf("ResolvePath = %q, want the workspace-anchored %q", got, want)
	}
}

// A symlink that stays inside the workspace keeps working, and the returned path keeps its
// lexical workspace form.
func TestResolvePath_RelativePathThroughInsideSymlinkIsAllowed(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(ws, "real"), filepath.Join(ws, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, err := ResolvePath("link/a.txt", ws, nil)
	if err != nil {
		t.Fatalf("ResolvePath err = %v", err)
	}
	if want := filepath.Join(ws, "link", "a.txt"); got != want {
		t.Errorf("ResolvePath = %q, want %q", got, want)
	}
}
