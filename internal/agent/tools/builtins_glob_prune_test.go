// Code organization: part of package tools, split by responsibility to honor the ~500-line cap.
package tools

import (
	"os"
	"path/filepath"
	"testing"
)

// A recursive glob must not descend into machine-generated trees. The visited-entry cap does not
// save us: filepath.Walk reads and sorts a directory's whole entry list before the callback sees
// any of it, so one node_modules costs seconds before the counter moves. Measured (KOP-93 (#326) soak,
// 2026-08-08): glob_files(**/*.md) over ~/code took 51,455ms against 256ms for the same pattern in
// one repository -- 87% of all tool execution time in a six-hour run.
func TestGlobFiles_PrunesMachineGeneratedTrees(t *testing.T) {
	root := t.TempDir()
	mk := func(rel string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("README.md")
	mk("docs/guide.md")
	mk("node_modules/pkg/readme.md")
	mk(".git/hooks/notes.md")
	mk("__pycache__/cached.md")

	matches, _, err := globFilesWithPattern(OSFileSystem{}, root, "**/*.md", 50)
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	got := map[string]bool{}
	for _, m := range matches {
		rel, _ := filepath.Rel(root, m)
		got[rel] = true
	}
	if !got["README.md"] || !got[filepath.Join("docs", "guide.md")] {
		t.Fatalf("authored files must still match; got %v", got)
	}
	for _, pruned := range []string{
		filepath.Join("node_modules", "pkg", "readme.md"),
		filepath.Join(".git", "hooks", "notes.md"),
		filepath.Join("__pycache__", "cached.md"),
	} {
		if got[pruned] {
			t.Errorf("%s was walked; that subtree should have been pruned before its readdir", pruned)
		}
	}
}

// Pointing the glob AT a pruned directory is an explicit request and must still work: pruning the
// root would turn "search node_modules" into a silent empty answer, which is worse than slow.
func TestGlobFiles_DoesNotPruneTheRootItself(t *testing.T) {
	root := filepath.Join(t.TempDir(), "node_modules")
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "readme.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	matches, _, err := globFilesWithPattern(OSFileSystem{}, root, "**/*.md", 50)
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("an explicit glob of node_modules must return its files, got %v", matches)
	}
}
