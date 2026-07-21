package llm

import (
	"os"
	"testing"
)

// TestRunCodingBenchmark_RealReverseResponse_ScoresHigh drives the COMPLETE grader
// (extract -> parse -> compile -> run -> oracle) on the exact recorded response that
// scored 0.05 (moonshot/kimi-k3 CODING:C1, evaluator execution_grounded:reverse_string,
// seed 5571836456918611120). kimi-k3's Reverse is correct; pre-fix the extractor took the
// longer verified-output block and the harness found no func Reverse -> 0.05. Offline,
// deterministic, no provider credits.
func TestRunCodingBenchmark_RealReverseResponse_ScoresHigh(t *testing.T) {
	raw, err := os.ReadFile("testdata/coding_multiblock_response.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	asn, ok := LookupCodingAssignment("reverse_string")
	if !ok {
		t.Fatal("reverse_string assignment not found")
	}
	res := RunCodingBenchmark(asn, string(raw), 5571836456918611120)
	t.Logf("score=%.2f found=%v compiled=%v correctness=%.0f%% summary=%q",
		res.Score, res.Evidence.ArtifactFound, res.Evidence.Compiled,
		res.Evidence.CorrectnessFraction*100, res.Evidence.QualitativeSummary)
	if res.Score < 0.9 {
		t.Fatalf("correct Reverse scored %.2f, want >=0.9", res.Score)
	}
}
