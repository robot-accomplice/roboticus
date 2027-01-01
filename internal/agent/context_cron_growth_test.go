package agent

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// A cron turn is the shape that made the input budget unenforceable: one task prompt and then
// nothing BUT current-turn tool calls, with no conversation history to trim. Every chunk after the
// task therefore qualified as "newer current-turn evidence", which was exempt from the budget, so
// the request grew with each accumulated tool result until the provider rejected it outright
// (recorded on the 2026-08-11 behavior soak: 20268 tokens against a 16384-token window, while
// context_budget_resolved reported 12288 on all four attempts).
//
// The rule these tests hold: a cron turn must stay inside its budget, and it must still be able to
// tell what it was asked to do, what it has already done, how each step came out, and what the most
// recent step returned. Bounding by dropping those facts trades an over-long request for a turn
// that repeats side-effecting work.
const cronTask = "Post the quiet-ticker summary to the ops channel."

// buildCronTurn assembles a cron-shaped turn of n tool steps and returns the request and its
// assembled token cost.
func buildCronTurn(t *testing.T, steps int) (*llm.Request, *ContextBuilder, int) {
	t.Helper()
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt(strings.Repeat("system ", 400))

	sess := NewSession("cron-1", "agent-id", "Test")
	sess.AddUserMessage(cronTask)
	for i := range steps {
		callID := fmt.Sprintf("call-%d", i)
		sess.AddAssistantMessage(fmt.Sprintf("Step %d: checking the ticker.", i), []llm.ToolCall{{
			ID:       callID,
			Function: llm.ToolCallFunc{Name: "http_fetch", Arguments: `{"url":"https://example.test/ticker"}`},
		}})
		sess.AddToolResult(callID, "http_fetch", strings.Repeat("payload ", 800), false)
	}

	req := cb.BuildRequest(sess)
	total := 0
	for _, m := range req.Messages {
		total += cb.estimateTokens(m.Content)
	}
	return req, cb, total
}

func TestBuildRequest_CronShapedTurnStaysWithinBudget(t *testing.T) {
	req, _, total := buildCronTurn(t, 20)

	// The bound that matters is the model's real window: exceeding it is not a degraded request,
	// it is a rejected one (HTTP 400 exceed_context_size_error, 16 times on the recorded soak).
	const window = 16384
	if total > window {
		t.Fatalf("cron turn assembled %d tokens for a %d-token model window", total, window)
	}

	// The property the operator asked for in one line: a cron job must not grow context. Tripling
	// the number of steps must not meaningfully change the size of the request — the steps are
	// recorded, not accumulated verbatim. Before the bound, cost scaled linearly with step count.
	//
	// The allowance is one step's verbatim payload, not a share of the total. Degradation recuts to
	// a low-water mark in whole chunks (planEvidenceFloor), so the request sits anywhere in a band
	// one chunk wide; growth beyond that band is what step-count scaling looks like.
	_, cb, totalTripled := buildCronTurn(t, 60)
	oneStep := cb.estimateTokens(strings.Repeat("payload ", 800))
	if growth := totalTripled - total; growth > oneStep {
		t.Fatalf("context grew %d tokens (%d -> %d) when steps went 20 -> 60: a cron turn's context must not scale with its step count",
			growth, total, totalTripled)
	}
	if totalTripled > window {
		t.Fatalf("60-step cron turn assembled %d tokens for a %d-token model window", totalTripled, window)
	}

	// 1. What it was asked to do.
	if !messagesContain(req.Messages, cronTask) {
		t.Error("the cron task prompt was dropped; the turn no longer knows what it is meant to do")
	}
	// 2. What the most recent step returned, in full — the turn reasons from it next, and eliding
	//    it is indistinguishable from a tool that returned nothing.
	if !messagesContain(req.Messages, strings.Repeat("payload ", 10)) {
		t.Error("no verbatim tool payload survived; the newest evidence must be kept whole")
	}
	// 3. That the earlier steps RAN, and how they came out. A step whose record vanishes reads as
	//    a step never taken, which invites the turn to repeat side-effecting work.
	if !messagesContain(req.Messages, "ran earlier in this turn") {
		t.Error("no step record survived: elided steps must leave a stub saying they ran and how they ended")
	}
	if !messagesContain(req.Messages, "Step 19") {
		t.Error("the most recent assistant reasoning was dropped")
	}
}

// The stub must distinguish a step that failed from one that succeeded: "did it work" is the fact
// a turn needs to decide whether to retry, and collapsing both into "output removed" makes a
// failed step look done.
func TestToolResultStub_CarriesOutcome(t *testing.T) {
	ok := toolResultStub("http_fetch", "call-7", "", false)
	failed := toolResultStub("http_fetch", "call-7", "denied", true)

	if !strings.Contains(ok, "completed successfully") {
		t.Errorf("successful step stub does not say so: %q", ok)
	}
	if !strings.Contains(failed, "FAILED") || !strings.Contains(failed, "denied") {
		t.Errorf("failed step stub loses the failure and its typed status: %q", failed)
	}
	if ok == failed {
		t.Fatal("a failed step and a successful one produce the same stub")
	}
}

// The soul-cap expansion raises the budget so a large system prompt does not starve everything
// else. It must never raise it past what the model can physically accept: above the window the
// extra budget does not buy history, it buys a rejected request.
func TestEffectiveBudget_SoulExpansionNeverExceedsModelWindow(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cfg.BudgetConfig = &core.ContextBudgetConfig{L0: 8000, L1: 8000, L2: 16000, L3: 32000}
	cfg.SoulMaxContextPct = 0.4
	cb := NewContextBuilder(cfg)
	// A soul big enough that needed = sysTokens/0.4 lands above the window but below L3.
	cb.SetSystemPrompt(strings.Repeat("soul ", 4000))

	st := cb.injectPreamble(NewSession("s", "a", "T"), nil)

	window := cfg.windowBudget()
	if st.budget > window {
		t.Fatalf("soul-cap expansion raised the budget to %d on a model that can hold %d input tokens", st.budget, window)
	}
}

// The budget follows the serving model's window so a large model is not starved by a fixed tier.
// A turn whose preset declares its tier a CEILING opts out of that: it must stay small even when
// the model could hold far more. Cron declares it; conversational presets deliberately do not, and
// this pair is what keeps the two readings from collapsing back into one.
func TestContextBudgetCap_CeilingBindsOnlyWhenTheTurnDeclaresIt(t *testing.T) {
	newBuilder := func() (*ContextBuilder, ContextConfig) {
		cfg := DefaultContextConfig()
		cfg.ModelContextWindow = 131072 // a large model: window-derived budget is ~98k
		cfg.BudgetConfig = &core.ContextBudgetConfig{L0: 8000, L1: 8000, L2: 16000, L3: 32000}
		return NewContextBuilder(cfg), cfg
	}

	// Uncapped: the budget tracks the model, which is the behaviour that keeps a 128k model from
	// being pinned to a tier and starving history, memory and evidence every turn.
	cb, cfg := newBuilder()
	uncapped := cb.injectPreamble(NewSession("s", "a", "T"), nil)
	if want := cfg.windowBudget(); uncapped.budget != want {
		t.Fatalf("without a declared ceiling the budget should follow the model window: got %d, want %d", uncapped.budget, want)
	}

	// Capped (what PresetCron stamps): the ceiling binds, and it is the operator's L0 number.
	cb, _ = newBuilder()
	sess := NewSession("s", "a", "T")
	sess.SetContextBudgetCap(8000)
	capped := cb.injectPreamble(sess, nil)
	if capped.budget != 8000 {
		t.Fatalf("a declared ceiling did not bind: budget %d, want 8000", capped.budget)
	}

	// A ceiling can only lower. A turn must never be able to talk its way into a budget larger
	// than the model can hold by declaring a big one.
	cb, cfg = newBuilder()
	sess = NewSession("s", "a", "T")
	sess.SetContextBudgetCap(500000)
	raised := cb.injectPreamble(sess, nil)
	if raised.budget > cfg.windowBudget() {
		t.Fatalf("a declared ceiling RAISED the budget to %d above the model's %d", raised.budget, cfg.windowBudget())
	}
}

func messagesContain(msgs []llm.Message, want string) bool {
	for _, m := range msgs {
		if strings.Contains(m.Content, want) {
			return true
		}
	}
	return false
}
