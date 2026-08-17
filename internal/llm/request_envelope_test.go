package llm

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// RECORDED (release soak 2026-08-17, battery stage). The stage failed on a provider rejection the
// framework itself classified as its own fault:
//
//	moonshot 400: "an assistant message with 'tool_calls' must be followed by tool messages
//	responding to each 'tool_call_id'. The following tool_call_ids did not have response
//	messages: recall_memory:2"
//
// It could not be root-caused. The framework logged that it had built an invalid request and
// discarded the request: pipeline_traces holds pre-inference stages only, and a sweep of the
// retained state.db found ZERO stages carrying assembled messages. The evidence for the failure
// did not exist, so no cause could be named without guessing.
//
// These tests pin the capture that closes that gap. They assert on the ids a provider would
// name, because that is what makes a captured envelope actionable rather than merely present.

func TestDescribeRequestEnvelope_NamesTheUnansweredCallTheProviderRejects(t *testing.T) {
	msgs := []Message{
		{Role: "user", Content: "what do you remember?"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "recall_memory:2"}}},
		// its result never made it into the request
		{Role: "user", Content: "well?"},
	}

	env := describeRequestEnvelope(msgs)

	if env.WellFormed() {
		t.Fatal("an unanswered tool_call was reported well-formed; the provider rejects this request")
	}
	if len(env.UnansweredCalls) != 1 || env.UnansweredCalls[0] != "recall_memory:2" {
		t.Fatalf("the capture must NAME the id the provider names, got %v", env.UnansweredCalls)
	}
	if env.MessageCount != 3 || len(env.Messages) != 3 {
		t.Fatalf("every message must be recorded so the assembly can be reconstructed: %+v", env)
	}
}

func TestDescribeRequestEnvelope_NamesAResultWithNoCall(t *testing.T) {
	env := describeRequestEnvelope([]Message{
		{Role: "user", Content: "hi"},
		{Role: "tool", ToolCallID: "write_file:20", Content: "wrote 1 file"},
	})
	if len(env.UnmatchedResults) != 1 || env.UnmatchedResults[0] != "write_file:20" {
		t.Fatalf("the mirror failure must be captured too, got %v", env.UnmatchedResults)
	}
	if env.WellFormed() {
		t.Fatal("a tool result with no call is equally invalid and must not read as well-formed")
	}
}

// ORDERING is a distinct failure a set-based pairing check cannot see: both halves are present, so
// "is it paired?" answers yes, while the provider still rejects it because the contract is that a
// tool message FOLLOWS its call. The earlier pairing repair compared sets, so this shape would
// have passed every check the framework had and still 400'd -- which is exactly the class of
// blindness that made the original defect undiagnosable.
func TestDescribeRequestEnvelope_CatchesAResultThatPrecedesItsCall(t *testing.T) {
	env := describeRequestEnvelope([]Message{
		{Role: "tool", ToolCallID: "recall_memory:2", Content: "some recalled text"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "recall_memory:2"}}},
	})
	if len(env.ResultBeforeCall) != 1 || env.ResultBeforeCall[0] != "recall_memory:2" {
		t.Fatalf("a result preceding its call must be reported, got %+v", env)
	}
	if env.WellFormed() {
		t.Fatal("out-of-order pairing is invalid to the provider and must not read as well-formed")
	}
	if len(env.UnansweredCalls) != 0 || len(env.UnmatchedResults) != 0 {
		t.Fatalf("both halves are present, so it is an ORDERING fault, not a missing one: %+v", env)
	}
}

func TestDescribeRequestEnvelope_WellFormedRequestIsReportedClean(t *testing.T) {
	env := describeRequestEnvelope([]Message{
		{Role: "user", Content: "count the files"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "a:1"}, {ID: "b:2"}}},
		{Role: "tool", ToolCallID: "a:1", Content: "3"},
		{Role: "tool", ToolCallID: "b:2", Content: "ok"},
	})
	if !env.WellFormed() {
		t.Fatalf("a correctly paired request must be clean, got %+v", env)
	}
}

// The capture is read during triage, so it must not become a second disclosure surface: it records
// how LONG each message was, never what it said.
func TestDescribeRequestEnvelope_RecordsShapeNotContent(t *testing.T) {
	secret := "the user's private message text"
	env := describeRequestEnvelope([]Message{{Role: "user", Content: secret}})

	if env.Messages[0].ContentLen != len(secret) {
		t.Fatalf("content LENGTH is the useful signal, got %d", env.Messages[0].ContentLen)
	}
	for _, m := range env.Messages {
		if m.Role == secret || m.ToolCallID == secret || m.ContextKind == secret {
			t.Fatal("message content leaked into the captured envelope")
		}
	}
}

// A capture that changes shape run to run cannot be compared across two occurrences of the same
// defect, which is most of its value during triage.
func TestDescribeRequestEnvelope_IDListsAreStable(t *testing.T) {
	msgs := []Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "z:9"}, {ID: "a:1"}, {ID: "m:5"}}},
	}
	first := describeRequestEnvelope(msgs).UnansweredCalls
	for i := 0; i < 8; i++ {
		got := describeRequestEnvelope(msgs).UnansweredCalls
		for j := range got {
			if got[j] != first[j] {
				t.Fatalf("id ordering is unstable across runs: %v vs %v", got, first)
			}
		}
	}
	if first[0] != "a:1" || first[2] != "z:9" {
		t.Fatalf("ids must be sorted for comparability, got %v", first)
	}
}

// THE WIRING, not just the function. Earlier today dropOrphanedToolCalls was tested by calling it
// directly, every test passed, and the call site applied it to the wrong list -- so the defect
// shipped anyway and this soak caught it. A capture that is never reached is worth nothing, so
// this drives the REAL classifier with the REAL provider text and asserts the emitted record
// names the id.
func TestFrameworkContractError_IsRoutedAndCapturesTheOffendingID(t *testing.T) {
	// Verbatim from the retained soak server log, 2026-08-17T18:21:40.
	providerErr := errors.New(`llm error: provider moonshot returned 400: {"error":{"message":` +
		`"Invalid request: an assistant message with 'tool_calls' must be followed by tool messages ` +
		`responding to each 'tool_call_id'. The following tool_call_ids did not have response ` +
		`messages: recall_memory:2","type":"invalid_request_error"}}`)

	if got := breakerActionForError(providerErr); got != breakerSkipFrameworkError {
		t.Fatalf("the real provider rejection must route to the framework-error branch (got %v); "+
			"otherwise the capture below is never reached and a healthy provider is penalised", got)
	}

	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = prev }()

	logFrameworkContractError(providerErr, "moonshot", "kimi-k2.5", []Message{
		{Role: "user", Content: "what do you remember?"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "recall_memory:2"}}},
	})

	out := buf.String()
	if !strings.Contains(out, "recall_memory:2") {
		t.Fatalf("the emitted record does not name the offending tool_call id, so the failure is "+
			"still undiagnosable from retained logs:\n%s", out)
	}
	if !strings.Contains(out, "unanswered_tool_calls") {
		t.Fatalf("the record must carry the structured pairing verdict, not just the message:\n%s", out)
	}
	if !strings.Contains(out, `"request_well_formed":false`) {
		t.Fatalf("the record must state that the request was malformed:\n%s", out)
	}
}
