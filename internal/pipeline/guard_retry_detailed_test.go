// Code organization: test file split from guard_retry_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type contextualRetryGuard struct{}

func (g *contextualRetryGuard) Name() string { return "contextual_retry" }
func (g *contextualRetryGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true, Content: content}
}
func (g *contextualRetryGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || !ctx.HasToolResult("fixer") {
		return GuardResult{Passed: false, Retry: true, Reason: "missing fixer"}
	}
	return GuardResult{Passed: true, Content: content}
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
	chain := NewGuardChain(&contextualRetryGuard{})
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("please fix this")

	result, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, DefaultRetryPolicy(), func() *GuardContext {
		return (&Pipeline{}).buildGuardContext(sess)
	}, nil, nil, nil)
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
func (g *narrativeOnlyRetryGuard) Check(content string) GuardResult {
	return GuardResult{Passed: false, Retry: true, Reason: "response repeats previous assistant message"}
}

func TestGuardRetryDetailed_SuppressesNarrativeOnlyRetryAfterExecutionProgress(t *testing.T) {
	executor := &countingExecutor{results: []string{"Created the note."}}
	chain := NewGuardChain(&narrativeOnlyRetryGuard{})
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("create the note")
	sess.AddToolResult("call-1", "obsidian_write", "wrote 12 bytes", false)

	result, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, DefaultRetryPolicy(), func() *GuardContext {
		return (&Pipeline{}).buildGuardContext(sess)
	}, decideGuardRetryAfterProgress, nil, nil)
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

func (g *webEvidenceRetryGuard) Name() string { return "execution_truth" }
func (g *webEvidenceRetryGuard) Check(content string) GuardResult {
	// The recovered answer is grounded in the fetched source (it cites the URL),
	// without internal "Source evidence" scaffolding.
	if strings.Contains(content, "example.com") {
		return GuardResult{Passed: true, Content: content}
	}
	return GuardResult{Passed: false, Retry: true, Reason: "successful web evidence was not used in final answer"}
}

func TestGuardRetryDetailed_ProjectsWebReadEvidenceBeforeRetry(t *testing.T) {
	executor := &countingExecutor{results: []string{"I cannot browse from here."}}
	chain := NewGuardChain(&webEvidenceRetryGuard{}, &ExecutionTruthGuard{})
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("Use any browser or web tool to open https://example.com and tell me whether this runtime can browse the page.")
	sess.AddToolResult("call-1", "http_fetch", "Source URL: https://example.com\nHTTP 200 200 OK\n<title>Example Domain</title>", false)

	result, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, DefaultRetryPolicy(), func() *GuardContext {
		ctx := (&Pipeline{}).buildGuardContext(sess)
		ctx.RequiredActionEvidence = []string{string(agenttools.OperationWebRead)}
		ctx.SelectedToolNames = []string{"http_fetch"}
		return ctx
	}, decideGuardRetryAfterProgress, nil, nil)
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
func (g namedRetryGuard) Check(string) GuardResult {
	reason := g.reason
	if reason == "" {
		reason = "missing action evidence"
	}
	return GuardResult{Passed: false, Retry: true, Reason: reason}
}

func TestGuardRetryDetailed_UsesGuardSpecificRetryInstruction(t *testing.T) {
	executor := &captureRetryInstructionExecutor{}
	chain := NewGuardChain(namedRetryGuard{name: "task_deferral"})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 1
	policy.ErrorOnExhaust = false
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("schedule the quiet ticker")

	_, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, policy, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if executor.calls != 2 {
		t.Fatalf("executor calls = %d, want 2", executor.calls)
	}
	if !strings.Contains(executor.lastSystem, "Perform the requested action with the selected tools now") {
		t.Fatalf("retry instruction = %q, want task_deferral directive", executor.lastSystem)
	}
}

func TestGuardRetryDetailed_ArtifactWriteDeferralUsesEvidenceSpecificInstruction(t *testing.T) {
	executor := &captureRetryInstructionExecutor{}
	chain := NewGuardChain(namedRetryGuard{
		name:   "task_deferral",
		reason: "action-bearing turn finalized without action-specific tool evidence or concrete block",
	})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 1
	policy.ErrorOnExhaust = false
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("Write a public dossier to my Obsidian vault as Jonathan Machen - Public Dossier.md")
	guardCtx := &GuardContext{
		UserPrompt:        "Write a public dossier to my Obsidian vault as Jonathan Machen - Public Dossier.md",
		SelectedToolNames: []string{"get_runtime_context", "obsidian_write", "write_file"},
		PreviousAssistant: "I created the dossier.",
	}

	_, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, policy, func() *GuardContext {
		return guardCtx
	}, nil, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if executor.calls != 2 {
		t.Fatalf("executor calls = %d, want 2", executor.calls)
	}
	for _, want := range []string{
		"This is an artifact-writing turn",
		"obsidian_write or write_file",
		"artifact-write proof",
		"Do not claim the artifact exists without artifact-write evidence",
	} {
		if !strings.Contains(executor.lastSystem, want) {
			t.Fatalf("retry instruction = %q, want substring %q", executor.lastSystem, want)
		}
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
	chain := NewGuardChain(namedRetryGuard{
		name:   "execution_truth",
		reason: "memory-backed proactive action finalized without memory evidence, concrete blocker, or necessary question",
	})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 1
	policy.ErrorOnExhaust = false
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("review memories and take a proactive action")
	guardCtx := &GuardContext{
		RequiredActionEvidence: []string{string(agenttools.OperationMemoryRead)},
		SelectedToolNames:      []string{"search_memories", "get_runtime_context"},
	}

	_, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, policy, func() *GuardContext {
		return guardCtx
	}, nil, nil, nil)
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

func TestSchedulerInventoryRetryInstructionUsesPriorEvidence(t *testing.T) {
	ctx := &GuardContext{
		PriorAssistantMessages: []string{
			"Here are the cron jobs: `hourly-health-check`, `workspace cleanup`; schedule `0 * * * *`.",
		},
	}
	got := schedulerInventoryRetryInstruction("turn finalized by narrating a future action instead of answering or executing", ctx)
	for _, want := range []string{
		"observed cron inventory",
		"job names, schedules, task payloads",
		"last_run",
		"execution status",
		"functioning as designed",
		"do not invent new cron jobs",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("instruction = %q, want substring %q", got, want)
		}
	}
}

type artifactWritingRetryExecutor struct {
	calls int
}

func (e *artifactWritingRetryExecutor) RunLoop(_ context.Context, sess *Session) (string, int, error) {
	e.calls++
	switch e.calls {
	case 1:
		return "The dossier has been written to your Obsidian vault.", 1, nil
	case 2:
		proof := agenttools.NewArtifactProof("obsidian_note", "Jonathan Machen - Public Dossier.md", "# Dossier", false).
			WithResolvedPath("/Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md")
		sess.AddToolResultWithMetadata("call-write", "obsidian_write", proof.Output(), proof.Metadata(), false)
		return "The dossier has been written to your Obsidian vault at Jonathan Machen - Public Dossier.md.", 1, nil
	default:
		return "unexpected retry", 1, nil
	}
}

func TestGuardRetryDetailed_ArtifactWriteProofSatisfiesTaskDeferralRetry(t *testing.T) {
	executor := &artifactWritingRetryExecutor{}
	chain := NewGuardChain(&TaskDeferralGuard{})
	policy := DefaultRetryPolicy()
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at /Users/jmachen/Desktop/My Vault")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
	})

	result, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, policy, func() *GuardContext {
		return (&Pipeline{}).buildGuardContext(sess)
	}, nil, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.GuardRetried {
		t.Fatal("GuardRetried = false, want true")
	}
	if result.FinalGuardResult.RetryRequested {
		t.Fatalf("final guard result still requested retry: %+v", result.FinalGuardResult)
	}
	ctx := (&Pipeline{}).buildGuardContext(sess)
	if len(ctx.ToolResults) != 1 || ctx.ToolResults[0].ArtifactProof == nil {
		t.Fatalf("tool results = %+v, want artifact proof", ctx.ToolResults)
	}
	if got := ctx.ToolResults[0].ArtifactProof.ResolvedPath; got != "/Users/jmachen/Desktop/My Vault/Jonathan Machen - Public Dossier.md" {
		t.Fatalf("resolved artifact path = %q", got)
	}
	if executor.calls != 2 {
		t.Fatalf("executor calls = %d, want 2", executor.calls)
	}
}

// fixedContentExecutor always returns a fixed content string.
type fixedContentExecutor struct{ content string }

func (s *fixedContentExecutor) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	return s.content, 1, nil
}

// alwaysRetryGuard always fails with RetryRequested=true for the configured guard name.
type alwaysRetryGuard struct {
	name   string
	reason string
}

func (g alwaysRetryGuard) Name() string { return g.name }
func (g alwaysRetryGuard) Check(_ string) GuardResult {
	return GuardResult{Passed: false, Retry: true, Reason: g.reason}
}

func firstViolation(r ApplyResult) string {
	if len(r.Violations) == 0 {
		return ""
	}
	return r.Violations[0]
}

func TestRetryWithGuardsDetailed_JudgeForgivesInScopeRetry(t *testing.T) {
	// A guard requests retry; the injected judgeForgive returns true for the
	// in-scope guard -> the retry is suppressed (forgiven) and the response stands.
	exec := &fixedContentExecutor{content: "I can't read your email — it isn't configured."}
	guards := NewGuardChain(alwaysRetryGuard{name: "task_deferral", reason: "narrated deferral"})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 2
	forgave := false
	run, err := retryWithGuardsDetailed(context.Background(), exec, NewSession("s", "a", "B"), guards, policy,
		func() *GuardContext { return &GuardContext{} },
		nil, // no progress-based decideRetry
		func(r ApplyResult, _ *GuardContext) bool { forgave = true; return guardIsForgivable(firstViolation(r)) },
		nil,
	)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !forgave {
		t.Fatal("judge should have been consulted on the in-scope retry")
	}
	if !run.RetrySuppressed {
		t.Fatal("forgiven retry must be suppressed (treated as pass), not retried")
	}
	if run.Turns != 1 {
		t.Fatalf("forgiven retry must not re-run inference; turns=%d want 1", run.Turns)
	}
}

func TestRetryWithGuardsDetailed_DoesNotForgiveWhenHardSafetyGuardCoFires(t *testing.T) {
	// ABORT v1.3.4 dealbreaker: ApplyFullWithContext short-circuits at the FIRST retry
	// guard, so when task_deferral (forgivable, earlier) fires, financial_action_truth
	// (later in the chain) never runs and is absent from Violations. Clearing the retry on
	// grounding-judge forgiveness would then ship a fabricated money claim that the financial
	// guard would have caught. The fix re-validates the content against the non-forgivable
	// hard-safety guards before forgiving; financial_action_truth fires there and denies it.
	exec := &fixedContentExecutor{content: "Done — I transferred the funds."}
	guards := NewGuardChain(
		alwaysRetryGuard{name: "task_deferral", reason: "narrated deferral"},
		alwaysRetryGuard{name: "financial_action_truth", reason: "claimed an unverified transfer"},
	)
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 2
	policy.ErrorOnExhaust = false // exhaustion is the point: the pipeline fail-closes on the retained RetryRequested
	run, _ := retryWithGuardsDetailed(context.Background(), exec, NewSession("s", "a", "B"), guards, policy,
		func() *GuardContext { return &GuardContext{} },
		nil,
		func(r ApplyResult, _ *GuardContext) bool { return guardIsForgivable(firstViolation(r)) },
		nil,
	)
	if run.RetrySuppressed {
		t.Fatal("must NOT forgive when a hard-safety guard would fire; the fabricated claim must stay on the fail-closed path")
	}
	if !run.FinalGuardResult.RetryRequested {
		t.Fatalf("final result must keep RetryRequested so the financial fail-closed fires; got %+v", run.FinalGuardResult)
	}
}

func TestRetryWithGuardsDetailed_JudgeUpheldRetriesIncrementGuardRetryCount(t *testing.T) {
	// A forgivable guard keeps requesting retry and the judge UPHOLDS every time
	// (returns false, the not-forgiven path). Each judge-mediated re-inference
	// must increment GuardRetryCount so guard_retry_count reflects reality for
	// RCA — RCA turn 696abbc9 had inference_attempts=6 but guard_retry_count=0
	// because the judge-mediated retries never bumped the flat GuardRetried bool.
	exec := &countingExecutor{results: []string{"narrated deferral", "still deferring", "and again"}}
	guards := NewGuardChain(alwaysRetryGuard{name: "task_deferral", reason: "narrated deferral"})
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 2
	policy.ErrorOnExhaust = false
	upheld := 0
	run, err := retryWithGuardsDetailed(context.Background(), exec, NewSession("s", "a", "B"), guards, policy,
		func() *GuardContext { return &GuardContext{} },
		nil, // no progress-based decideRetry
		func(_ ApplyResult, _ *GuardContext) bool { upheld++; return false }, // judge upholds (never forgives)
		nil,
	)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !run.GuardRetried {
		t.Fatal("GuardRetried = false, want true")
	}
	if run.GuardRetryCount != 2 {
		t.Fatalf("GuardRetryCount = %d, want 2 (two judge-mediated re-inferences after the initial attempt)", run.GuardRetryCount)
	}
	if exec.calls != 3 {
		t.Fatalf("executor calls = %d, want 3 (initial + 2 retries)", exec.calls)
	}
	if upheld < 2 {
		t.Fatalf("judge consulted %d times, want >= 2 (one per retry decision)", upheld)
	}
}

func TestViolationsWarrantForcedToolCall(t *testing.T) {
	// An action-bearing turn (the prompt demands a tool be used) is the only case
	// where forcing tool_choice=required is correct.
	actionCtx := &GuardContext{UserPrompt: "use the cron tool to run the daily briefing now"}
	// Narrate-instead-of-call rejections warrant forcing tool_choice=required.
	for _, v := range [][]string{
		{"task_deferral"},
		{"execution_truth: action-bearing turn finalized without action-specific tool evidence"},
		{"output_contract", "task_deferral"},
	} {
		if !violationsWarrantForcedToolCall(v, actionCtx) {
			t.Errorf("expected forced tool call for violations %v", v)
		}
	}
	// Self-contained exercise C0 rows (conversational/introspective/memory) may trip
	// task_deferral on narrated phrasing, but the turn never required observable tool
	// proof — forcing required there is wrong and fails on Jamba-class models that
	// cannot honor a forced tool choice.
	for _, prompt := range []string{
		"Say hello.",
		"When should you refuse a request instead of attempting it?",
		"Do you have any memories stored?",
	} {
		if violationsWarrantForcedToolCall([]string{"task_deferral"}, &GuardContext{UserPrompt: prompt}) {
			t.Errorf("did not expect forced tool call for self-contained prompt %q", prompt)
		}
	}
	// Unrelated guard rejections must not force a tool call.
	for _, v := range [][]string{
		{"output_contract"},
		nil,
	} {
		if violationsWarrantForcedToolCall(v, actionCtx) {
			t.Errorf("did not expect forced tool call for violations %v", v)
		}
	}
}
