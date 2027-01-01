package pipeline

import (
	"context"
	"testing"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// newGrowthTestPipeline builds a minimal Pipeline wired only with the store so
// post-turn growth can be exercised without spinning up the full dependency
// graph.
func newGrowthTestPipeline(t *testing.T) *Pipeline {
	t.Helper()
	store := testutil.TempStore(t)
	return &Pipeline{store: store}
}

func seedPlan(t *testing.T, store *db.Store, sessionID, taskID string, subgoals []string) {
	t.Helper()
	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), store)
	if err := mm.RecordPlan(context.Background(), sessionID, taskID, "task plan", agentmemory.PlanPayload{
		Subgoals: subgoals,
	}); err != nil {
		t.Fatalf("seed plan: %v", err)
	}
}

// A covered subgoal must not leave an open question: it would be re-injected
// into the next prompt as unfinished work.
func TestGrowExecutiveState_CoveredSubgoalOpensNoQuestion(t *testing.T) {
	p := newGrowthTestPipeline(t)
	seedPlan(t, p.store, "s1", "t1", []string{"identify affected systems"})

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("What systems are affected by the cache bug?")
	sess.SetTaskVerificationHints("analysis", "moderate", "execute_directly", []string{"identify affected systems"})
	sess.SetMemoryContext("[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.9] Billing service depends on Ledger service\n")

	p.postTurn().GrowExecutiveState(context.Background(), sess,
		"The affected systems are billing and ledger based on the dependency evidence.")

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	state, err := mm.LoadExecutiveState(context.Background(), "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.UnresolvedQuestions) != 0 {
		t.Fatalf("expected no unresolved questions when subgoal is covered, got %+v", state.UnresolvedQuestions)
	}
}

func TestGrowExecutiveState_OpensUnresolvedQuestionOnToolError(t *testing.T) {
	p := newGrowthTestPipeline(t)
	seedPlan(t, p.store, "s1", "t1", []string{"propose remediation plan"})

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Propose a remediation plan.")
	sess.AddToolResult("tc-1", "read_file", "permission denied", true)
	sess.SetTaskVerificationHints("analysis", "complex", "execute_directly",
		[]string{"propose remediation plan"})

	res := p.postTurn().GrowExecutiveState(context.Background(), sess,
		"I could not read the deployment config.")

	if res.Signal != "tool_error" {
		t.Fatalf("expected Signal=tool_error, got %q", res.Signal)
	}
	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	state, err := mm.LoadExecutiveState(context.Background(), "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.UnresolvedQuestions) != 1 {
		t.Fatalf("expected one unresolved question on tool error, got %+v", state.UnresolvedQuestions)
	}
	if state.UnresolvedQuestions[0].Payload["blocking_subgoal"] != "propose remediation plan" {
		t.Fatalf("expected blocking_subgoal payload, got %+v", state.UnresolvedQuestions[0].Payload)
	}
}

func TestGrowExecutiveState_DoesNotOpenFormattingOnlyUnresolvedQuestion(t *testing.T) {
	p := newGrowthTestPipeline(t)
	seedPlan(t, p.store, "s1", "t1", []string{"Reply with only the number 1."})

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Reply with only the number 1.")
	sess.SetTaskVerificationHints("task", "simple", "execute_directly", []string{"Reply with only the number 1."})

	p.postTurn().GrowExecutiveState(context.Background(), sess, "1")

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	state, err := mm.LoadExecutiveState(context.Background(), "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.UnresolvedQuestions) != 0 {
		t.Fatalf("expected no unresolved questions for formatting-only directive, got %+v", state.UnresolvedQuestions)
	}
}

func TestGrowExecutiveState_ResolvesPriorOpenQuestion(t *testing.T) {
	p := newGrowthTestPipeline(t)
	ctx := context.Background()
	seedPlan(t, p.store, "s1", "t1", []string{"identify affected systems"})

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	if err := mm.RecordUnresolvedQuestion(ctx, "s1", "t1",
		"unresolved: identify affected systems",
		agentmemory.UnresolvedQuestionPayload{BlockingSubgoal: "identify affected systems"}); err != nil {
		t.Fatal(err)
	}

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Which systems were affected?")
	sess.SetTaskVerificationHints("analysis", "moderate", "execute_directly", []string{"identify affected systems"})
	sess.SetMemoryContext("[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.9] Billing and ledger are affected\n")

	p.postTurn().GrowExecutiveState(ctx, sess,
		"The affected systems are billing and ledger, with the ledger service downstream.")

	state, err := mm.LoadExecutiveState(ctx, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.UnresolvedQuestions) != 0 {
		t.Fatalf("expected prior question resolved, got %+v", state.UnresolvedQuestions)
	}
}

// KOP-420: prose mentioning "unclear" about X must NOT block resolution of an unrelated
// open question when the turn completed structurally without tool failures.
func TestGrowExecutiveState_ProseUnclearDoesNotBlockResolution(t *testing.T) {
	p := newGrowthTestPipeline(t)
	ctx := context.Background()
	seedPlan(t, p.store, "s1", "t1", []string{"identify affected systems"})

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	if err := mm.RecordUnresolvedQuestion(ctx, "s1", "t1",
		"unresolved: identify affected systems",
		agentmemory.UnresolvedQuestionPayload{BlockingSubgoal: "identify affected systems"}); err != nil {
		t.Fatal(err)
	}

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Which systems were affected?")
	sess.SetTaskVerificationHints("analysis", "moderate", "execute_directly", []string{"identify affected systems"})

	res := p.postTurn().GrowExecutiveState(ctx, sess,
		"The log is unclear about the start time, and the affected systems are billing and ledger.")

	if res.Signal != "turn_completed" {
		t.Fatalf("expected Signal=turn_completed, got %q", res.Signal)
	}
	state, err := mm.LoadExecutiveState(ctx, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.UnresolvedQuestions) != 0 {
		t.Fatalf("prose containing 'unclear' must not block resolving open question, got %+v", state.UnresolvedQuestions)
	}
}

func TestGrowExecutiveState_DoesNotResolveWhenToolFailed(t *testing.T) {
	p := newGrowthTestPipeline(t)
	ctx := context.Background()
	seedPlan(t, p.store, "s1", "t1", []string{"identify affected systems"})

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	if err := mm.RecordUnresolvedQuestion(ctx, "s1", "t1",
		"unresolved: identify affected systems",
		agentmemory.UnresolvedQuestionPayload{BlockingSubgoal: "identify affected systems"}); err != nil {
		t.Fatal(err)
	}

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Which systems were affected?")
	sess.AddToolResult("tc-err", "read_file", "file not found", true)
	sess.SetTaskVerificationHints("analysis", "moderate", "execute_directly", []string{"identify affected systems"})

	res := p.postTurn().GrowExecutiveState(ctx, sess, "Could not inspect the dependency file.")
	if res.Signal != "tool_error" {
		t.Fatalf("expected Signal=tool_error, got %q", res.Signal)
	}
	state, err := mm.LoadExecutiveState(ctx, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.UnresolvedQuestions) < 1 {
		t.Fatalf("expected unresolved question to remain when a tool failed, got %+v", state.UnresolvedQuestions)
	}
}

// (removed) TestGrowExecutiveState_DoesNotVerifyOrResolveWhenVerifierFails was deleted with the guards and verifier in ad43dc6e:
// the verifier it exercised no longer exists.

func TestGrowExecutiveState_ReturnsCountsForTelemetry(t *testing.T) {
	p := newGrowthTestPipeline(t)
	ctx := context.Background()
	seedPlan(t, p.store, "s1", "t1", []string{"propose remediation plan"})

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Propose a remediation plan.")
	sess.AddToolResult("tc-1", "read_file", "permission denied", true)
	sess.SetTaskVerificationHints("analysis", "complex", "execute_directly",
		[]string{"propose remediation plan"})

	result := p.postTurn().GrowExecutiveState(ctx, sess,
		"The remediation plan could not be completed due to missing access.")

	if result.TaskID != "t1" {
		t.Fatalf("expected TaskID=t1, got %q", result.TaskID)
	}
	if result.Signal != "tool_error" {
		t.Fatalf("expected Signal=tool_error, got %q", result.Signal)
	}
	if result.QuestionsOpened != 1 {
		t.Fatalf("expected one question opened on tool error, got %+v", result)
	}
}

func TestAnnotateExecutivePlanWrite_RecordsSubgoalsAndDiff(t *testing.T) {
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("task_synthesis")
	trace.AnnotateExecutivePlanWrite(tr, "t-1",
		[]string{"diagnose", "remediate", "notify"},
		[]string{"notify"},
		[]string{"rollback"},
	)
	tr.EndSpan("ok")

	pt := tr.Finish("turn-1", "test")
	if len(pt.Stages) == 0 {
		t.Fatal("expected stage to be recorded")
	}
	meta := pt.Stages[0].Metadata
	if got, ok := meta["executive.plan_recorded"].(bool); !ok || !got {
		t.Fatalf("expected executive.plan_recorded=true, got %+v", meta["executive.plan_recorded"])
	}
	if got, ok := meta["executive.checkpoint_recorded"].(bool); !ok || !got {
		t.Fatalf("expected executive.checkpoint_recorded=true, got %+v", meta["executive.checkpoint_recorded"])
	}
	if _, ok := meta["executive.subgoals_added"]; !ok {
		t.Fatalf("expected executive.subgoals_added annotation")
	}
	if _, ok := meta["executive.subgoals_removed"]; !ok {
		t.Fatalf("expected executive.subgoals_removed annotation")
	}
}

func TestAnnotateExecutivePlanWrite_OmitsCheckpointWhenUnchanged(t *testing.T) {
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("task_synthesis")
	trace.AnnotateExecutivePlanWrite(tr, "t-1", []string{"diagnose"}, nil, nil)
	tr.EndSpan("ok")

	meta := tr.Finish("turn-1", "test").Stages[0].Metadata
	if _, ok := meta["executive.checkpoint_recorded"]; ok {
		t.Fatal("should not annotate checkpoint when subgoals unchanged")
	}
}

func TestGrowExecutiveState_RecordsAssumptionsFromResponse(t *testing.T) {
	p := newGrowthTestPipeline(t)
	ctx := context.Background()
	seedPlan(t, p.store, "s1", "t1", []string{"migrate auth service"})

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Migrate the auth service.")
	sess.SetTaskVerificationHints("analysis", "complex", "execute_directly", []string{"migrate auth service"})
	sess.SetMemoryContext("[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.9] auth service migration runbook\n")

	result := p.postTurn().GrowExecutiveState(ctx, sess,
		"I'll assume that the new auth service runs on the same ports. Presumably, the ledger team has signed off on the rollout.")

	if result.AssumptionsRecorded != 2 {
		t.Fatalf("expected 2 assumptions recorded, got %+v", result)
	}

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	state, err := mm.LoadExecutiveState(ctx, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Assumptions) != 2 {
		t.Fatalf("expected two assumption entries persisted, got %+v", state.Assumptions)
	}
}

func TestGrowExecutiveState_IdempotentOnRepeatedRuns(t *testing.T) {
	p := newGrowthTestPipeline(t)
	ctx := context.Background()
	seedPlan(t, p.store, "s1", "t1", []string{"propose remediation plan"})

	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Propose a remediation plan.")
	sess.AddToolResult("tc-1", "read_file", "permission denied", true)
	sess.SetTaskVerificationHints("analysis", "complex", "execute_directly",
		[]string{"propose remediation plan"})

	for i := 0; i < 3; i++ {
		p.postTurn().GrowExecutiveState(ctx, sess,
			"Could not read the deployment config.")
	}

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	state, err := mm.LoadExecutiveState(ctx, "s1", "t1")
	if err != nil {
		t.Fatal(err)
	}
	// Repeat turns on the same failed subgoal must not stack duplicate questions.
	if len(state.UnresolvedQuestions) != 1 {
		t.Fatalf("expected exactly one unresolved question after repeat runs, got %d", len(state.UnresolvedQuestions))
	}
}
