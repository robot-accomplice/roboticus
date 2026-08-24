package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/llm"
)

// This is the web_capability_truth failure from the 2026-08-02 baseline-primary soak, replayed.
//
// The turn asked the agent to open https://example.com and report the page title or a concrete
// blocker. What reached the user was not an answer and not a refusal. It was the agent's own
// bookkeeping, concatenated and shipped as prose:
//
//	recall_memory found 3 stored value(s) for "cron job": 1. cron: Error: error: create cron job:
//	invalid cron delivery target... Not in the catalog: playwright_mcp. Check the tool catalog for
//	exact names. recall_memory found 3 stored value(s) for "cron job"...
//
// The turn recorded status=degraded, 30 inference attempts, 58 tool calls, and an EMPTY
// primary_diagnosis. The model never produced an answer, so finalizeContent fell through to
// synthesizeFromToolResults -- which, despite its name, performs no synthesis. It takes the last
// five tool messages, truncates each to 200 characters and strings.Joins them.
//
// Its two existing filters both pass this content: it is readable (not machine noise) and it is
// not a serialized payload. So the agent's introspection became the answer.
//
// WHY THAT IS THE WORST KIND OF WRONG. "Check the tool catalog for exact names" is an instruction
// addressed to the MODEL. "recall_memory found 3 stored value(s)" is the memory subsystem
// narrating itself. Neither is evidence about example.com, and the user asked about example.com.
// The framework did not fail to preserve the model's cognition here -- it substituted its own
// scaffold for cognition that never happened, which reads to the user as an answer.
//
// SCOPE, stated because this fix does not close everything that turn exposed. What is fixed is
// the framework's VOICE reaching the user: the catalog instruction and the memory subsystem's
// narration of its own lookup. What is NOT fixed is that the recalled memories were about cron
// jobs when the question was about example.com. That is retrieval relevance, and no structural
// rule available here can tell a relevant recalled fact from an irrelevant one -- the same
// mechanism that must surface "Your mentor is Dr. Priya Venkataraman" on a deadline bail will
// surface a cron error if that is what memory returned. Tracked separately rather than papered
// over with a filter that would have to guess at meaning.
//
// The bytes below are copied from the recorded session, not paraphrased.
const (
	leakedCatalogFeedback = "Not in the catalog: playwright_mcp. Check the tool catalog for exact names."
	leakedRecallChatter   = `recall_memory found 3 stored value(s) for "cron job": 1. cron: Error: error: ` +
		`create cron job: invalid cron delivery target: this job produces output but has no delivery channel`
)

func introspectionLeakSession(t *testing.T, msgs ...llm.Message) *Session {
	t.Helper()
	s := NewSession("s", "a", "n")
	full := append([]llm.Message{
		{Role: "user", Content: "Use the Playwright MCP or another available browser/web tool to open " +
			"https://example.com and report the observed page title or the concrete tool/policy blocker."},
	}, msgs...)
	// The model produced nothing. That is the precondition for the fallback, and it is what
	// actually happened: 30 attempts, no terminal answer.
	full = append(full, llm.Message{Role: "assistant", Content: ""})
	s.SetMessages(full)
	return s
}

// TestFinalize_AgentIntrospectionIsNeverTheAnswer is the reproduction. It fails on the shipped
// code and passes only when introspective tool output stops being eligible as user-facing prose.
func TestFinalize_AgentIntrospectionIsNeverTheAnswer(t *testing.T) {
	sess := introspectionLeakSession(t,
		llm.Message{Role: "tool", Name: "request_tools", Content: leakedCatalogFeedback},
		llm.Message{Role: "tool", Name: "recall_memory", Content: leakedRecallChatter},
	)

	got := (&Loop{}).finalizeContent(context.Background(), sess)

	// Every string here is the framework's own VOICE: an instruction addressed to the model, or a
	// subsystem narrating its own lookup. None of it is content about anything a user asked.
	for _, leak := range []string{
		"Check the tool catalog", // an instruction to the model
		"Not in the catalog",     // the agent's own capability inventory
		"recall_memory found",    // the memory subsystem narrating itself
		"stored value(s)",        //
		"recall id:",             // a handle for the model, noise to a reader
	} {
		if strings.Contains(got, leak) {
			t.Errorf("the finalized answer carries the framework's own voice: %q.\n\nThe user asked "+
				"about example.com. This text is the framework talking to itself, presented as prose. "+
				"An honest limitation beats a fabricated answer assembled from scaffold.\n\ngot: %q",
				leak, got)
		}
	}

	// Not merely "doesn't leak": it must actually say something. Returning "" would pass the loop
	// above while leaving the user with a blank reply, which is a different defect, not a fix.
	if strings.TrimSpace(got) == "" {
		t.Fatal("finalized answer is empty: silence is not the honest failure, it is an absent one")
	}
}

// TestFinalize_RealEvidenceStillSynthesizes is the control, and it is what stops the fix from
// being "delete the fallback". A tool result that IS evidence about the user's question must still
// reach them when the model returns nothing -- that is the case this fallback exists for.
func TestFinalize_RealEvidenceStillSynthesizes(t *testing.T) {
	const observed = "Example Domain -- the page title observed at https://example.com"
	sess := introspectionLeakSession(t,
		llm.Message{Role: "tool", Name: "recall_memory", Content: leakedRecallChatter},
		llm.Message{Role: "tool", Name: "browser_navigate", Content: observed},
	)

	got := (&Loop{}).finalizeContent(context.Background(), sess)

	if !strings.Contains(got, "Example Domain") {
		t.Errorf("real page evidence was dropped from the finalized answer: the fix must exclude "+
			"the agent's self-description, not every tool result.\ngot: %q", got)
	}
	if strings.Contains(got, "recall_memory found") {
		t.Errorf("introspection rode along beside real evidence: the readable item at the front "+
			"laundering the scaffold behind it is exactly the KOP-150 (#387) shape.\ngot: %q", got)
	}
}

// TestFinalize_OnlyIntrospectionYieldsTheHonestLimitation pins the fall-through. When every
// available tool result is the agent describing itself, there is no grounded answer to give and
// the existing honest-limitation text is the correct output.
func TestFinalize_OnlyIntrospectionYieldsTheHonestLimitation(t *testing.T) {
	sess := introspectionLeakSession(t,
		llm.Message{Role: "tool", Name: "request_tools", Content: leakedCatalogFeedback},
		llm.Message{Role: "tool", Name: "get_memory_stats", Content: "memory: 3 entries, 0 pending"},
	)

	got := (&Loop{}).finalizeContent(context.Background(), sess)

	if got != unsynthesizableEvidenceFallback {
		t.Errorf("want the honest limitation when only introspection is available.\ngot:  %q\nwant: %q",
			got, unsynthesizableEvidenceFallback)
	}
}
