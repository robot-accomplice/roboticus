package mechanic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubWorkspaceJudge is a controlled-verdict judge for the ambiguous-candidate
// escalation tests. It records every path it was asked to classify (so a test
// can assert a SAFE file never even became a candidate) and returns a fixed
// verdict per path, defaulting to a working-file verdict when unset.
type stubWorkspaceJudge struct {
	verdicts map[string]FileVerdict // base name → verdict
	asked    []string               // base names presented to the judge
	err      error                  // when non-nil, every call returns this error
}

func (s *stubWorkspaceJudge) ClassifyFile(_ context.Context, ev FileEvidence) (FileVerdict, error) {
	s.asked = append(s.asked, ev.Name)
	if s.err != nil {
		return FileVerdict{}, s.err
	}
	if v, ok := s.verdicts[ev.Name]; ok {
		return v, nil
	}
	// Default: a working file (fail-safe — keep the operator's file).
	return FileVerdict{Classification: VerdictWorkingFile, Confidence: 0.9}, nil
}

func (s *stubWorkspaceJudge) wasAsked(name string) bool {
	for _, a := range s.asked {
		if a == name {
			return true
		}
	}
	return false
}

// seedAmbiguousWorkspace builds a throwaway workspace + vault with the ambiguous
// candidate classes plus safe files that must never become candidates.
//   - orphan.md: a vault note with NO inbound backlinks and an OLD mtime → an
//     orphaned-vault candidate (structural: zero backlinks + stale).
//   - fixture.txt: a stale file carrying the fixture structural marker → a
//     test-fixture-shaped candidate.
//   - linked.md + hub.md: linked.md is referenced by hub.md ([[linked]]) so it
//     has an inbound backlink and is NEVER a candidate, even if stale. hub.md has
//     no inbound links but DOES link out (participates in the graph as a hub), so
//     the isolated-only orphan gate keeps it too.
//   - fresh-orphan.md: an orphan note but RECENTLY modified → never a candidate.
//   - real.txt: ordinary content, no fixture marker → never a candidate.
//
// Returns (workspaceRoot, vaultRoot).
func seedAmbiguousWorkspace(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	vault := t.TempDir()
	old := time.Now().Add(-90 * 24 * time.Hour)

	// Orphaned vault note: no backlinks, stale.
	orphan := filepath.Join(vault, "orphan.md")
	writeFile(t, orphan, "# Orphan\n\nstanded note body, no inbound links\n")
	chtimes(t, orphan, old)

	// Linked note (backlinked from hub) — never a candidate even when stale.
	linked := filepath.Join(vault, "linked.md")
	writeFile(t, linked, "# Linked\n\nbody\n")
	chtimes(t, linked, old)
	hub := filepath.Join(vault, "hub.md")
	writeFile(t, hub, "# Hub\n\nsee [[linked]] for details\n")
	chtimes(t, hub, old)

	// Fresh orphan — recently modified, so never a candidate.
	freshOrphan := filepath.Join(vault, "fresh-orphan.md")
	writeFile(t, freshOrphan, "# Fresh\n\nactive note\n")

	// Test-fixture-shaped file in the workspace root: stale + fixture marker.
	fixture := filepath.Join(root, "fixture.txt")
	writeFile(t, fixture, fixtureStructuralMarker+"\nseeded test fixture body\n")
	chtimes(t, fixture, old)

	// Ordinary working file in the workspace root: no marker → never a candidate.
	writeFile(t, filepath.Join(root, "real.txt"), "ordinary working content\n")

	return root, vault
}

func chtimes(t *testing.T, path string, when time.Time) {
	t.Helper()
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

// judgeProposed extracts the proposed Action summaries that carry the
// grounding-judge marker.
func judgeProposed(rep DomainReport) []string {
	var out []string
	for _, a := range rep.Proposed {
		if strings.Contains(a.Summary, judgeProposalMarker) {
			out = append(out, a.Summary)
		}
	}
	return out
}

// TestWorkspaceJudge_DetritusVerdict_ProposesNoMutation (RED #1): a stub judge
// returning high-confidence "abandoned/detritus" for an ambiguous candidate makes
// Repair(apply=false) PROPOSE it, marked grounding-judge, mutating nothing.
func TestWorkspaceJudge_DetritusVerdict_ProposesNoMutation(t *testing.T) {
	root, vault := seedAmbiguousWorkspace(t)
	judge := &stubWorkspaceJudge{verdicts: map[string]FileVerdict{
		"orphan.md":   {Classification: VerdictDetritus, Confidence: 0.95},
		"fixture.txt": {Classification: VerdictDetritus, Confidence: 0.95},
	}}
	dom := workspaceDomain{root: root, vaultRoot: vault, judge: judge}

	rep, err := dom.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}
	if len(rep.Applied) != 0 {
		t.Fatalf("propose mode must not apply; got Applied=%+v", rep.Applied)
	}
	jp := judgeProposed(rep)
	if len(jp) != 2 {
		t.Fatalf("expected 2 grounding-judge proposals; got %d (%v)", len(jp), jp)
	}
	// Nothing moved: both candidates still on disk, no quarantine dir.
	mustExist(t, filepath.Join(vault, "orphan.md"))
	mustExist(t, filepath.Join(root, "fixture.txt"))
	if _, err := os.Stat(filepath.Join(root, workspaceQuarantineSubdir)); !os.IsNotExist(err) {
		t.Fatalf("propose must not create quarantine dir; stat err=%v", err)
	}
}

// TestWorkspaceJudge_WorkingFileVerdict_NotProposed (RED #2): a working-file or
// low-confidence verdict means the candidate is NOT proposed (operator file kept).
func TestWorkspaceJudge_WorkingFileVerdict_NotProposed(t *testing.T) {
	root, vault := seedAmbiguousWorkspace(t)
	judge := &stubWorkspaceJudge{verdicts: map[string]FileVerdict{
		"orphan.md":   {Classification: VerdictWorkingFile, Confidence: 0.99}, // explicit keep
		"fixture.txt": {Classification: VerdictDetritus, Confidence: 0.40},    // below threshold
	}}
	dom := workspaceDomain{root: root, vaultRoot: vault, judge: judge}

	rep, err := dom.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}
	if jp := judgeProposed(rep); len(jp) != 0 {
		t.Fatalf("working-file/low-confidence verdicts must not be proposed; got %v", jp)
	}
}

// TestWorkspaceJudge_NilJudge_MechanicalOnly (RED #3): with no judge wired the
// domain behaves exactly as the mechanical-only domain — no ambiguous candidates
// are even gathered, and no grounding-judge proposals appear.
func TestWorkspaceJudge_NilJudge_MechanicalOnly(t *testing.T) {
	root, vault := seedAmbiguousWorkspace(t)
	// Add an unambiguous mechanical detritus file so we prove the mechanical path
	// is unchanged when the judge is nil.
	writeFile(t, filepath.Join(root, "junk.tmp"), "x")

	dom := workspaceDomain{root: root, vaultRoot: vault, judge: nil}
	rep, err := dom.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}
	if jp := judgeProposed(rep); len(jp) != 0 {
		t.Fatalf("nil judge must yield no grounding-judge proposals; got %v", jp)
	}
	// The mechanical detritus is still proposed.
	mech := actionRelpaths(rep.Proposed)
	found := false
	for _, n := range mech {
		if n == "junk.tmp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("nil judge must still propose mechanical detritus; got %v", mech)
	}
}

// TestWorkspaceJudge_Apply_MovesJudgeProposedToQuarantine (RED #4): apply=true
// (confirmed) moves a judge-proposed file to quarantine (reversible); apply=false
// never moves it.
func TestWorkspaceJudge_Apply_MovesJudgeProposedToQuarantine(t *testing.T) {
	root, vault := seedAmbiguousWorkspace(t)
	judge := &stubWorkspaceJudge{verdicts: map[string]FileVerdict{
		"fixture.txt": {Classification: VerdictDetritus, Confidence: 0.95},
	}}
	dom := workspaceDomain{root: root, vaultRoot: vault, judge: judge}

	// apply=false never moves it.
	if _, err := dom.Repair(context.Background(), false); err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}
	mustExist(t, filepath.Join(root, "fixture.txt"))

	// apply=true moves the workspace-root judge candidate into quarantine.
	rep, err := dom.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("Repair(apply): %v", err)
	}
	moved := false
	for _, a := range rep.Applied {
		if strings.Contains(a.Summary, "fixture.txt") && strings.Contains(a.Summary, judgeProposalMarker) {
			moved = true
		}
	}
	if !moved {
		t.Fatalf("apply must move the judge-proposed workspace file; Applied=%+v", rep.Applied)
	}
	mustNotExist(t, filepath.Join(root, "fixture.txt"))
	mustExist(t, filepath.Join(root, workspaceQuarantineSubdir, "fixture.txt"))
}

// TestWorkspaceJudge_Safety_RealFilesNeverCandidates (RED #5): a real working
// file (recent, backlinked vault note, or ordinary content with no fixture
// marker) is never even presented to the judge.
func TestWorkspaceJudge_Safety_RealFilesNeverCandidates(t *testing.T) {
	root, vault := seedAmbiguousWorkspace(t)
	judge := &stubWorkspaceJudge{verdicts: map[string]FileVerdict{}}
	dom := workspaceDomain{root: root, vaultRoot: vault, judge: judge}

	if _, err := dom.Repair(context.Background(), false); err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}
	// The backlinked note, the fresh orphan, and the ordinary file must NEVER
	// reach the judge — candidacy is structural and conservative.
	for _, safe := range []string{"linked.md", "hub.md", "fresh-orphan.md", "real.txt"} {
		if judge.wasAsked(safe) {
			t.Fatalf("safety violation: real file %q was presented to the judge", safe)
		}
	}
	// The genuinely ambiguous candidates WERE presented (proving the gate works,
	// not that it gathers nothing).
	for _, cand := range []string{"orphan.md", "fixture.txt"} {
		if !judge.wasAsked(cand) {
			t.Fatalf("expected ambiguous candidate %q to be presented to the judge", cand)
		}
	}
}

// A judge error ends the pass. Recorded 2026-12-05 on the local instance: the judge's local route
// (Strata) could not answer within the 6s judge deadline, and the pass sent one timed-out call
// per candidate, back to back, for the whole workspace. Every next file goes to the route that
// just failed, so the pass stops and the rest wait for the next heartbeat.
func TestWorkspaceJudge_ErrorEndsThePass(t *testing.T) {
	root, vault := seedAmbiguousWorkspace(t)
	judge := &stubWorkspaceJudge{err: context.DeadlineExceeded}
	dom := workspaceDomain{root: root, vaultRoot: vault, judge: judge}
	if n := len(dom.gatherAmbiguousCandidates()); n < 2 {
		t.Fatalf("fixture has %d candidates, need at least 2 for this test to prove anything", n)
	}
	if got := dom.judgeDetritus(context.Background()); len(got) != 0 {
		t.Errorf("a failing judge proposed %v: a judge error must never propose a file", got)
	}
	if len(judge.asked) != 1 {
		t.Errorf("the judge was asked %d times after its first error (%v), want 1", len(judge.asked), judge.asked)
	}
}

// Large vaults can contain hundreds of stale unlinked notes; judgeDetritus must cap the
// number of judge calls per pass so `roboticus mechanic check` never blows the domain deadline.
func TestWorkspaceJudge_CapsCandidatesPerPass(t *testing.T) {
	root := t.TempDir()
	vault := t.TempDir()
	old := time.Now().Add(-60 * 24 * time.Hour)
	for i := 0; i < 20; i++ {
		p := filepath.Join(vault, fmt.Sprintf("orphan-%02d.md", i))
		if err := os.WriteFile(p, []byte("old unlinked note"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	judge := &stubWorkspaceJudge{verdicts: map[string]FileVerdict{}}
	dom := workspaceDomain{root: root, vaultRoot: vault, judge: judge}
	if got := len(dom.gatherAmbiguousCandidates()); got != 20 {
		t.Fatalf("gathered %d candidates, want 20", got)
	}
	_ = dom.judgeDetritus(context.Background())
	if len(judge.asked) != defaultWorkspaceJudgeMaxCandidates {
		t.Fatalf("judge was asked %d times, want cap of %d", len(judge.asked), defaultWorkspaceJudgeMaxCandidates)
	}
}
