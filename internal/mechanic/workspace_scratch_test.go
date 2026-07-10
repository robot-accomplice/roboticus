package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestWorkspaceScratch_ConventionSweptQuarantined pins item-5: files following the
// explicit disposable-scratch naming convention (*.scratch.md / *.scratch.txt) are
// swept by the workspace domain — proposed in check mode, quarantined (reversible,
// never hard-deleted) on apply — while ordinary content with the same base
// extension (.md/.txt) is NEVER touched. The convention is the "real naming
// convention" the conservative rule requires: only files that opt in are acted on,
// so there is no name-matching guess about the operator's working files.
func TestWorkspaceScratch_ConventionSweptQuarantined(t *testing.T) {
	root := t.TempDir()
	scratch := filepath.Join(root, "session-cost-2026-07-09.scratch.md")
	scratch2 := filepath.Join(root, "throwaway.scratch.txt")
	keepMD := filepath.Join(root, "design-notes.md") // ordinary content — must survive
	keepTXT := filepath.Join(root, "todo.txt")       // ordinary content — must survive
	for _, p := range []string{scratch, scratch2, keepMD, keepTXT} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	d := workspaceDomain{root: root}

	// Check mode proposes the scratch files and nothing else, mutating nothing.
	rep, err := d.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("propose error: %v", err)
	}
	if len(rep.Applied) != 0 {
		t.Fatal("check mode must not move anything")
	}
	proposed := map[string]bool{}
	for _, a := range rep.Proposed {
		proposed[a.Summary] = true
	}
	if len(rep.Proposed) != 2 {
		t.Fatalf("expected exactly the 2 scratch files proposed; got %d: %v", len(rep.Proposed), rep.Proposed)
	}
	for _, keep := range []string{keepMD, keepTXT} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("ordinary content must survive check: %v", err)
		}
	}

	// Apply quarantines (moves) the scratch files; ordinary content untouched.
	rep2, err := d.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("apply error: %v", err)
	}
	if len(rep2.Applied) != 2 {
		t.Fatalf("apply should quarantine both scratch files; got %d", len(rep2.Applied))
	}
	for _, gone := range []string{scratch, scratch2} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("scratch file should have been moved out of root: %s", gone)
		}
	}
	for _, keep := range []string{keepMD, keepTXT} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("apply DESTROYED ordinary content %q: %v", keep, err)
		}
	}
	// Reversible: the quarantine dir holds the moved scratch files.
	q := filepath.Join(root, workspaceQuarantineSubdir)
	if _, err := os.Stat(filepath.Join(q, filepath.Base(scratch))); err != nil {
		t.Fatalf("quarantined scratch file must be recoverable: %v", err)
	}
}
