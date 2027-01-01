package agent

import (
	"testing"

	"roboticus/internal/llm"
)

func TestContextBuilder_ForceNoReasoningOverridesTaskIntent(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ForceNoReasoning = true
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("You are an assistant.")

	sess := freshLedgerSession(t, "force-no-reasoning")
	sess.SetTurnEnvelopePolicy("full", "all", "task")
	msgs := []llm.Message{{Role: "user", Content: "diagnose pending issue"}}

	req := cb.buildRequestFromMessages(sess, msgs, nil)
	if !req.NoReasoning {
		t.Fatalf("ForceNoReasoning=true must set llm.Request.NoReasoning=true even on full/task turns")
	}
}
