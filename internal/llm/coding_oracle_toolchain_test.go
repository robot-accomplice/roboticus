package llm

import (
	"roboticus/internal/ledgervocab"
	"strings"
	"testing"
)

// TestRunCodingBenchmark_AbsentToolchainIsNotAModelFailure pins the distinction between "the model
// wrote code that does not compile" and "this machine has no compiler".
//
// THE DEFECT THIS CLOSES: every axis decided its verdict with `cmd.Run() == nil`, which cannot tell
// exec.ErrNotFound from a non-zero exit. roboticus ships as a binary and the Go SDK is not a stated
// runtime dependency, so on any host without `go` the compile axis returned false, the score was
// gated to 0.00, and the rationale positively asserted "artifact does NOT compile". That is a
// fabricated accusation, and because the row was classed quality_gate_failure -- absent from
// ExerciseInfraFailureClasses -- it averaged into the scorecard and fed the router priors. The
// scorecard's own comment records this exact shape happening once before.
//
// PATH is emptied rather than mocked, so the absence is real and LookPath answers about the
// environment the child process would actually get.
func TestRunCodingBenchmark_AbsentToolchainIsNotAModelFailure(t *testing.T) {
	asn, ok := LookupCodingAssignment("reverse_string")
	if !ok {
		t.Fatal("reverse_string assignment missing")
	}
	// A genuinely correct artifact: if this is scored 0 with a compile accusation, the accusation is
	// definitionally false, which is what makes the assertion meaningful.
	correct := "```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\tfor i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {\n\t\tr[i], r[j] = r[j], r[i]\n\t}\n\treturn string(r)\n}\n```"

	t.Setenv("PATH", "")
	res := RunCodingBenchmark(asn, correct, 42)

	if !res.ToolchainMissing {
		t.Fatal("an absent toolchain was not reported; it is indistinguishable from a compile failure")
	}
	if res.Evidence.Compiled {
		t.Error("Compiled must not be asserted true when the toolchain is absent")
	}
	// The critical assertion: the rationale must not blame the response.
	if strings.Contains(res.Evidence.QualitativeSummary, "does NOT compile") {
		t.Errorf("rationale blames the artifact for a missing toolchain: %q", res.Evidence.QualitativeSummary)
	}
	if !strings.Contains(strings.ToLower(res.Evidence.QualitativeSummary), "toolchain") {
		t.Errorf("rationale does not name the real cause: %q", res.Evidence.QualitativeSummary)
	}
}

// TestCodingToolchainUnavailable_IsExcludedFromTheScorecard pins the other half: the class exists AND
// is in the single source of truth for scorecard exclusion. Without the second part the honest
// rationale would still be averaged in as a 0.00 and reach the router priors.
func TestCodingToolchainUnavailable_IsExcludedFromTheScorecard(t *testing.T) {
	want := string(ExerciseOutcomeCodingToolchainUnavailable)
	for _, c := range ledgervocab.ExerciseInfraFailureClasses {
		if c == want {
			return
		}
	}
	t.Fatalf("%q is not in ledgervocab.ExerciseInfraFailureClasses, so it would average into the scorecard and the router priors", want)
}
