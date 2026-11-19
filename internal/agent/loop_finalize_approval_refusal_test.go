package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// WHY THESE TESTS EXIST. Turn c10f45f6 (loyd, 2026-11-19) asked for an email. The send_email
// approval request timed out after 900 s, the tool did not run, and the operator received the
// generic "The tools I ran didn't return anything I could build an answer from" notice. That
// notice is FALSE about the turn: the gate refused the call, and the reply hid the one fact the
// operator needed to act on. A gate refusal is a recorded framework decision, so the reply must
// state it from that record.

func sessionWithGateRefusalResult(tool string) *Session {
	s := NewSession("sess-gate-refusal", "agent-1", "TestBot")
	s.AddUserMessage("send the email")
	s.AddToolResult("call-0", tool, "Tool "+tool+" was not approved by the operator; it did not run.", true)
	return s
}

func TestFinalizeContent_StatesATimedOutApproval(t *testing.T) {
	l := &Loop{}
	l.rememberApprovalRefusal("send_email", policy.ApprovalTimedOut)
	s := sessionWithGateRefusalResult("send_email")

	got := l.finalizeContent(context.Background(), s)

	if !strings.Contains(got, "send_email") || !strings.Contains(got, "timed out") {
		t.Fatalf("the reply must name the refused tool and the timeout; got %q", got)
	}
	if got == unsynthesizableEvidenceFallback {
		t.Fatalf("a gate refusal must not hide behind the generic evidence notice")
	}
	if !s.AnswerFrameworkAuthored() {
		t.Fatalf("the framework wrote this reply, so the turn must be marked framework-authored")
	}
}

func TestFinalizeContent_StatesADeniedApproval(t *testing.T) {
	l := &Loop{}
	l.rememberApprovalRefusal("send_email", policy.ApprovalDenied)
	s := sessionWithGateRefusalResult("send_email")

	got := l.finalizeContent(context.Background(), s)

	if !strings.Contains(got, "send_email") || !strings.Contains(got, "denied") {
		t.Fatalf("the reply must name the refused tool and the denial; got %q", got)
	}
	if strings.Contains(got, "timed out") {
		t.Fatalf("a denial must not be reported as a timeout; got %q", got)
	}
}

// Without a recorded refusal the existing honest-limitation path is unchanged: the new branch
// keys on the gate's own record, never on tool output text.
func TestFinalizeContent_NoRefusalKeepsTheExistingFallback(t *testing.T) {
	l := &Loop{}
	s := sessionWithGateRefusalResult("send_email")

	if got := l.finalizeContent(context.Background(), s); got != unsynthesizableEvidenceFallback {
		t.Fatalf("with no recorded refusal the reply must stay the existing fallback; got %q", got)
	}
}

// End to end through the real gate: a timed-out approval reaches the operator as a timeout.
func TestLoop_ApprovalTimeoutIsStatedInTheReply(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:       "call-gated",
					Type:     "function",
					Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo hi"}`},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: ""},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&bashTestTool{})
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:        true,
		GatedTools:     []string{"bash"},
		TimeoutSeconds: 1,
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-gated-timeout-reply", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("run a command")
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-timeout-reply"), &recordingObserver{})

	reply, err := loop.Run(ctx, sess)
	if err != nil {
		t.Fatalf("a timeout is a normal outcome, not a loop error: %v", err)
	}
	if !strings.Contains(reply, "bash") || !strings.Contains(reply, "timed out") {
		t.Fatalf("the operator must be told the approval timed out; got %q", reply)
	}
}

// A readable answer stands, but the refusal is still stated: the model's prose may omit it.
func TestFinalizeContent_AppendsARefusalToAReadableAnswer(t *testing.T) {
	l := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything()})
	l.rememberApprovalRefusal("send_email", policy.ApprovalTimedOut)
	s := sessionWithGateRefusalResult("send_email")
	s.AddAssistantMessage("I drafted the email to Duncan.", nil)

	got := l.finalizeContent(context.Background(), s)

	if !strings.HasPrefix(got, "I drafted the email to Duncan.") {
		t.Fatalf("the model's readable answer must stand; got %q", got)
	}
	if !strings.Contains(got, "send_email") || !strings.Contains(got, "timed out") {
		t.Fatalf("a readable answer must not hide the gate refusal; got %q", got)
	}
}
