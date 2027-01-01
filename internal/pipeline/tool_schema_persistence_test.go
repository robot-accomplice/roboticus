package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/testutil"
)

// TestToolSchemaDiagnostics_RoundTripToRecordedState proves the three request-sizing figures survive
// the real per-turn write and can be read back.
//
// The gate test next door (summary_field_sink_gate_test.go) proves the recorder HANDLES these keys.
// That is necessary but not sufficient: a handled key still records nothing if the column is missing
// from the INSERT, and the failure mode is identical -- a value that looks instrumented and is gone.
// So this asserts the full path: SetSummaryField -> summary struct -> SQL -> SELECT.
//
// All three exist to make one specific claim falsifiable. A context-window overflow can be dominated
// by the TOOL preamble or by the CONVERSATION, and the fix for each is different. Before this, the
// split figures were computed on every turn and written nowhere, so the release carried an overflow it
// could not attribute -- while the code comment claimed the attribution was "provable from recorded
// state instead of inferred".
func TestToolSchemaDiagnostics_RoundTripToRecordedState(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	dr := turndiag.NewTurnDiagnosticsRecorder("sess-overflow", "turn-overflow", "api")

	defs := []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{
		Name:       "browser_click",
		Parameters: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"}}}`),
	}}}

	dr.SetSummaryField("request_approx_tokens", 900)
	dr.SetSummaryField("request_tool_schema_tokens", 4321)
	dr.SetSummaryField("request_assembled_tokens", 5221)
	dr.SetSummaryField("request_tool_schemas_json", captureToolSchemas(defs))
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var schemaTokens, assembledTokens int
	var schemasJSON string
	if err := store.QueryRowContext(context.Background(),
		`SELECT request_tool_schema_tokens, request_assembled_tokens, COALESCE(request_tool_schemas_json, '')
		   FROM turn_diagnostics WHERE turn_id = ?`, "turn-overflow",
	).Scan(&schemaTokens, &assembledTokens, &schemasJSON); err != nil {
		t.Fatalf("read the tool-schema diagnostics back: %v", err)
	}

	if schemaTokens != 4321 {
		t.Errorf("request_tool_schema_tokens = %d, want 4321: the tool-preamble share of the window was not recorded", schemaTokens)
	}
	if assembledTokens != 5221 {
		t.Errorf("request_assembled_tokens = %d, want 5221: the total the overflow is measured against was not recorded", assembledTokens)
	}
	if strings.TrimSpace(schemasJSON) == "" {
		t.Fatal("request_tool_schemas_json was empty: the payload the token estimate was derived from is gone, so the estimate cannot be checked")
	}

	// The payload must be the real schemas, not a placeholder. Naming the tool is what lets a reader
	// attribute an oversized preamble to a specific tool rather than to the surface as a whole.
	var captured capturedToolSchemas
	if err := json.Unmarshal([]byte(schemasJSON), &captured); err != nil {
		t.Fatalf("decode the persisted schema capture: %v (raw=%q)", err, schemasJSON)
	}
	if captured.TotalTools != 1 || len(captured.Tools) != 1 || captured.Tools[0].Name != "browser_click" {
		t.Fatalf("persisted capture does not name the offered tool: %+v", captured)
	}
	// The whole point of recording bytes next to an estimate: the two must be comparable. If the byte
	// total did not survive, the estimator remains unfalsifiable.
	if captured.TotalSchemaBytes != len(defs[0].Function.Parameters) {
		t.Errorf("persisted TotalSchemaBytes = %d, want %d", captured.TotalSchemaBytes, len(defs[0].Function.Parameters))
	}
}
