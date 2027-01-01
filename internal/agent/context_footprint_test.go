package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestContextBuilder_TagsFinalRequestFootprintCategories(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.BudgetConfig = nil
	cfg.MaxTokens = 256
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("system prompt")
	cb.SetMemory("active memory block")
	cb.SetMemoryIndex("memory index block")
	cb.SetTools([]llm.ToolDef{{
		Type:     "function",
		Function: llm.ToolFuncDef{Name: "search_memories", Description: "Search memories"},
	}})
	cb.AppendSystemNote("runtime note")

	sess := NewSession("s1", "agent", "test")
	sess.AddUserMessage("first request")
	sess.AddAssistantMessage("first response", nil)
	sess.AddUserMessage("current request")
	sess.SetTurnExecutionNote("User follow-up is a pending-action continuation.")

	req := cb.BuildRequest(sess)
	fp := llm.RequestContextFootprint(req)

	for _, key := range []string{
		llm.ContextKindSystem,
		llm.ContextKindMemory,
		llm.ContextKindMemoryIndex,
		llm.ContextKindAmbient,
		llm.ContextKindHistory,
		llm.ContextKindCurrentUser,
		llm.ContextKindExecutionOverlay,
		llm.ContextKindTools,
	} {
		if fp.Categories[key] <= 0 {
			t.Fatalf("footprint category %q = %d, want > 0; categories=%v", key, fp.Categories[key], fp.Categories)
		}
	}
	if req.ContextBudget != 256 {
		t.Fatalf("ContextBudget = %d, want 256", req.ContextBudget)
	}
	if req.OccupancyLedger == nil {
		t.Fatal("expected OccupancyLedger attached to assembled request")
	}
	if req.OccupancyLedger.Footprint.TokenBudget != 256 {
		t.Fatalf("OccupancyLedger TokenBudget = %d, want 256", req.OccupancyLedger.Footprint.TokenBudget)
	}
}

func TestContextBuilder_BackstopCompressionRecordsLedgerEntry(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.BudgetConfig = nil
	cfg.MaxTokens = 2048
	cfg.PromptCompression = true
	cfg.CompressionTargetRatio = 0.5
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("system prompt")

	sess := NewSession("s-ledger", "agent", "test")
	sess.AddUserMessage("first request")
	// Long assistant message that exceeds minCompressibleContentLen and compresses.
	sess.AddAssistantMessage(strings.Repeat("The service processed the scheduled batch and verified all checksums cleanly. ", 18), nil)
	sess.AddUserMessage("current request")

	req := cb.BuildRequest(sess)
	if req.OccupancyLedger == nil {
		t.Fatal("expected OccupancyLedger attached to request")
	}
	if len(req.OccupancyLedger.Entries) != 1 {
		t.Fatalf("ledger entries = %d, want 1 (%+v)", len(req.OccupancyLedger.Entries), req.OccupancyLedger.Entries)
	}
	entry := req.OccupancyLedger.Entries[0]
	if entry.ParticipantID != "prompt_compression_backstop" || entry.Stage != llm.OccupancyStageBackstop {
		t.Fatalf("unexpected ledger entry: %+v", entry)
	}
	if entry.TokensBefore <= entry.TokensAfter || entry.Reclaimed != entry.TokensBefore-entry.TokensAfter {
		t.Fatalf("expected reclaimed tokens from compression, got %+v", entry)
	}
}
