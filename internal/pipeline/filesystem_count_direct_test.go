package pipeline

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/testutil"
)

// TestPipeline_FilesystemCountDirect_MissingTargetDegradesNotFiveHundred is the RED
// reproduction for the compression_history_filesystem_count soak 500 (strixfeind,
// local-14B behavioral battery). The scenario prompt hardcodes an absolute path
// (/Users/operator/code/roboticus/docs) that does not exist on the Linux soak box, so
// the direct filesystem-count fast-path resolved/walked a missing, out-of-sandbox
// target and returned a raw error — which pipeline_run.go propagates terminally
// (return out, err, true), surfacing to the caller as an HTTP 500.
//
// WHY this matters (Rule 9 — encode intent): the direct-count stage is an OPTIMIZATION
// that answers deterministically without the model. When it cannot (target missing or
// out-of-sandbox), it must DECLINE and let the normal tool-using pipeline handle the
// turn gracefully (glob_files returns a clean not-found the model can explain), NEVER
// abort the turn with a 500. A user asking to count files in a path that does not exist
// must get an answer, not a server error. On the happy path (target exists, in-sandbox)
// the fast-path still answers directly — unchanged.
func TestPipeline_FilesystemCountDirect_MissingTargetDegradesNotFiveHundred(t *testing.T) {
	root := t.TempDir() // the in-sandbox workspace
	store := testutil.TempStore(t)
	// The fall-through normal path invokes the model; a stub keeps the turn deterministic.
	stub := &stubExecutor{response: "That directory does not exist on this system, so I could not count its files."}
	pipe := New(PipelineDeps{Store: store, Executor: stub, Workspace: root, AllowedPaths: []string{root}})

	// An absolute target OUTSIDE the sandbox that does not exist — the soak's Mac path on a
	// Linux box. The direct-count fast-path must decline; the turn must complete without error.
	missing := "/nonexistent-roboticus-soak-xyz/docs"
	if _, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Pause that topic and count markdown files recursively in " + missing + ". Report the count and the tool-backed method.",
		AgentID: "test",
	}); err != nil {
		t.Fatalf("missing/out-of-sandbox direct count must degrade gracefully (fall through), got a turn error (the 500): %v", err)
	}

	// Also the in-sandbox-but-missing case (WalkDir on a non-existent root): same contract.
	missingInSandbox := filepath.Join(root, "does-not-exist", "docs")
	if _, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Pause that topic and count markdown files recursively in " + missingInSandbox + ". Report the count and the tool-backed method.",
		AgentID: "test",
	}); err != nil {
		t.Fatalf("in-sandbox missing direct count must degrade gracefully, got a turn error (the 500): %v", err)
	}
}

// TestPipeline_ArchitectureInspectionDirect_MissingRootDegradesNotFiveHundred proves the same
// decline-not-500 contract for the sibling architecture-inspection direct stage (the other stage
// that takes a user-provided absolute root). It shared the raw-error 500 pattern until routed
// through declineDirectStageOnTargetError; an out-of-sandbox root must fall through to the normal
// pipeline, not abort the turn.
func TestPipeline_ArchitectureInspectionDirect_MissingRootDegradesNotFiveHundred(t *testing.T) {
	root := t.TempDir()
	store := testutil.TempStore(t)
	stub := &stubExecutor{response: "I can't access that path on this system, so I could not locate the architecture docs."}
	pipe := New(PipelineDeps{Store: store, Executor: stub, Workspace: root, AllowedPaths: []string{root}})

	if _, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Locate the architecture documentation in /nonexistent-roboticus-soak-xyz/project.",
		AgentID: "test",
	}); err != nil {
		t.Fatalf("out-of-sandbox architecture-inspection root must degrade gracefully, got a turn error (the 500): %v", err)
	}
}
