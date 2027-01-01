package agent

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

// KOP-399: on loyd the model called search_mail five times on Drafts with
// different queries and got the same "uid 1" result each time. Nothing told it
// that the repeats added nothing, so it kept going for 308 s. The loop-detect and
// replay guards key on the arguments, which changed, so neither fired. A repeated
// call that returns the same result as an earlier call of the same tool in the
// turn must carry a notice, so the model changes course. The first call must not.
func TestRecordToolSuccess_NoticesAnUnchangedResult(t *testing.T) {
	l := &Loop{successfulCalls: map[string]int{}}
	sess := &session.Session{}
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	const drafts = "Drafts: 1 message. uid 1, subject \"Quarterly update\"."

	call := func(id, tool, args, out string) string {
		tc := llm.ToolCall{ID: id, Function: llm.ToolCallFunc{Name: tool}}
		res := &agenttools.Result{Output: out, Source: "builtin", Outcome: agenttools.OutcomeSuccess}
		l.recordToolSuccess(ctx, sess, tc, tool, args, res, agenttools.ReplayFingerprint{}, 1)
		msgs := sess.Messages()
		return msgs[len(msgs)-1].Content
	}

	if got := call("c1", "search_mail", `{"folder":"Drafts"}`, drafts); strings.Contains(got, unchangedToolResultNotice) {
		t.Fatalf("the first call must not get the notice; got %q", got)
	}
	got := call("c2", "search_mail", `{"folder":"Drafts","query":"update"}`, drafts)
	if !strings.Contains(got, unchangedToolResultNotice) {
		t.Fatalf("a repeat with the same result must get the notice; got %q", got)
	}
	if !strings.HasPrefix(got, drafts) {
		t.Fatalf("the notice must not hide the result; got %q", got)
	}
	// Another tool that happens to return the same text is not a repeat.
	if got := call("c3", "read_mail", `{"uid":1}`, drafts); strings.Contains(got, unchangedToolResultNotice) {
		t.Fatalf("a different tool must not get the notice; got %q", got)
	}
	// A changed result is progress.
	if got := call("c4", "search_mail", `{"folder":"Sent"}`, "Sent: 0 messages."); strings.Contains(got, unchangedToolResultNotice) {
		t.Fatalf("a different result must not get the notice; got %q", got)
	}

	// Rule 13: the notice is recorded, so an RCA can see the model was told.
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_result_unchanged" {
			found = true
			if ev.details["tool_name"] != "search_mail" {
				t.Fatalf("event must name the tool; got %v", ev.details)
			}
		}
	}
	if !found {
		t.Fatal("an unchanged-result notice must record a tool_result_unchanged event")
	}
}

// #210: When one read-only tool hits unchangedReadOnlyChurnLimit, the churn guard must
// still block THAT tool, but must NOT block a different read-only tool that has never run.
func TestShouldTerminateReadOnlyExploration_AllowsNeverRunReadOnlyToolAfterAnotherToolChurned(t *testing.T) {
	l := &Loop{successfulCalls: map[string]int{}}
	sess := NewSession("sess-churn-210", "agent-1", "TestBot")
	ctx := context.Background()
	const sameOutput = "Drafts: 1 message."

	for i := 0; i <= unchangedReadOnlyChurnLimit; i++ {
		l.noticeUnchangedResult(ctx, "search_mail", sameOutput)
	}

	churningCall := llm.ToolCall{ID: "c-repeat", Function: llm.ToolCallFunc{Name: "search_mail", Arguments: `{"query":"x"}`}}
	if !l.shouldTerminateReadOnlyExploration(sess, churningCall) {
		t.Fatal("expected churning tool search_mail to be blocked after hitting unchangedReadOnlyChurnLimit")
	}

	neverRunCall := llm.ToolCall{ID: "c-new", Function: llm.ToolCallFunc{Name: "read_mail", Arguments: `{"uid":1}`}}
	if l.shouldTerminateReadOnlyExploration(sess, neverRunCall) {
		t.Fatal("never-run read-only tool read_mail must NOT be blocked because a different tool churned")
	}
}

func TestLoop_UnchangedGlobAllowsNewPatternAndRecordsGuardDetails(t *testing.T) {
	// Directly exercise the loop state: 1 initial + 3 unchanged repeats for pattern "*.go",
	// then a new pattern "*.md" must be allowed to run, while repeating "*.go" again triggers
	// stopReadOnlyExploration with guard="unchanged_result", tool_name, counter, and limit.
	l := &Loop{
		config:          DefaultLoopConfig(),
		successfulCalls: map[string]int{},
	}
	sess := NewSession("sess-glob-243", "agent-1", "TestBot")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	sameArgs := `{"pattern":"*.go"}`
	for i := 0; i <= unchangedReadOnlyChurnLimit; i++ {
		tc := llm.ToolCall{ID: "c-go", Function: llm.ToolCallFunc{Name: "glob_files", Arguments: sameArgs}}
		res := &agenttools.Result{Output: "main.go", Source: "builtin", Outcome: agenttools.OutcomeSuccess}
		l.recordToolSuccess(ctx, sess, tc, "glob_files", sameArgs, res, agenttools.ReplayFingerprint{}, 1)
	}

	// New pattern not seen before in this turn MUST be allowed to run once.
	newPatternCall := llm.ToolCall{ID: "c-md", Function: llm.ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"*.md"}`}}
	if trig := l.readOnlyExplorationTrigger(sess, newPatternCall); trig.fired {
		t.Fatalf("new pattern call must NOT be blocked by prior pattern's unchanged-result streak: %+v", trig)
	}

	// Repeated pattern MUST trigger unchanged_result and record guard, tool_name, counter, limit.
	repeatCall := llm.ToolCall{ID: "c-go-again", Function: llm.ToolCallFunc{Name: "glob_files", Arguments: sameArgs}}
	trig := l.readOnlyExplorationTrigger(sess, repeatCall)
	if !trig.fired {
		t.Fatal("expected repeated unchanged pattern call to trigger churn guard")
	}
	l.stopReadOnlyExploration(ctx, sess, []llm.ToolCall{repeatCall}, trig)

	found := false
	for _, ev := range obs.events {
		if ev.eventType == "read_only_exploration_stopped" {
			found = true
			if ev.details["guard"] != "unchanged_result" {
				t.Fatalf("guard = %v, want unchanged_result", ev.details["guard"])
			}
			if ev.details["tool_name"] != "glob_files" {
				t.Fatalf("tool_name = %v, want glob_files", ev.details["tool_name"])
			}
			if ev.details["counter"] != unchangedReadOnlyChurnLimit {
				t.Fatalf("counter = %v, want %d", ev.details["counter"], unchangedReadOnlyChurnLimit)
			}
			if ev.details["limit"] != unchangedReadOnlyChurnLimit {
				t.Fatalf("limit = %v, want %d", ev.details["limit"], unchangedReadOnlyChurnLimit)
			}
		}
	}
	if !found {
		t.Fatal("expected read_only_exploration_stopped event")
	}
}

func (l *Loop) shouldTerminateReadOnlyExploration(session *Session, tc llm.ToolCall) bool {
	return l.readOnlyExplorationTrigger(session, tc).fired
}
