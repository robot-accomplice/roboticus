package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// Live defect (manual exercise 2026-06-10): a vault-organization turn ran
// list_directory + read_file successfully, the verifier flagged 0/2 subgoal
// coverage, and bounded retries converged on a content-free closer ("That's
// the lay of the land…") that shipped anyway. A coverage failure with observed
// filesystem evidence must recover deterministically: the projected answer
// carries the observed listing/file content, never the bare closer.
func TestRecoveredOutcomeForVerifierFailure_ProjectsFilesystemEvidence(t *testing.T) {
	readProof := agenttools.NewArtifactReadProof("markdown", "Vault/Index.md", "# Index\n\nPARA structure: Projects, Areas, Resources, Archive.")
	ctx := &GuardContext{
		UserPrompt: "Please take a look at my Obsidian vault and see if you have any suggestions for organization or culling of stale information.",
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "Daily Notes/\nProjects/\nTemplates/\nArchive/"},
			{ToolName: "read_file", Output: "# Index ...", ReadProof: &readProof},
		},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage", Detail: "the response appears to cover 0/2 requested parts"}},
	}

	recovered, ok := recoveredOutcomeForVerifierFailure(result, ctx)
	if !ok {
		t.Fatal("expected deterministic filesystem-evidence recovery")
	}
	for _, want := range []string{"Daily Notes/", "PARA structure", "Vault/Index.md"} {
		if !strings.Contains(recovered, want) {
			t.Fatalf("recovered answer missing observed evidence %q:\n%s", want, recovered)
		}
	}
}

// Artifact-claim findings must not be hijacked by an incidental file read —
// the filesystem projection is scoped to the coverage cluster.
func TestRecoveredOutcomeForVerifierFailure_ArtifactMismatchNotHijacked(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt: "write the release notes file",
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "unrelated file body"},
		},
	}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "artifact_content_mismatch", Detail: "written artifact does not match the requested content"}},
	}
	if recovered, ok := recoveredOutcomeForVerifierFailure(result, ctx); ok {
		t.Fatalf("artifact mismatch must not project file contents as the answer, got %q", recovered)
	}
}

// Without filesystem (or web) evidence the recovery declines and the normal
// retry path proceeds.
func TestRecoveredOutcomeForVerifierFailure_NoEvidenceNoProjection(t *testing.T) {
	ctx := &GuardContext{UserPrompt: "summarize our discussion"}
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage", Detail: "covers 0/2"}},
	}
	if recovered, ok := recoveredOutcomeForVerifierFailure(result, ctx); ok {
		t.Fatalf("no-evidence turn must not fabricate a projection, got %q", recovered)
	}
}
