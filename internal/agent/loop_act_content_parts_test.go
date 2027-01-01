// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

// TestRecordToolSuccess_AttachesContentPartsToContext is the RED-first guard for
// the ONLY wire that carries a tool's perceivable media (a camera_capture frame)
// into the model's context inside the real agent Loop. recordToolSuccess routes a
// result with ContentParts through AddToolResultWithContentParts; a mutation that
// deletes that branch and always calls AddToolResultWithMetadata would silently
// drop the frame and turn the whole feature into dead code while the tool's own
// Execute() tests stay green. This drives recordToolSuccess directly and asserts
// the frame reached session history, so that mutation fails here.
func TestRecordToolSuccess_AttachesContentPartsToContext(t *testing.T) {
	l := &Loop{successfulCalls: map[string]int{}}
	sess := &session.Session{}

	frame := llm.ContentPart{
		Type:       llm.ContentPartCameraFrame,
		MediaType:  llm.MediaTypeImageJPEG,
		Data:       "QUJD",
		StorageRef: llm.EphemeralCameraStoragePrefix + "1",
		Provenance: llm.ProvenanceAgentCaptured,
	}
	result := &agenttools.Result{
		Output:       "Captured a image/jpeg camera frame (3 bytes).",
		ContentParts: []llm.ContentPart{frame},
		Source:       "builtin",
		Outcome:      agenttools.OutcomeSuccess,
	}
	tc := llm.ToolCall{ID: "call_1", Function: llm.ToolCallFunc{Name: "camera_capture"}}

	l.recordToolSuccess(context.Background(), sess, tc, "camera_capture", "{}", result, agenttools.ReplayFingerprint{}, 5)

	msgs := sess.Messages()
	if len(msgs) == 0 {
		t.Fatal("recordToolSuccess recorded no message")
	}
	last := msgs[len(msgs)-1]
	if len(last.ContentParts) != 1 {
		t.Fatalf("the captured frame must reach the model context as a content part; got %d parts (dropping it makes an agent-taken photo invisible to the model)", len(last.ContentParts))
	}
	if last.ContentParts[0].Type != llm.ContentPartCameraFrame {
		t.Fatalf("content part type = %q, want %q", last.ContentParts[0].Type, llm.ContentPartCameraFrame)
	}
	if last.ContentParts[0].Data != frame.Data {
		t.Fatalf("content part must carry the inlined frame bytes; got %q", last.ContentParts[0].Data)
	}
}
