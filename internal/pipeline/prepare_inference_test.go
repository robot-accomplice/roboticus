package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

func TestPrepareForInference_DoesNotPrecompactSessionMessages(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := session.New("s-prepare", "agent-1", "TestBot")

	sess.AddSystemMessage("System prompt")
	for i := 0; i < 20; i++ {
		sess.AddUserMessageWithTopic(strings.Repeat("user message ", 80), "topic-a")
		sess.AddAssistantMessageWithTopic(strings.Repeat("assistant reply ", 80), nil, "topic-a")
	}

	before := len(sess.Messages())
	if before <= 5 {
		t.Fatalf("test setup invalid: before=%d", before)
	}

	pipe.PrepareForInference(t.Context(), sess, 0, turnpolicy.TurnEnvelopePolicy{})

	after := len(sess.Messages())
	if after != before {
		t.Fatalf("prepare inference must not precompact session history, before=%d after=%d", before, after)
	}
	if got := sess.Messages()[1].TopicTag; got != "topic-a" {
		t.Fatalf("topic tag was not preserved before request assembly: %q", got)
	}
}

type captureSessionSizeExecutor struct {
	seenMessages int
}

func (e *captureSessionSizeExecutor) RunLoop(_ context.Context, sess *session.Session) (string, int, error) {
	e.seenMessages = len(sess.Messages())
	sess.AddAssistantMessage("ok", nil)
	return "ok", 1, nil
}

func TestPipeline_DoesNotPrecompactSessionBeforeExecutor(t *testing.T) {
	store := testutil.TempStore(t)
	bgw := core.NewBackgroundWorker(1)
	exec := &captureSessionSizeExecutor{}
	pipe := &Pipeline{
		store:    store,
		executor: exec,
		bgWorker: bgw,
	}
	sess := session.New("s-run", "agent-1", "TestBot")
	sess.AddSystemMessage("System prompt")
	for i := 0; i < 20; i++ {
		sess.AddUserMessageWithTopic(strings.Repeat("user message ", 80), "topic-a")
		sess.AddAssistantMessageWithTopic(strings.Repeat("assistant reply ", 80), nil, "topic-a")
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		sess.ID, sess.AgentID, "scope:test",
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`,
		"t1", sess.ID,
	); err != nil {
		t.Fatalf("insert turn: %v", err)
	}

	before := len(sess.Messages())
	if before <= 5 {
		t.Fatalf("test setup invalid: before=%d", before)
	}

	if _, err := pipe.runStandardInferenceWithTrace(context.Background(), Config{}, sess, "m1", "t1", nil); err != nil {
		t.Fatalf("runStandardInferenceWithTrace: %v", err)
	}

	after := len(sess.Messages())
	if exec.seenMessages != before {
		t.Fatalf("executor should see unmodified session history before request assembly, before=%d executor=%d", before, exec.seenMessages)
	}
	if after != exec.seenMessages+1 {
		t.Fatalf("expected assistant append after executor, executor=%d after=%d", exec.seenMessages, after)
	}
	if got := sess.Messages()[1].TopicTag; got != "topic-a" {
		t.Fatalf("topic tag was not preserved before executor: %q", got)
	}
}

func TestPrepareForInference_SuppressesConversationModeWhenContinuationApplied(t *testing.T) {
	// A short affirmation/continuation of a pending action ("yes, go ahead")
	// gets contextualized into a continuation directive (SetTurnExecutionNote);
	// it must NOT also be framed as a lightweight social greeting, or the model
	// answers with chitchat and drops the pending action.
	pipe := New(PipelineDeps{})
	sess := session.New("s-continuation", "agent-1", "TestBot")
	sess.AddUserMessage("yes, go ahead")
	sess.SetTaskVerificationHints("conversational", "simple", "execute_directly", nil)
	sess.SetTurnExecutionNote("Current-turn continuation context\nExecution instruction: execute the resolved pending action now")

	pipe.PrepareForInference(t.Context(), sess, 0, turnpolicy.TurnEnvelopePolicy{
		Weight:                 turnpolicy.TurnWeightLight,
		LightweightToolSurface: true,
	})

	for _, msg := range sess.Messages() {
		if msg.Role == "system" && strings.Contains(msg.Content, "[Conversation Mode]") {
			t.Fatalf("conversation mode must be suppressed when a continuation directive is active: %q", msg.Content)
		}
	}
}

func TestPrepareForInference_AddsSocialTurnConversationModeInstruction(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := session.New("s-social", "agent-1", "TestBot")
	sess.AddUserMessage("What's going on?")
	sess.SetTaskVerificationHints("conversational", "simple", "execute_directly", nil)

	pipe.PrepareForInference(t.Context(), sess, 0, turnpolicy.TurnEnvelopePolicy{
		Weight:                 turnpolicy.TurnWeightLight,
		LightweightToolSurface: true,
	})

	found := false
	for _, msg := range sess.Messages() {
		if msg.Role == "system" && strings.Contains(msg.Content, "[Conversation Mode]") {
			found = true
			if !strings.Contains(msg.Content, "Do not mention sandbox state") {
				t.Fatalf("conversation mode note missing operational-status constraint: %q", msg.Content)
			}
		}
	}
	if !found {
		t.Fatal("expected conversation mode instruction to be injected")
	}
	if !sess.NoToolsForTurn() {
		t.Fatal("expected pure social greeting in Conversation Mode to set NoToolsForTurn (KOP-395)")
	}
	// A subsequent non-greeting turn must clear NoToolsForTurn.
	sess.AddUserMessage("Check my calendar for tomorrow.")
	sess.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	pipe.PrepareForInference(t.Context(), sess, 0, turnpolicy.TurnEnvelopePolicy{
		Weight: turnpolicy.TurnWeightStandard,
	})
	if sess.NoToolsForTurn() {
		t.Fatal("non-greeting turn must reset NoToolsForTurn to false")
	}
}

func TestBuildDelegationReportingContract_RequiresEvidenceAndGapReporting(t *testing.T) {
	msg := buildDelegationReportingContract("subagent ran ls and found 12 markdown files")
	if !strings.Contains(msg, "[Delegation Reporting Contract]") {
		t.Fatal("expected delegation reporting contract header")
	}
	if !strings.Contains(msg, "Treat delegated output as evidence") {
		t.Fatal("expected delegated output to be framed as evidence")
	}
	if !strings.Contains(msg, "Subagents report to you; they do not report directly to the operator") {
		t.Fatal("expected contract to enforce orchestrator-only operator reporting")
	}
	if !strings.Contains(msg, "cite the concrete evidence or artifacts") {
		t.Fatal("expected contract to require concrete evidence or artifacts")
	}
	if !strings.Contains(msg, "remaining gaps, uncertainty, or unverified assumptions") {
		t.Fatal("expected contract to require gap and uncertainty reporting")
	}
	if !strings.Contains(msg, "Do not claim the delegated task succeeded unless the attached result proves it") {
		t.Fatal("expected contract to forbid unsupported delegated success claims")
	}
	if !strings.Contains(msg, "Repackage delegated results for the operator in clear operator-facing language") {
		t.Fatal("expected contract to require operator-facing repackaging")
	}
}
