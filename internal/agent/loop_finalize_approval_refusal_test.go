package agent

import (
	"context"
	"errors"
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
//
// Under yield-resume the timeout does NOT happen inside a turn. Run 1 opens the request and
// suspends. The decision becomes timed_out while nothing is running. The reconciler then resumes
// the turn with that decision restored, and THAT run must state it. The fresh manager on run 2 is
// the restart case the reconciler is built for: the in-memory map is empty and RestoreDecided puts
// the recorded decision back before the resume reads it.
func TestLoop_ApprovalTimeoutIsStatedInTheReply(t *testing.T) {
	gatedCall := llm.ToolCall{
		ID:       "call-gated",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo hi"}`},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)

	newApprovals := func() *policy.ApprovalManager {
		return policy.NewApprovalManager(policy.ApprovalsConfig{
			Enabled:        true,
			GatedTools:     []string{"bash"},
			TimeoutSeconds: 1,
		})
	}
	newLoop := func(approvals *policy.ApprovalManager, resp *llm.Response) *Loop {
		return NewLoop(DefaultLoopConfig(), LoopDeps{
			LLM:       &mockCompleter{responses: []*llm.Response{resp}},
			Tools:     reg,
			Approvals: approvals,
			Context:   NewContextBuilder(DefaultContextConfig()),
		})
	}

	sess := NewSession("sess-gated-timeout-reply", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("run a command")
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-timeout-reply"), &recordingObserver{})

	// Run 1: the gated call yields the turn. No operator wait happens here.
	loop1 := newLoop(newApprovals(), &llm.Response{
		Model: "kimi-k2-turbo-preview", Provider: "moonshot",
		ToolCalls: []llm.ToolCall{gatedCall},
	})
	if _, err := loop1.Run(ctx, sess); !errors.Is(err, ErrTurnSuspended) {
		t.Fatalf("run1: want ErrTurnSuspended, got %v", err)
	}
	if loop1.suspended == nil {
		t.Fatal("run1: the turn must record what it suspended on")
	}

	// The request times out while nothing is running; the reconciler restores that decision.
	resumeApprovals := newApprovals()
	resumeApprovals.RestoreDecided(loop1.suspended.approvalID, "bash", gatedCall.Function.Arguments,
		sess.ID, policy.ApprovalTimedOut)

	// Run 2 (the resume): the tool must not run, and the call that writes the reply must be told
	// which call was refused and that the approval timed out. The model states it in its own words;
	// the framework does not edit the reply (no-canned-replies rule).
	const written = "I could not run bash: the approval request timed out."
	mock := &requestCapturingCompleter{responses: []*llm.Response{
		{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: ""},
		{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: written},
	}}
	loop2 := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM: mock, Tools: reg, Approvals: resumeApprovals, Context: NewContextBuilder(DefaultContextConfig()),
	})
	reply, err := loop2.Run(ctx, sess)
	if err != nil {
		t.Fatalf("a timeout is a normal outcome, not a loop error: %v", err)
	}
	if bash.calls != 0 {
		t.Fatalf("a timed-out gated call ran anyway (%d times)", bash.calls)
	}
	told := false
	for _, req := range mock.requests {
		if messagesContain(req.Messages, "REFUSED IN THIS TURN") &&
			messagesContain(req.Messages, "bash") && messagesContain(req.Messages, "timed out") {
			told = true
		}
	}
	if !told {
		t.Fatalf("the reply call must tell the model that bash was refused because the approval timed out")
	}
	if reply != written {
		t.Fatalf("the reply must be the model's own text, unedited; got %q", reply)
	}
}

// A readable answer stands as written. The refusal reaches the model before it writes
// (refusalNote on the reflect request); appending framework text to the model's reply broke
// the rule that framework text never replaces or edits the model's reply.
func TestFinalizeContent_ReturnsAReadableAnswerUnchanged(t *testing.T) {
	l := NewLoop(DefaultLoopConfig(), LoopDeps{})
	l.rememberApprovalRefusal("send_email", policy.ApprovalTimedOut)
	s := sessionWithGateRefusalResult("send_email")
	s.AddAssistantMessage("I drafted the email to the client.", nil)

	if got := l.finalizeContent(context.Background(), s); got != "I drafted the email to the client." {
		t.Fatalf("the model's readable answer must stand unchanged; got %q", got)
	}
	note := refusalNote(l.refusalsThisTurn())
	if !strings.Contains(note, "send_email") || !strings.Contains(note, "timed out") {
		t.Fatalf("the refusal note for the reply call must name the tool and the timeout; got %q", note)
	}
}
