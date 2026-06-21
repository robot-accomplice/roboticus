package models

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestFormatBaselinesLiteral_DeterministicAndPasteable pins the reseed emitter: the
// output must be a valid Go literal for CommonIntentBaselines, sorted (model, then
// intent) so re-runs diff cleanly, with measured quality rendered at fixed
// precision. The whole point of the seam is that the SHIPPED priors are
// machine-emitted from evidence, not hand-transcribed — so the literal shape and
// stable ordering are the contract.
func TestFormatBaselinesLiteral_DeterministicAndPasteable(t *testing.T) {
	in := []llm.IntentBaseline{
		{Model: "ollama/phi4-mini", IntentClass: "TOOL_USE", Quality: 0.8123},
		{Model: "deepseek/deepseek-v4-flash", IntentClass: "CODING", Quality: 0.91},
		{Model: "ollama/phi4-mini", IntentClass: "CODING", Quality: 0.5},
	}
	out := formatBaselinesLiteral(in)

	if !strings.Contains(out, "var CommonIntentBaselines = []IntentBaseline{") {
		t.Fatalf("missing var declaration:\n%s", out)
	}
	// Sorted: deepseek before ollama; within phi4-mini, CODING before TOOL_USE.
	iDeep := strings.Index(out, "deepseek/deepseek-v4-flash")
	iPhiCoding := strings.Index(out, `{Model: "ollama/phi4-mini", IntentClass: "CODING"`)
	iPhiTool := strings.Index(out, `{Model: "ollama/phi4-mini", IntentClass: "TOOL_USE"`)
	if iDeep < 0 || iPhiCoding < 0 || iPhiTool < 0 {
		t.Fatalf("expected entries missing:\n%s", out)
	}
	if !(iDeep < iPhiCoding && iPhiCoding < iPhiTool) {
		t.Fatalf("entries not in deterministic (model, intent) order:\n%s", out)
	}
	// Fixed precision (4 dp) so the diff is stable.
	if !strings.Contains(out, "Quality: 0.9100") || !strings.Contains(out, "Quality: 0.5000") {
		t.Fatalf("quality not rendered at fixed precision:\n%s", out)
	}
	if !strings.HasSuffix(out, "}\n") {
		t.Fatalf("literal not closed:\n%s", out)
	}
}
