package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// actionRelpaths extracts the leading relpath token from each action Summary.
// Summaries are formatted "<relpath>: <why>" so the test asserts on the file set
// without coupling to the human-readable reason text.
func actionRelpaths(actions []Action) []string {
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		name := a.Summary
		if i := strings.Index(name, ":"); i >= 0 {
			name = name[:i]
		}
		out = append(out, strings.TrimSpace(name))
	}
	return out
}

// detritusNames are the unambiguous mechanical-detritus fixtures seeded into a
// throwaway workspace. Each is a signature the workspace domain flags by SHAPE
// (OS/editor cruft), never by name/age: a cleanup that matched on NAMES once swept up an
// operator persona file, so names and codenames are never the signal.
var detritusNames = []string{
	".DS_Store",
	"Thumbs.db",
	"draft.md~",
	"session.swp",
	"notes.swo",
	"build.tmp",
	"cache.temp",
}

// legitNames are real working files that MUST never be flagged: real content, a
// config, and — critically — files that merely LOOK unusual (unknown extension,
// no extension) so a false positive is impossible.
var legitNames = []string{
	"note.md",
	"roboticus.toml",
	"data.parquet",     // unknown extension — must not be flagged
	"LICENSE",          // no extension — must not be flagged
	"archive.tmpx",     // ".tmpx" is NOT ".tmp" — whole-suffix match only
	"important.tmp.md", // ends in .md, not .tmp — must not be flagged
}

// seedWorkspace builds a throwaway workspace under t.TempDir with detritus, legit
// files, a subdir holding user content, and a dotdir that must be skipped.
func seedWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range detritusNames {
		writeFile(t, filepath.Join(root, name), "x")
	}
	for _, name := range legitNames {
		writeFile(t, filepath.Join(root, name), "real content")
	}
	// User content in a real subdir — never recursed into, never flagged.
	sub := filepath.Join(root, "project")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	writeFile(t, filepath.Join(sub, ".DS_Store"), "x") // even detritus in a subdir is left alone (non-recursive)
	writeFile(t, filepath.Join(sub, "code.go"), "package main")
	// A dotdir (e.g. .git) at the root must be skipped entirely.
	dotdir := filepath.Join(root, ".git")
	if err := os.MkdirAll(dotdir, 0o700); err != nil {
		t.Fatalf("mkdir dotdir: %v", err)
	}
	writeFile(t, filepath.Join(dotdir, "config.tmp"), "x")
	return root
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be gone; stat err=%v", path, err)
	}
}

// TestWorkspaceDomain_Propose_ListsDetritusNoMutation proves propose mode
// (apply=false) lists EXACTLY the detritus, omits every legit file, and mutates
// nothing on disk.
func TestWorkspaceDomain_Propose_ListsDetritusNoMutation(t *testing.T) {
	root := seedWorkspace(t)
	dom := workspaceDomain{root: root}

	rep, err := dom.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}
	if dom.Tier() != TierProposeOnly {
		t.Fatalf("workspace domain must be propose-only; got %v", dom.Tier())
	}
	if len(rep.Applied) != 0 {
		t.Fatalf("propose mode must not apply; got Applied=%+v", rep.Applied)
	}

	gotNames := actionRelpaths(rep.Proposed)
	wantNames := append([]string(nil), detritusNames...)
	sort.Strings(gotNames)
	sort.Strings(wantNames)
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("proposed detritus mismatch:\n got=%v\nwant=%v", gotNames, wantNames)
	}

	// Every proposed action carries a reversal note (Rule 14).
	for _, a := range rep.Proposed {
		if strings.TrimSpace(a.Reversal) == "" {
			t.Fatalf("proposed action missing reversal: %+v", a)
		}
	}

	// Nothing moved: every detritus AND legit file still on disk; no quarantine dir.
	for _, name := range detritusNames {
		mustExist(t, filepath.Join(root, name))
	}
	for _, name := range legitNames {
		mustExist(t, filepath.Join(root, name))
	}
	if _, err := os.Stat(filepath.Join(root, workspaceQuarantineSubdir)); !os.IsNotExist(err) {
		t.Fatalf("propose mode must not create quarantine dir; stat err=%v", err)
	}
}

// TestWorkspaceDomain_Apply_MovesToQuarantineIdempotent proves apply mode moves
// each detritus file into the quarantine dir (reversible), leaves legit files
// untouched, and is idempotent on re-run.
func TestWorkspaceDomain_Apply_MovesToQuarantineIdempotent(t *testing.T) {
	root := seedWorkspace(t)
	dom := workspaceDomain{root: root}

	rep, err := dom.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("Repair(apply): %v", err)
	}
	if len(rep.Applied) != len(detritusNames) {
		t.Fatalf("expected %d applied moves; got %d (%+v)", len(detritusNames), len(rep.Applied), rep.Applied)
	}

	quarantine := filepath.Join(root, workspaceQuarantineSubdir)
	for _, name := range detritusNames {
		mustNotExist(t, filepath.Join(root, name))    // original gone
		mustExist(t, filepath.Join(quarantine, name)) // quarantine copy present
	}
	// Reversal path must point at the actual quarantine location.
	for _, a := range rep.Applied {
		if !strings.Contains(a.Reversal, quarantine) {
			t.Fatalf("applied reversal must reference quarantine path %q; got %+v", quarantine, a)
		}
	}
	// Legit files untouched.
	for _, name := range legitNames {
		mustExist(t, filepath.Join(root, name))
	}

	// Idempotent: a second apply finds nothing to move.
	rep2, err := dom.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("Repair(apply re-run): %v", err)
	}
	if len(rep2.Applied) != 0 || len(rep2.Proposed) != 0 {
		t.Fatalf("re-run must be a no-op; got Applied=%+v Proposed=%+v", rep2.Applied, rep2.Proposed)
	}
}

// TestWorkspaceDomain_Safety_NoFalsePositivesNoEscape proves the conservative
// contract: a legit file that merely looks unusual (unknown ext, large, old) is
// never flagged, subdir/dotdir contents are never touched, and nothing outside
// the root is ever considered.
func TestWorkspaceDomain_Safety_NoFalsePositivesNoEscape(t *testing.T) {
	root := seedWorkspace(t)

	// An "old + large + unknown extension" file: none of those are signatures.
	odd := filepath.Join(root, "huge.bin")
	writeFile(t, odd, strings.Repeat("z", 4096))
	old := filepath.Join(root, "ancient.dat")
	writeFile(t, old, "x")
	_ = os.Chtimes(old, time.Unix(1, 0), time.Unix(1, 0))

	// A sibling-of-root detritus file: outside the workspace, must never be seen.
	outside := filepath.Join(filepath.Dir(root), ".DS_Store")
	writeFile(t, outside, "x")
	defer func() { _ = os.Remove(outside) }()

	dom := workspaceDomain{root: root}
	rep, err := dom.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}

	flagged := actionRelpaths(rep.Applied)
	for _, name := range append(legitNames, "huge.bin", "ancient.dat") {
		for _, f := range flagged {
			if f == name {
				t.Fatalf("safety violation: legit file %q was flagged", name)
			}
		}
	}
	// Subdir and dotdir detritus never moved.
	mustExist(t, filepath.Join(root, "project", ".DS_Store"))
	mustExist(t, filepath.Join(root, ".git", "config.tmp"))
	// The outside file was never touched.
	mustExist(t, outside)
}

// TestRunMechanic_WorkspacePropose_HeartbeatSafe proves that via the shell with
// Apply=false (the heartbeat posture) the workspace domain proposes only and
// never moves a file.
func TestRunMechanic_WorkspacePropose_HeartbeatSafe(t *testing.T) {
	root := seedWorkspace(t)

	rep, err := RunMechanic(context.Background(), Deps{WorkspaceRoot: root}, Options{
		Domains: []string{DomainWorkspace},
		Apply:   false,
	})
	if err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}
	ws, ok := findDomain(rep, DomainWorkspace)
	if !ok {
		t.Fatalf("workspace domain missing: %+v", rep.Domains)
	}
	if ws.Tier != TierProposeOnly {
		t.Fatalf("workspace domain must be propose-only tier; got %v", ws.Tier)
	}
	if len(ws.Applied) != 0 {
		t.Fatalf("heartbeat posture must not move files; got Applied=%+v", ws.Applied)
	}
	if len(ws.Proposed) != len(detritusNames) {
		t.Fatalf("expected %d proposals; got %d", len(detritusNames), len(ws.Proposed))
	}
	// Files still on disk; no quarantine dir created.
	for _, name := range detritusNames {
		mustExist(t, filepath.Join(root, name))
	}
	if _, err := os.Stat(filepath.Join(root, workspaceQuarantineSubdir)); !os.IsNotExist(err) {
		t.Fatalf("heartbeat posture created quarantine dir; stat err=%v", err)
	}
}
