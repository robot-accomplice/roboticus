package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// sessionWithToolResults builds the terminal state finalizeContent sees when the model produced
// nothing usable: an empty assistant turn preceded by the tool messages of the turn.
func sessionWithToolResults(outputs ...string) *Session {
	s := NewSession("sess-finalize-payload", "agent-1", "TestBot")
	for i, o := range outputs {
		s.AddToolResult(fmt.Sprintf("call-%d", i), "browser_tabs", o, false)
	}
	return s
}

// A serialized tool payload must never reach the user, even when a readable tool result sits in
// front of it in the same synthesis.
//
// WHY THIS MATTERS: finalizeContent's fallback joins the last few tool results when the model
// returns nothing usable. The per-item filter it had asks whether an output "lacks readable
// content", and a JSON envelope does not: browser_tabs returns `{"tabs":[...]}` and read_page has
// returned a whole result envelope. Both passed, and both were concatenated into a live turn's
// answer behind the operator's own document text - the readable item at the front laundering the machine
// payload behind it. The user received their document followed by JSON as the agent's reply.
func TestFinalizeContent_NeverJoinsASerializedPayload(t *testing.T) {
	readable := "Jordan Blake Kessler, Chief Technology Officer and Senior Systems Engineer, Springfield."
	payloads := map[string]string{
		"browser_tabs envelope": `{"tabs":[{"index":0,"url":"https://www.example-target.test/en/listings/","title":"18 Example Term listings in Example City","current":true}]}`,
		"read_page envelope":    `{"result":{"type":"object","value":{"url":"https://www.example-target.test/en/","elements":[{"ref":"e0"}]}}}`,
		"json array":            `[{"id":1,"name":"first"},{"id":2,"name":"second"}]`,
	}
	for name, payload := range payloads {
		got := (&Loop{}).finalizeContent(context.Background(), sessionWithToolResults(readable, payload))
		if strings.Contains(got, payload[:30]) {
			t.Errorf("%s: a serialized payload was joined into the answer: %q", name, got)
		}
		if !strings.Contains(got, "Chief Technology Officer") {
			t.Errorf("%s: the readable evidence was dropped; the filter must remove the payload, not the prose: %q", name, got)
		}
	}
}

// The other direction, so the filter cannot be widened into silence. Genuine prose that merely
// mentions a brace is still an answer, and must survive.
func TestFinalizeContent_KeepsProseMentioningBraces(t *testing.T) {
	prose := "The config uses {} to denote an empty object, and the parser accepts it without complaint."
	got := (&Loop{}).finalizeContent(context.Background(), sessionWithToolResults(prose))
	if !strings.Contains(got, "empty object") {
		t.Errorf("prose mentioning a brace must still surface as evidence; got %q", got)
	}
}
