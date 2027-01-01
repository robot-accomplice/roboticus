package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestNormalizeMemoryRecallArgsFromSession_SkipsAgencyDelegationWrapper(t *testing.T) {
	sess := NewSession("sess-agency-norm", "agent-1", "TestBot")
	sess.AddUserMessage("[Delegated to agency] Autonomous agency action approved by runtime policy.\nExecute review.")
	got, changed := normalizeMemoryRecallArgsFromSession("recall_memory", `{}`, sess)
	if changed {
		t.Fatalf("expected delegation wrapper NOT to backfill recall_memory query, got %q", got)
	}

	normal := NewSession("sess-user-norm", "agent-1", "TestBot")
	normal.AddUserMessage("what hotel did we book in Madeira?")
	got2, changed2 := normalizeMemoryRecallArgsFromSession("recall_memory", `{}`, normal)
	if !changed2 || !strings.Contains(got2, "Madeira") {
		t.Fatalf("expected normal user prompt to backfill recall_memory query, got (%q, %v)", got2, changed2)
	}
}

func TestLoop_UnchangedReadOnlyStreakStopsNonDirectTurn(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-agency-churn", "agent-1", "TestBot")
	sess.AddUserMessage("review pending contradictions")
	tc := llm.ToolCall{
		ID:       "call-recall",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: `{"query":"contradiction"}`},
	}

	// First call returns fresh output, next 3 return identical output -> streak reaches 3.
	loop.noticeUnchangedResult(context.Background(), "recall_memory", "same-body")
	for i := 0; i < unchangedReadOnlyChurnLimit-1; i++ {
		loop.noticeUnchangedResult(context.Background(), "recall_memory", "same-body")
		if loop.shouldTerminateReadOnlyExploration(sess, tc) {
			t.Fatalf("should not stop before reaching unchangedReadOnlyChurnLimit (step %d)", i+1)
		}
	}
	loop.noticeUnchangedResult(context.Background(), "recall_memory", "same-body")
	if !loop.shouldTerminateReadOnlyExploration(sess, tc) {
		t.Fatal("expected shouldTerminateReadOnlyExploration to stop repeated unchanged recall_memory calls on non-direct turn")
	}

	// A fresh result resets the streak.
	loop.noticeUnchangedResult(context.Background(), "recall_memory", "brand-new-body")
	if loop.shouldTerminateReadOnlyExploration(sess, tc) {
		t.Fatal("expected fresh tool result to reset unchangedReadOnlyStreak")
	}
}

func TestLoop_InstructionReminderLayersAsTrailingOverlayNotHistory(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetSystemPrompt("base system prompt")
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Context: cb})
	sess := NewSession("sess-reminder", "agent-1", "TestBot")
	sess.AddUserMessage("long task")
	beforeLen := len(sess.Messages())

	loop.turnCount = 8
	req := loop.buildThinkRequest(context.Background(), sess)
	if len(sess.Messages()) != beforeLen {
		t.Fatalf("session.Messages() grew from %d to %d; instruction reminder must not mutate session history", beforeLen, len(sess.Messages()))
	}
	if len(req.Messages) == 0 || !strings.Contains(req.Messages[len(req.Messages)-1].Content, "[Instruction reminder:") {
		t.Fatalf("expected instruction reminder at trailing overlay, got last message: %+v", req.Messages[len(req.Messages)-1])
	}
}
