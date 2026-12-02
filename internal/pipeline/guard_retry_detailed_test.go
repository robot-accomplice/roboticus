// Code organization: test file split from guard_retry_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/retrypolicy"
)

type contextualRetryGuard struct{}

func (g *contextualRetryGuard) Name() string { return "contextual_retry" }
func (g *contextualRetryGuard) Check(content string) guards.GuardResult {
	return guards.GuardResult{Passed: true, Content: content}
}
func (g *contextualRetryGuard) CheckWithContext(content string, ctx *guards.GuardContext) guards.GuardResult {
	if ctx == nil || !ctx.HasToolResult("fixer") {
		return guards.GuardResult{Passed: false, Retry: true, Reason: "missing fixer"}
	}
	return guards.GuardResult{Passed: true, Content: content}
}

type contextAwareExecutor struct{ calls int }

func (e *contextAwareExecutor) RunLoop(_ context.Context, sess *Session) (string, int, error) {
	e.calls++
	if e.calls > 1 {
		sess.AddToolResult("call-1", "fixer", "done", false)
	}
	return "answer", 1, nil
}

func TestGuardRetryDetailed_RebuildsContextAcrossRetry(t *testing.T) {
	executor := &contextAwareExecutor{}
	chain := guards.NewGuardChain(&contextualRetryGuard{})
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("please fix this")

	result, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, DefaultRetryPolicy(), func() *guards.GuardContext {
		return (&Pipeline{}).buildGuardContext(sess)
	}, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.GuardRetried {
		t.Fatal("GuardRetried = false, want true")
	}
	if executor.calls != 2 {
		t.Fatalf("executor calls = %d, want 2", executor.calls)
	}
	if len(result.InitialGuardResult.Violations) != 1 || result.InitialGuardResult.Violations[0] != "contextual_retry" {
		t.Fatalf("initial violations = %v, want [contextual_retry]", result.InitialGuardResult.Violations)
	}
	if result.FinalGuardResult.RetryRequested || len(result.FinalGuardResult.Violations) != 0 {
		t.Fatalf("final guard result = %+v, want clean pass after retry", result.FinalGuardResult)
	}
}

type narrativeOnlyRetryGuard struct{}

func (g *narrativeOnlyRetryGuard) Name() string { return "non_repetition_v2" }
func (g *narrativeOnlyRetryGuard) Check(content string) guards.GuardResult {
	return guards.GuardResult{Passed: false, Retry: true, Reason: "response repeats previous assistant message"}
}

func TestGuardRetryDetailed_SuppressesNarrativeOnlyRetryAfterExecutionProgress(t *testing.T) {
	executor := &countingExecutor{results: []string{"Created the note."}}
	chain := guards.NewGuardChain(&narrativeOnlyRetryGuard{})
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("create the note")
	sess.AddToolResult("call-1", "obsidian_write", "wrote 12 bytes", false)

	result, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, DefaultRetryPolicy(), func() *guards.GuardContext {
		return (&Pipeline{}).buildGuardContext(sess)
	}, retrypolicy.DecideGuardRetryAfterProgress, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.GuardRetried {
		t.Fatal("GuardRetried = true, want false")
	}
	if !result.RetrySuppressed {
		t.Fatal("RetrySuppressed = false, want true")
	}
	if executor.calls != 1 {
		t.Fatalf("executor calls = %d, want 1", executor.calls)
	}
	if result.RetrySuppressReason == "" {
		t.Fatal("RetrySuppressReason should explain why the retry was suppressed")
	}
}

type webEvidenceRetryGuard struct{}

// Deliberately not a production guard name. The contract under test is the
// web-read evidence projection, which fires because the name is NOT on the
// hard-safety list and the retry is therefore suppressed after tool progress.
// Naming it after a surviving guard would flip that and test nothing.
func (g *webEvidenceRetryGuard) Name() string { return "web_evidence_projection_test" }
func (g *webEvidenceRetryGuard) Check(content string) guards.GuardResult {
	// The recovered answer is grounded in the fetched source (it cites the URL),
	// without internal "Source evidence" scaffolding.
	if strings.Contains(content, "example.com") {
		return guards.GuardResult{Passed: true, Content: content}
	}
	return guards.GuardResult{Passed: false, Retry: true, Reason: "successful web evidence was not used in final answer"}
}

func TestGuardRetryDetailed_ProjectsWebReadEvidenceBeforeRetry(t *testing.T) {
	executor := &countingExecutor{results: []string{"I cannot browse from here."}}
	chain := guards.NewGuardChain(&webEvidenceRetryGuard{})
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("Use any browser or web tool to open https://example.com and tell me whether this runtime can browse the page.")
	sess.AddToolResult("call-1", "http_fetch", "Source URL: https://example.com\nHTTP 200 200 OK\n<title>Example Domain</title>", false)

	result, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, DefaultRetryPolicy(), func() *guards.GuardContext {
		ctx := (&Pipeline{}).buildGuardContext(sess)
		ctx.RequiredActionEvidence = []string{string(agenttools.OperationWebRead)}
		ctx.SelectedToolNames = []string{"http_fetch"}
		return ctx
	}, retrypolicy.DecideGuardRetryAfterProgress, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.GuardRetried {
		t.Fatal("GuardRetried = true, want false")
	}
	if executor.calls != 1 {
		t.Fatalf("executor calls = %d, want 1", executor.calls)
	}
	for _, want := range []string{"https://example.com", "Example Domain"} {
		if !strings.Contains(result.Content, want) {
			t.Fatalf("projected content %q missing %q", result.Content, want)
		}
	}
	if strings.Contains(result.Content, "Source evidence") {
		t.Fatalf("projected content must not ship internal Source-evidence scaffolding: %q", result.Content)
	}
	if result.FinalGuardResult.RetryRequested {
		t.Fatalf("final guard result still requested retry: %+v", result.FinalGuardResult)
	}
}

type captureRetryInstructionExecutor struct {
	calls      int
	lastSystem string
}

func (e *captureRetryInstructionExecutor) RunLoop(_ context.Context, sess *Session) (string, int, error) {
	e.calls++
	messages := sess.Messages()
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "system" {
			e.lastSystem = messages[i].Content
			break
		}
	}
	return "I'll do that next.", 1, nil
}

type namedRetryGuard struct {
	name   string
	reason string
}

func (g namedRetryGuard) Name() string { return g.name }
func (g namedRetryGuard) Check(string) guards.GuardResult {
	reason := g.reason
	if reason == "" {
		reason = "missing action evidence"
	}
	return guards.GuardResult{Passed: false, Retry: true, Reason: reason}
}

// The directive this pins used to be task_deferral's. That guard is deleted, and
// only the hard-safety guards still have directives, so the contract (a guard with
// a registered directive gets its own retry instruction, not the generic one) is
// pinned on financial_action_truth instead.
func TestGuardRetryDetailed_UsesGuardSpecificRetryInstruction(t *testing.T) {
	executor := &captureRetryInstructionExecutor{}
	chain := guards.NewGuardChain(namedRetryGuard{name: "financial_action_truth"})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 1
	policy.ErrorOnExhaust = false
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("schedule the quiet ticker")

	_, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, policy, nil, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if executor.calls != 2 {
		t.Fatalf("executor calls = %d, want 2", executor.calls)
	}
	if !strings.Contains(executor.lastSystem, "Do not claim financial actions unless a financial tool was executed") {
		t.Fatalf("retry instruction = %q, want the financial_action_truth directive", executor.lastSystem)
	}
}

type rejectedAssistantQuarantineExecutor struct {
	calls                    int
	sawRejectedAssistantNext bool
}

func (e *rejectedAssistantQuarantineExecutor) RunLoop(_ context.Context, sess *Session) (string, int, error) {
	e.calls++
	if e.calls == 2 {
		for _, msg := range sess.Messages() {
			if msg.Role == "assistant" && strings.Contains(msg.Content, "I reviewed my memories") {
				e.sawRejectedAssistantNext = true
			}
		}
	}
	content := "I reviewed my memories and found several possible proactive actions I could take."
	sess.AddAssistantMessageWithPhase(content, nil, "think")
	return content, 1, nil
}

func TestGuardRetryDetailed_DiscardsRejectedAssistantForRequiredEvidenceRetry(t *testing.T) {
	executor := &rejectedAssistantQuarantineExecutor{}
	// shouldDiscardRejectedAssistantForRetry keys on RequiredActionEvidence and the
	// reason text, never the guard name, so any surviving name serves here.
	chain := guards.NewGuardChain(namedRetryGuard{
		name:   "action_verification",
		reason: "memory-backed proactive action finalized without memory evidence, concrete blocker, or necessary question",
	})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 1
	policy.ErrorOnExhaust = false
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("review memories and take a proactive action")
	guardCtx := &guards.GuardContext{
		RequiredActionEvidence: []string{string(agenttools.OperationMemoryRead)},
		SelectedToolNames:      []string{"search_memories", "get_runtime_context"},
	}

	_, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, policy, func() *guards.GuardContext {
		return guardCtx
	}, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if executor.calls != 2 {
		t.Fatalf("executor calls = %d, want 2", executor.calls)
	}
	if executor.sawRejectedAssistantNext {
		t.Fatal("guard-rejected assistant prose was preserved into the retry request")
	}
}

// alwaysRetryGuard always fails with RetryRequested=true for the configured guard name.
type alwaysRetryGuard struct {
	name   string
	reason string
}

func (g alwaysRetryGuard) Name() string { return g.name }
func (g alwaysRetryGuard) Check(_ string) guards.GuardResult {
	return guards.GuardResult{Passed: false, Retry: true, Reason: g.reason}
}

func TestRetryWithGuardsDetailed_EachRetryIncrementsGuardRetryCount(t *testing.T) {
	// A guard keeps requesting retry up to the ceiling. Every re-inference must
	// increment GuardRetryCount so guard_retry_count reflects reality for RCA:
	// RCA turn 696abbc9 had inference_attempts=6 but guard_retry_count=0 because
	// the retries only set the flat GuardRetried bool.
	//
	// The test formerly drove these retries through the grounding judge's "upheld"
	// path. The judge is deleted, so the retries are now unconditional, but the
	// counting contract is unchanged and is what this test pins.
	exec := &countingExecutor{results: []string{"narrated deferral", "still deferring", "and again"}}
	chain := guards.NewGuardChain(alwaysRetryGuard{name: "action_verification", reason: "narrated deferral"})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 2
	policy.ErrorOnExhaust = false
	run, err := retryWithGuardsDetailed(context.Background(), exec, NewSession("s", "a", "B"), chain, policy,
		func() *guards.GuardContext { return &guards.GuardContext{} },
		nil, // no progress-based decideRetry
		nil,
	)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !run.GuardRetried {
		t.Fatal("GuardRetried = false, want true")
	}
	if run.GuardRetryCount != 2 {
		t.Fatalf("GuardRetryCount = %d, want 2 (two re-inferences after the initial attempt)", run.GuardRetryCount)
	}
	if exec.calls != 3 {
		t.Fatalf("executor calls = %d, want 3 (initial + 2 retries)", exec.calls)
	}
}
