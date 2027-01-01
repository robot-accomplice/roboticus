package agent

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

type captureRecorder struct{ recs []ToolExecutionRecord }

func (c *captureRecorder) RecordToolExecution(_ context.Context, rec ToolExecutionRecord) error {
	c.recs = append(c.recs, rec)
	return nil
}

// KOP-177: a news page cost 131k tokens of context. The success path stored the tool's full output in
// the session; only the error path was bounded. A SUCCESSFUL result must reach the model bounded to a
// share of the model's window, while the execution record keeps the raw output for audit.
func TestRecordToolSuccess_BoundsALargeResultToTheWindowShare(t *testing.T) {
	const window = 16384
	rec := &captureRecorder{}
	l := &Loop{
		successfulCalls: map[string]int{},
		recorder:        rec,
		context:         NewContextBuilder(ContextConfig{ModelContextWindow: window, CharsPerToken: 4}),
	}
	sess := &session.Session{}
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	raw := "Source URL: https://news.example/\n\n" + strings.Repeat("Headline words and more words. ", 20000)

	tc := llm.ToolCall{ID: "c1", Function: llm.ToolCallFunc{Name: "http_fetch"}}
	res := &agenttools.Result{Output: raw, Source: "builtin", Outcome: agenttools.OutcomeSuccess}
	l.recordToolSuccess(ctx, sess, tc, "http_fetch", `{}`, res, agenttools.ReplayFingerprint{}, 1)

	msgs := sess.Messages()
	got := msgs[len(msgs)-1].Content
	share := window / 8
	if tokens := llm.EstimateTokens(got); tokens > share+share/10 {
		t.Fatalf("the model saw %d tokens; one result may take %d tokens (1/8 of a %d window)", tokens, share, window)
	}
	if !strings.HasPrefix(got, "Source URL: https://news.example/") {
		t.Fatalf("the grounding head must survive; got %q", got[:40])
	}
	if len(rec.recs) != 1 || rec.recs[0].Output != raw {
		t.Fatal("the execution record must keep the raw output")
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_result_bounded" {
			found = true
			if ev.details["budget_tokens"] != share {
				t.Fatalf("the event must record the resolved budget %d; got %v", share, ev.details["budget_tokens"])
			}
		}
	}
	if !found {
		t.Fatal("bounding a success result must record tool_result_bounded")
	}
}

// A result inside the budget is untouched, and a negative setting disables bounding.
func TestRecordToolSuccess_LeavesSmallResultsAndHonoursDisable(t *testing.T) {
	big := strings.Repeat("word ", 20000)
	for name, tc := range map[string]struct {
		cfgTokens int
		out       string
		wantSame  bool
	}{
		"small result passes":   {0, "ok: 3 rows", true},
		"disabled passes big":   {-1, big, true},
		"explicit budget bound": {50, big, false},
	} {
		l := &Loop{successfulCalls: map[string]int{}, config: LoopConfig{ToolResultContextTokens: tc.cfgTokens}}
		sess := &session.Session{}
		call := llm.ToolCall{ID: "c", Function: llm.ToolCallFunc{Name: "x"}}
		l.recordToolSuccess(context.Background(), sess, call, "x", `{}`,
			&agenttools.Result{Output: tc.out, Outcome: agenttools.OutcomeSuccess}, agenttools.ReplayFingerprint{}, 1)
		msgs := sess.Messages()
		if same := msgs[len(msgs)-1].Content == tc.out; same != tc.wantSame {
			t.Errorf("%s: unchanged=%v, want %v", name, same, tc.wantSame)
		}
	}
}
