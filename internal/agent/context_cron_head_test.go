package agent

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// WHY. Recorded on a live instance (2026-12-08, a mailbox-monitor cron run): the cron ceiling was
// the operator's L0 of 8,000 tokens, but the turn's fixed head alone was 10,436 tokens (system
// prompt 3,778, tool schemas 6,658, all frozen and so never evicted). The budget left for the turn
// was -2,454 tokens. Every call truncated the newest tool result (a 2,304-token mail search),
// elided the one before it and rewrote the elision note, so no call extended the previous request
// and the prompt ledger rebuilt on all 30 calls. The ceiling exists to stop a tool-only turn from
// filling whatever window it is given; it can only do that for what the turn adds, because the
// head is the same on every call and cannot shrink.

// buildRecordedCronShape returns a builder and session with the recorded head sizes and ceiling.
func buildRecordedCronShape(t *testing.T) (*ContextBuilder, *Session) {
	t.Helper()
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 32768
	cfg.BudgetConfig = &core.ContextBudgetConfig{L0: 8000, L1: 8000, L2: 16000, L3: 32000, SlowRouteBudget: 24576}
	cb := NewContextBuilder(cfg)
	cpt := cb.charsPerToken()
	cb.SetSystemPrompt(strings.Repeat("r", 3778*cpt))

	var defs []llm.ToolDef
	var names []string
	for i := range 15 {
		name := fmt.Sprintf("tool_%02d", i)
		defs = append(defs, llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{
			Name:        name,
			Description: strings.Repeat("d", 6658*cpt/15-20),
			Parameters:  []byte(`{"type":"object","properties":{}}`),
		}})
		names = append(names, name)
	}
	cb.SetTools(defs)
	cb.SetFrozenToolNames(names)

	sess := freshLedgerSession(t, "cron-head-1")
	sess.SetSlowLocalRoute(true)
	sess.SetContextBudgetCap(8000)
	sess.AddUserMessage(`{"task":"Search the default mail inbox for new emails from the payroll sender."}`)
	return cb, sess
}

func TestBuildRequest_CronCeilingBoundsWhatTheTurnAddsNotItsHead(t *testing.T) {
	cb, sess := buildRecordedCronShape(t)
	results := []string{
		"SEARCH " + strings.Repeat("uid subject date; ", 2304*cb.charsPerToken()/18), // the recorded 2,304-token search
		"BASELINE " + strings.Repeat("stored ", 120),
		"STATE " + strings.Repeat("ok ", 150),
	}

	prev := cb.BuildRequest(sess)
	for i, res := range results {
		id := fmt.Sprintf("call-%d", i)
		sess.AddAssistantMessage("", []llm.ToolCall{{ID: id, Function: llm.ToolCallFunc{Name: "tool_00", Arguments: "{}"}}})
		sess.AddToolResult(id, "tool_00", res, false)

		next := cb.BuildRequest(sess)
		// The turn must see what its tools returned: a truncated mail search is a turn that
		// reasons about mail it was never shown.
		if !messagesContain(next.Messages, res) {
			t.Fatalf("call %d: the newest tool result did not reach the model whole", i+1)
		}
		// And each call must extend the one before, or the server re-reads the turn every call.
		assertExtends(t, prev, next)
		prev = next
	}
}

// The ceiling still binds: a cron turn that keeps adding tool results stays within its head plus
// the operator's number, which is what the ceiling was added for (4fca8f03).
func TestBuildRequest_CronCeilingStillBoundsTheTurn(t *testing.T) {
	cb, sess := buildRecordedCronShape(t)
	st := cb.injectPreamble(sess, nil)
	head := cb.fixedHeadTokens()
	if st.budget > head+8000 {
		t.Fatalf("budget %d exceeds the head %d plus the 8000-token ceiling", st.budget, head)
	}
	if st.budget < head+8000 {
		t.Fatalf("budget %d leaves the turn less than its 8000-token ceiling beyond the head %d", st.budget, head)
	}
}
