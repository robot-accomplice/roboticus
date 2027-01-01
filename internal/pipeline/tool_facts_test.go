package pipeline

import (
	"context"
	"encoding/json"
	"testing"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/posturn"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// --- End-to-end wiring ------------------------------------------------------

func TestGrowExecutiveState_RecordsReferencedToolFacts(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), store)
	ctx := context.Background()

	if err := mm.RecordPlan(ctx, "s-tool", "t1", "resolve refund question", agentmemory.PlanPayload{
		Subgoals: []string{"find the refund window"},
	}); err != nil {
		t.Fatal(err)
	}

	sess := session.New("s-tool", "a1", "Bot")
	sess.AddUserMessage("What is the refund window?")
	sess.SetTaskVerificationHints("question", "simple", "execute_directly", []string{"find the refund window"})
	sess.SetMemoryContext("[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.9] refund policy\n")

	// Tool call returns a semantic_memory recall; facts arrive via the
	// machine-only Result.Metadata envelope (de-tiered, flat-confidence).
	sess.AddAssistantMessage("let me check", []llm.ToolCall{{
		ID: "c1", Type: "function",
		Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: `{}`},
	}})
	sess.AddToolResultWithMetadata("c1", "recall_memory",
		"1. refund_window: 30 days (recall id: r1)",
		json.RawMessage(`{"memory_facts":[{"subject":"refund_window","value":"30 days","source":"semantic_memory"}]}`), false)

	finalAnswer := "The refund window is 30 days based on the refund_window policy entry."
	result := p.postTurn().GrowExecutiveState(ctx, sess, finalAnswer)
	if result.AssumptionsRecorded == 0 {
		t.Fatalf("expected at least one assumption recorded, got %+v", result)
	}

	// Verify the assumption actually carries the inherited confidence.
	state, err := mm.LoadExecutiveState(ctx, "s-tool", "t1")
	if err != nil {
		t.Fatal(err)
	}
	var found *agentmemory.ExecutiveEntry
	for i := range state.Assumptions {
		if src, _ := state.Assumptions[i].Payload["source"].(string); src == string(posturn.FactSourceMemoryRecall) {
			found = &state.Assumptions[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected a memory_recall-sourced assumption, got %+v", state.Assumptions)
	}
	conf, _ := found.Payload["confidence"].(float64)
	if conf != 0.75 {
		t.Fatalf("expected flat recall confidence 0.75 persisted, got %f", conf)
	}
}

func TestGrowExecutiveState_SkipsUnreferencedToolFacts(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), store)
	ctx := context.Background()

	if err := mm.RecordPlan(ctx, "s-skip", "t1", "unrelated plan", agentmemory.PlanPayload{
		Subgoals: []string{"do something unrelated"},
	}); err != nil {
		t.Fatal(err)
	}

	sess := session.New("s-skip", "a1", "Bot")
	sess.AddUserMessage("do something unrelated")
	sess.SetTaskVerificationHints("task", "simple", "execute_directly", []string{"do something unrelated"})
	sess.AddAssistantMessage("checking", []llm.ToolCall{{
		ID: "c1", Type: "function",
		Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: `{}`},
	}})
	sess.AddToolResultWithMetadata("c1", "recall_memory",
		"1. deployment_window: Tuesday mornings (recall id: d1)",
		json.RawMessage(`{"memory_facts":[{"subject":"deployment_window","value":"Tuesday mornings","source":"semantic_memory"}]}`), false)

	// Response does NOT reference the recalled fact — the reference gate
	// should drop it so it never lands as an assumption.
	finalAnswer := "I completed the unrelated action you requested."
	result := p.postTurn().GrowExecutiveState(ctx, sess, finalAnswer)

	state, _ := mm.LoadExecutiveState(ctx, "s-skip", "t1")
	for _, a := range state.Assumptions {
		if src, _ := a.Payload["source"].(string); src == string(posturn.FactSourceMemoryRecall) {
			t.Fatalf("expected unreferenced tool fact to be gated out, got %+v (result=%+v)", a, result)
		}
	}
}
