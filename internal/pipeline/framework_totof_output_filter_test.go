package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/session"
)

// The weak local model echoes the TOTOF continuation artifact
// (internal/session/reflection_artifact.go TOTOF.Render) as its answer instead of
// synthesizing from it. These cases replay recorded dev session_messages bytes.
// WHY it matters: an answer that is the framework's own turn scaffolding is an
// answer-fidelity failure — the user must never receive internal scaffolding as
// the reply.

// (a) Single leaked header + real synthesis (DEFECT-1): strip the leaked
// "FINALIZATION INSTRUCTION" header line, preserve the model's authored answer.
func TestSanitizeContinuationArtifact_SingleHeaderPrefix_PreservesSynthesis(t *testing.T) {
	synthesis := "The observed results have been interpreted and are sufficient to answer the question regarding the assistant's limitations when handling complex multi-step tasks."
	content := "FINALIZATION INSTRUCTION\n" + synthesis
	cleaned, isLeak := sanitizeContinuationArtifactScaffold(content)
	if isLeak {
		t.Fatalf("single-header+synthesis must NOT be a full-echo non-answer")
	}
	if cleaned != synthesis {
		t.Fatalf("cleaned = %q, want the synthesis %q", cleaned, synthesis)
	}
}

// (b) Full multi-section artifact echo (DEFECT-2): the answer is just the scaffold
// (TASK + AUTHORITATIVE OBSERVED RESULTS), no synthesis -> blank it so the seam's
// synthesize-from-observation recovery delivers a clean answer instead of the echo.
func TestSanitizeContinuationArtifact_FullEcho_RoutesToNonAnswer(t *testing.T) {
	content := "TASK\nList the files in my workspace.\n\nAUTHORITATIVE OBSERVED RESULTS\n- FIRMWARE.toml (1342 bytes)\nFIRMWARE.toml.bak.20260425-115353 (1404 bytes)"
	cleaned, isLeak := sanitizeContinuationArtifactScaffold(content)
	if !isLeak {
		t.Fatalf("multi-section artifact echo must be flagged as a non-answer (isLeak); got cleaned=%q", cleaned)
	}
	if cleaned != "" {
		t.Fatalf("a rejected echo must blank the content, got %q", cleaned)
	}
}

// (c) Colon-restatement header + synthesis (DEFECT-1): "TASK: <echoed task>" is
// scaffold; strip the whole line and keep the synthesized explanation.
func TestSanitizeContinuationArtifact_ColonHeader_PreservesSynthesis(t *testing.T) {
	synthesis := "The authorized observed results indicate that the get_channel_health tool is not available on the selected tool surface for this turn."
	content := "TASK: Check the health of all integrations.\n\n" + synthesis
	cleaned, isLeak := sanitizeContinuationArtifactScaffold(content)
	if isLeak {
		t.Fatalf("colon-header+synthesis must NOT be a full-echo non-answer")
	}
	if cleaned != synthesis {
		t.Fatalf("cleaned = %q, want %q", cleaned, synthesis)
	}
}

// (d) OVER-STRIP GUARD (load-bearing): a normal answer that merely starts with or
// contains a header WORD in prose must be returned UNTOUCHED. The transform
// triggers only on a leading line that IS a TOTOF header (exact, or "<HEADER>:"),
// never on prose. If this regresses, real answers get mangled.
func TestSanitizeContinuationArtifact_NormalAnswer_Untouched(t *testing.T) {
	cases := []string{
		"Here are the three biggest limitations:\n1. Task scheduling is manual.\n2. Recall is lossy.",
		"OPEN ISSUES remain in the backlog, but the build is green.",
		"The task is complex, so let me break it down.",
		"Your wallet balance is 0 SOL.",
	}
	for _, c := range cases {
		cleaned, isLeak := sanitizeContinuationArtifactScaffold(c)
		if isLeak || cleaned != c {
			t.Fatalf("normal answer mutated: in=%q -> cleaned=%q isLeak=%v", c, cleaned, isLeak)
		}
	}
}

// (e) Parity: a freshly rendered TOTOF artifact (the real source) must be detected
// as a leak by the sanitizer — proving the sanitizer's header set tracks what
// TOTOF.Render actually emits (one source of truth; catches header drift).
func TestSanitizeContinuationArtifact_ParityWithRenderedArtifact(t *testing.T) {
	artifact := session.TOTOF{
		UserTask:                    "List the files in my workspace.",
		AuthoritativeObservedResult: []string{"FIRMWARE.toml (1342 bytes)"},
		FinalizationInstruction:     "Answer from the observed results.",
	}
	rendered := artifact.Render()
	if !strings.HasPrefix(rendered, session.TOTOFSectionHeaders[0]) {
		t.Fatalf("rendered artifact does not start with the first TOTOF header; render/headers drifted")
	}
	if _, isLeak := sanitizeContinuationArtifactScaffold(rendered); !isLeak {
		t.Fatalf("a fully rendered TOTOF artifact must be detected as a scaffold echo")
	}
}
