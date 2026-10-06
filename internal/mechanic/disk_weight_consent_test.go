package mechanic

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A wholesale repair must NOT delete model weights.
//
// THE DEFECT THIS CLOSES: `mechanic repair` applied every reclaim class alike, so a multi-gigabyte
// model weight was swept up exactly like a stale temp file. Removing a model is the OPERATOR'S
// decision -- weights cost a full re-download to recover, which is not an undo -- and it needs either
// a prompt or a configuration level that grants that power.
//
// Driven through emit, the single mutation gate, rather than through a full scan: what is under test
// is the consent decision, and a test that has to stage 17 GB of fixture to assert it would never run.
func TestDiskReclaim_WholesaleApplyDoesNotDeleteModelWeights(t *testing.T) {
	dir := t.TempDir()
	weight := filepath.Join(dir, "Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf")
	writeFile(t, weight, "weights")

	d := diskDomain{instanceDir: dir}
	class := reclaimClass{
		label: "orphan-gguf", root: dir, requiresConsent: true,
		remove: []reclaimEntry{{Path: weight, SizeBytes: 17_000_000_000}},
	}

	var report DomainReport
	// nil Selection is the wholesale apply: "apply everything".
	d.emit(class, true, nil, &report)

	if len(report.Applied) != 0 {
		t.Errorf("a wholesale repair DELETED a model weight: %+v", report.Applied)
	}
	if !fileExists(weight) {
		t.Fatal("the weight file was removed by a wholesale apply")
	}
	// Withholding the deletion must not withhold the information: the space stays visible.
	if len(report.Proposed) != 1 {
		t.Fatalf("the weight was not reported as reclaimable; the operator loses sight of the space: %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Summary, "NOT deleted") {
		t.Errorf("the proposal does not say the deletion was withheld: %q", report.Proposed[0].Summary)
	}
}

// Naming the item explicitly IS the prompt: an operator who selected this weight has decided.
func TestDiskReclaim_ExplicitSelectionDeletesTheWeight(t *testing.T) {
	dir := t.TempDir()
	weight := filepath.Join(dir, "model.gguf")
	writeFile(t, weight, "weights")

	d := diskDomain{instanceDir: dir}
	class := reclaimClass{
		label: "orphan-gguf", root: dir, requiresConsent: true,
		remove: []reclaimEntry{{Path: weight, SizeBytes: 100}},
	}

	var report DomainReport
	d.emit(class, true, Selection{diskKey(weight): true}, &report)

	if len(report.Applied) != 1 {
		t.Errorf("an explicitly selected weight was NOT deleted, so the operator cannot reclaim the space: %+v", report)
	}
	if fileExists(weight) {
		t.Error("the explicitly selected weight still exists")
	}
}

// The config grant is the other half of the authority.
func TestDiskReclaim_ConfigGrantAllowsWholesaleDeletion(t *testing.T) {
	dir := t.TempDir()
	weight := filepath.Join(dir, "model.gguf")
	writeFile(t, weight, "weights")

	d := diskDomain{instanceDir: dir, weightReclaimGranted: true}
	class := reclaimClass{
		label: "orphan-gguf", root: dir, requiresConsent: true,
		remove: []reclaimEntry{{Path: weight, SizeBytes: 100}},
	}

	var report DomainReport
	d.emit(class, true, nil, &report)

	if len(report.Applied) != 1 {
		t.Errorf("the config grant did not authorise the deletion: %+v", report)
	}
}

// An ordinary class is unaffected: routine hygiene must keep working wholesale, or this fix trades a
// deleted model for a disk that never gets cleaned.
func TestDiskReclaim_OrdinaryClassStillAppliesWholesale(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "stale.bak")
	writeFile(t, stale, "x")

	d := diskDomain{instanceDir: dir}
	class := reclaimClass{label: "db-snapshot", root: dir, remove: []reclaimEntry{{Path: stale, SizeBytes: 1}}}

	var report DomainReport
	d.emit(class, true, nil, &report)

	if len(report.Applied) != 1 {
		t.Errorf("an ordinary reclaim class stopped applying wholesale: %+v", report)
	}
}

// fileExists reports whether a path is still present after a reclaim pass.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
