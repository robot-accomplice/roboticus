package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

type countingExecutor struct {
	calls   int
	results []string
	failErr error
}

func (e *countingExecutor) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	idx := e.calls
	e.calls++
	if e.failErr != nil && idx == 0 {
		return "", 0, e.failErr
	}
	if idx < len(e.results) {
		return e.results[idx], 1, nil
	}
	return "default response", 1, nil
}

// retryOnEmptyGuard rejects empty content with Retry: true (unlike EmptyResponseGuard which uses Retry: false).
type retryOnEmptyGuard struct{}

func (g *retryOnEmptyGuard) Name() string { return "retry_on_empty" }
func (g *retryOnEmptyGuard) Check(content string) GuardResult {
	if content == "" {
		return GuardResult{Passed: false, Content: content, Retry: true, Reason: "empty response"}
	}
	return GuardResult{Passed: true, Content: content}
}

func TestRetryPolicy_Defaults(t *testing.T) {
	p := DefaultRetryPolicy()
	if p.MaxRetries != 2 {
		t.Errorf("MaxRetries = %d, want 2", p.MaxRetries)
	}
	if !p.InjectReason {
		t.Error("InjectReason should default to true")
	}
	if !p.PreserveChain {
		t.Error("PreserveChain should default to true")
	}
}

func TestGuardRetry_PassFirstTime(t *testing.T) {
	executor := &countingExecutor{results: []string{"good response"}}
	chain := NewGuardChain(&retryOnEmptyGuard{})

	content, turns, err := retryWithGuards(context.Background(), executor, NewSession("s", "a", "n"), chain, DefaultRetryPolicy())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if content != "good response" {
		t.Errorf("content = %q, want %q", content, "good response")
	}
	if turns != 1 {
		t.Errorf("turns = %d, want 1", turns)
	}
	if executor.calls != 1 {
		t.Errorf("executor called %d times, want 1", executor.calls)
	}
}

func TestRetryInstruction_ExecutionTruthArtifactFailurePreservesExpectedPath(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "Please retry using the explicit path tmp/acme-interview-prep-soak.md.",
		SelectedToolNames: []string{"write_file", "get_runtime_context"},
	}
	instruction := retryInstructionForGuardResult(
		[]string{"execution_truth"},
		"claimed persistent artifact creation without artifact-writing tool evidence",
		ctx,
	)
	for _, want := range []string{
		"artifact-writing turn",
		"write_file",
		"tmp/acme-interview-prep-soak.md",
		"do not add, remove, absolutize, or rewrite path segments",
	} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("retry instruction missing %q:\n%s", want, instruction)
		}
	}
}

func TestRetryInstruction_ExecutionTruthArtifactContentAnchor(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "Create a Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows. The file must have a heading containing Acme Interview Prep.",
		SelectedToolNames: []string{"write_file", "http_fetch"},
	}
	instruction := retryInstructionForGuardResult(
		[]string{"execution_truth"},
		"artifact-write proof omitted required content anchor",
		ctx,
	)
	for _, want := range []string{
		"artifact-writing turn",
		"write_file",
		"tmp/web-source-artifact-soak.md",
		"agent workflows",
		"Acme Interview Prep",
	} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("retry instruction missing %q:\n%s", want, instruction)
		}
	}
}

func TestRetryInstruction_ExecutionTruthMemoryPersistenceClaim(t *testing.T) {
	instruction := retryInstructionForGuardResult(
		[]string{"execution_truth"},
		"claimed memory or policy persistence without persistence tool evidence",
		&GuardContext{},
	)
	for _, want := range []string{
		"without claiming durable memory",
		"unless a selected persistence tool succeeded",
		"do not say feedback was recorded",
	} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("retry instruction missing %q:\n%s", want, instruction)
		}
	}
}

func TestRetryInstruction_ExecutionTruthWebSourcedArtifactSourceRead(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "Use a web/browser/source-read tool to inspect https://example.com, then create a short Markdown file at tmp/web-source-artifact-soak.md for Acme interview prep about agent workflows.",
		SelectedToolNames: []string{"write_file", "http_fetch"},
	}
	instruction := retryInstructionForGuardResult(
		[]string{"execution_truth"},
		"web-sourced artifact turn finalized without successful source-read evidence",
		ctx,
	)
	for _, want := range []string{
		"Before writing",
		"http_fetch",
		"https://example.com",
		"successful source-read output",
	} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("retry instruction missing %q:\n%s", want, instruction)
		}
	}
}

func TestRetryInstruction_ExecutionTruthMemoryBackedAction(t *testing.T) {
	instruction := retryInstructionForGuardResult(
		[]string{"execution_truth"},
		"memory-backed proactive action finalized without memory evidence, concrete blocker, or necessary question",
		&GuardContext{SelectedToolNames: []string{"http_fetch", "recall_memory", "get_runtime_context", "write_file"}},
	)
	for _, want := range []string{
		"memory-backed proactive-action",
		"recall_memory",
		"get_runtime_context",
		"JSON fallback tool_call block",
		"Do not say you searched",
		"possible-action lists",
	} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("retry instruction missing %q:\n%s", want, instruction)
		}
	}
	for _, reject := range []string{"http_fetch", "write_file"} {
		if strings.Contains(instruction, reject) {
			t.Fatalf("retry instruction included unrelated tool %q:\n%s", reject, instruction)
		}
	}
}

func TestGuardRetry_FailThenPass(t *testing.T) {
	executor := &countingExecutor{results: []string{"", "good on retry"}}
	chain := NewGuardChain(&retryOnEmptyGuard{})

	content, _, err := retryWithGuards(context.Background(), executor, NewSession("s", "a", "n"), chain, DefaultRetryPolicy())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if content != "good on retry" {
		t.Errorf("content = %q, want %q", content, "good on retry")
	}
	if executor.calls != 2 {
		t.Errorf("executor called %d times, want 2", executor.calls)
	}
}

func TestGuardRetry_ExhaustRetries(t *testing.T) {
	executor := &countingExecutor{results: []string{"", "", ""}}
	chain := NewGuardChain(&retryOnEmptyGuard{})

	_, _, err := retryWithGuards(context.Background(), executor, NewSession("s", "a", "n"), chain, DefaultRetryPolicy())
	if err == nil {
		t.Fatal("expected error when retries exhausted")
	}
	if !errors.Is(err, core.ErrGuardExhausted) {
		t.Errorf("expected ErrGuardExhausted, got: %v", err)
	}
	// 1 initial + 2 retries = 3 calls
	if executor.calls != 3 {
		t.Errorf("executor called %d times, want 3", executor.calls)
	}
}

func TestGuardRetry_ExecutorError(t *testing.T) {
	executor := &countingExecutor{failErr: errors.New("llm down")}
	chain := NewGuardChain()

	_, _, err := retryWithGuards(context.Background(), executor, NewSession("s", "a", "n"), chain, DefaultRetryPolicy())
	if err == nil {
		t.Fatal("expected executor error to propagate")
	}
}

func TestGuardRetry_NoGuards(t *testing.T) {
	executor := &countingExecutor{results: []string{"any content"}}

	content, _, err := retryWithGuards(context.Background(), executor, NewSession("s", "a", "n"), nil, DefaultRetryPolicy())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if content != "any content" {
		t.Errorf("content = %q, want %q", content, "any content")
	}
}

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
	}, decideGuardRetryAfterProgress, nil)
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
	}, decideGuardRetryAfterProgress, nil)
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

	_, err := retryWithGuardsDetailed(context.Background(), executor, sess, chain, policy, nil, nil, nil)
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
	}, nil, nil)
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
	}, nil, nil)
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

func TestViolationsWarrantForcedToolCall(t *testing.T) {
	// Narrate-instead-of-call rejections warrant forcing tool_choice=required.
	for _, v := range [][]string{
		{"task_deferral"},
		{"execution_truth: action-bearing turn finalized without action-specific tool evidence"},
		{"output_contract", "task_deferral"},
	} {
		if !violationsWarrantForcedToolCall(v) {
			t.Errorf("expected forced tool call for violations %v", v)
		}
	}
	// Unrelated guard rejections must not force a tool call.
	for _, v := range [][]string{
		{"output_contract"},
		{"named_topic_continuity"},
		nil,
	} {
		if violationsWarrantForcedToolCall(v) {
			t.Errorf("did not expect forced tool call for violations %v", v)
		}
	}
}
