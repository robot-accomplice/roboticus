package pipeline

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestCaptureToolSchemas_RecordsTheRealPayloadNotJustACount pins that a context overflow blamed on
// token-dense tool JSON can actually be confirmed or refuted from recorded state.
//
// THE GAP THIS CLOSES: the undiagnosed overflow was carried as an open release item on the grounds
// that "the capture gap is now closed". The assembled MESSAGES were captured, but the tool schemas --
// what the leading hypothesis blames, namely EstimateTokens under-counting dense JSON -- were recorded
// only as a scalar token estimate produced by the very estimator under suspicion. A number cannot
// falsify a claim about how that number was computed.
func TestCaptureToolSchemas_RecordsTheRealPayloadNotJustACount(t *testing.T) {
	dense := json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string","description":"aaaaaaaaaaaaaaaaaaaa"}},"required":["ref"]}`)
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_click", Parameters: dense}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_type", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}

	out := captureToolSchemas(defs)
	if out == "" {
		t.Fatal("capture produced nothing; the overflow would remain undiagnosable")
	}

	var got capturedToolSchemas
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("capture is not valid JSON: %v", err)
	}
	if got.TotalTools != 2 {
		t.Errorf("TotalTools = %d, want 2", got.TotalTools)
	}
	// The byte total is the load-bearing figure: it is what gets compared against the estimator.
	wantBytes := len(dense) + len(`{"type":"object"}`)
	if got.TotalSchemaBytes != wantBytes {
		t.Errorf("TotalSchemaBytes = %d, want %d", got.TotalSchemaBytes, wantBytes)
	}
	// The actual schema TEXT must be present, not merely its size. A size alone cannot show WHICH
	// schema was dense, and the estimator's error depends on the token shape, not the byte count.
	if got.Tools[0].ParametersJSON != string(dense) {
		t.Errorf("the schema payload was not recorded verbatim, so the estimator cannot be checked against it: %q", got.Tools[0].ParametersJSON)
	}
	if got.Tools[0].Name != "browser_click" {
		t.Errorf("tool name not recorded: %+v", got.Tools[0])
	}
}

// TestCaptureToolSchemas_IsBoundedAndSaysSo pins the bound. This capture piggybacks on the per-turn
// turn_diagnostics write, and state.db has been corrupted once at 764MB, so an unbounded TEXT column
// is a real hazard. A clip that is not MARKED is worse than no capture, because a reader would treat
// a truncated payload as the whole one -- and the total must survive the clip, or the byte count the
// diagnosis depends on is lost exactly when the schemas are largest.
func TestCaptureToolSchemas_IsBoundedAndSaysSo(t *testing.T) {
	huge := json.RawMessage(`{"filler":"` + strings.Repeat("x", maxCapturedSchemaBytes*2) + `"}`)
	// Enough tools to blow the WHOLE-TURN budget, not just the per-tool cap. Both lossy paths have to
	// be exercised: schemas that are kept but truncated, and schemas dropped entirely once the budget
	// is gone. A two-tool case only reaches the first, and would let the second regress unnoticed.
	const tools = (maxCapturedSchemasBytes / maxCapturedSchemaBytes) + 3
	var defs []llm.ToolDef
	for i := 0; i < tools; i++ {
		defs = append(defs, llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{
			Name: fmt.Sprintf("huge_%d", i), Parameters: huge,
		}})
	}

	out := captureToolSchemas(defs)
	// The bound is the reason this capture is safe to write on every turn: it rides the per-turn
	// turn_diagnostics row, and state.db has already been corrupted once at 764MB.
	if len(out) > maxCapturedSchemasBytes*2 {
		t.Errorf("capture is not bounded: %d bytes for %d tools", len(out), tools)
	}
	var got capturedToolSchemas
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("capture is not valid JSON: %v", err)
	}
	if !got.Clipped {
		t.Error("the capture was clipped but not marked; a reader would mistake it for the full payload")
	}
	// The byte total must count every schema OFFERED, including the ones dropped for budget. It is the
	// figure the diagnosis rests on -- compared against request_tool_schema_tokens -- and it matters
	// most in exactly this case, where the schemas were too big to record.
	if got.TotalSchemaBytes != len(huge)*tools {
		t.Errorf("TotalSchemaBytes = %d, want %d: the total must survive both truncation and dropping",
			got.TotalSchemaBytes, len(huge)*tools)
	}
	if got.TotalTools != tools {
		t.Errorf("TotalTools = %d, want %d", got.TotalTools, tools)
	}
	// Some tools must have been dropped outright, or the budget path above was never reached and the
	// TotalSchemaBytes assertion is vacuous.
	if len(got.Tools) >= tools {
		t.Fatalf("recorded %d of %d tools: the budget-exhaustion path was not exercised", len(got.Tools), tools)
	}
}

// TestCaptureToolSchemas_MarksTruncationEvenWhenTheBudgetHolds covers the lossy case the
// budget-exhaustion test cannot: a handful of oversized schemas, each clipped by the PER-TOOL cap,
// while the whole-turn budget is nowhere near spent.
//
// Why this is separate: in the many-tool case the whole-turn budget runs out, which sets Clipped on its
// own -- so that test's Clipped assertion passes no matter what per-tool truncation does. Recording a
// 4KB slice of a 8KB schema without marking it is the failure mode that matters most here, because a
// reader comparing bytes against request_tool_schema_tokens would silently use the clipped figure and
// "confirm" the estimator was right.
func TestCaptureToolSchemas_MarksTruncationEvenWhenTheBudgetHolds(t *testing.T) {
	oversized := json.RawMessage(`{"filler":"` + strings.Repeat("x", maxCapturedSchemaBytes*2) + `"}`)
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "one", Parameters: oversized}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "two", Parameters: oversized}},
	}

	var got capturedToolSchemas
	if err := json.Unmarshal([]byte(captureToolSchemas(defs)), &got); err != nil {
		t.Fatalf("capture is not valid JSON: %v", err)
	}
	// Precondition: every tool was recorded, so the budget did NOT run out. Without this the test
	// could pass on the drop path and assert nothing about truncation.
	if len(got.Tools) != len(defs) {
		t.Fatalf("recorded %d of %d tools; the budget was exhausted and this test asserts nothing",
			len(got.Tools), len(defs))
	}
	if !got.Tools[0].Truncated {
		t.Fatal("an oversized schema was not marked truncated")
	}
	if !got.Clipped {
		t.Error("a per-tool truncation left the capture unmarked as lossy; a reader would compare the estimator against a clipped byte count and wrongly exonerate it")
	}
	if got.Tools[0].TotalBytes != len(oversized) {
		t.Errorf("per-tool TotalBytes = %d, want %d: the real size must survive its own clip",
			got.Tools[0].TotalBytes, len(oversized))
	}
}
