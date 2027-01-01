package agent

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// TestOperationWebActuate_RequiredToolChoiceAndProof encodes the KOP-83 contract:
// a turn carrying OperationWebActuate required-action evidence forces tool_choice=required
// while no browser actuation has succeeded (even after browser_read_page), and releases
// forcing once a real browser actuation succeeds (not after a failed actuation).
func TestOperationWebActuate_RequiredToolChoiceAndProof(t *testing.T) {
	sess := NewSession("kop-83-web-actuate", "agent-id", "Test")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationWebActuate)})
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_read_page"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_click"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "browser_set_file_input"}},
	}

	// Before any tool call: must force tool choice.
	if got := requiredToolChoice(sess, defs); got != llm.ToolChoiceRequired {
		t.Fatalf("requiredToolChoice before actuation = %q, want %q", got, llm.ToolChoiceRequired)
	}

	// Reading the page does NOT discharge a web-actuate obligation.
	sess.AddToolResult("call-1", "browser_read_page", `{"url":"https://example.com","elements":[]}`, false)
	if requiredActionProofPresent(sess, string(agenttools.OperationWebActuate)) {
		t.Fatal("browser_read_page must not satisfy OperationWebActuate proof")
	}
	if got := requiredToolChoice(sess, defs); got != llm.ToolChoiceRequired {
		t.Fatalf("requiredToolChoice after read-only = %q, want %q", got, llm.ToolChoiceRequired)
	}

	// A failed actuation does NOT discharge the obligation.
	sess.AddToolResult("call-2", "browser_click", "Error: element ref e12 is stale", true)
	if requiredActionProofPresent(sess, string(agenttools.OperationWebActuate)) {
		t.Fatal("failed browser_click must not satisfy OperationWebActuate proof")
	}
	if lastToolObservationIsWebActuate(sess) {
		t.Fatal("failed browser_click must not trigger web-actuate continuation shaping")
	}

	// A successful browser_set_file_input discharges the obligation and activates continuation shaping.
	sess.AddToolResult("call-3", "browser_set_file_input", "Attached 1 file(s) to ref edf1", false)
	if !requiredActionProofPresent(sess, string(agenttools.OperationWebActuate)) {
		t.Fatal("successful browser_set_file_input must satisfy OperationWebActuate proof")
	}
	if got := requiredToolChoice(sess, defs); got != "" {
		t.Fatalf("requiredToolChoice after satisfied actuation = %q, want empty", got)
	}
	if !lastToolObservationIsWebActuate(sess) {
		t.Fatal("successful browser_set_file_input must be recognized by lastToolObservationIsWebActuate")
	}
}
