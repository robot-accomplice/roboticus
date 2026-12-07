package agent

import (
	"context"
	"testing"

	"kopos/internal/llm"
)

// KOP-398: the local llama.cpp server re-reads the whole prompt when a model call in a turn does
// not extend the previous call's prompt. On loyd that cost 40-72 s per call, and the cause could
// only be found by diffing stored request bytes by hand. Every call after the first must record
// whether it extended the previous one, and where it first differed when it did not, so the next
// cache miss is named from recorded state.
func TestRecordPromptPrefix_NamesTheFirstRewrittenMessage(t *testing.T) {
	l := &Loop{}
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	msg := func(kind, role, content string) llm.Message {
		return llm.Message{ContextKind: kind, Role: role, Content: content}
	}
	head := []llm.Message{msg("system", "system", "prompt"), msg("memory_index", "system", "idx v1"), msg("history", "user", "hi")}

	l.recordPromptPrefix(ctx, &llm.Request{Messages: head})
	if len(obs.snapshot()) != 0 {
		t.Fatalf("the first call has nothing to extend and must not record; got %v", obs.snapshot())
	}

	// An append-only call is recorded as such: a null result must be distinguishable from no check.
	appended := append(append([]llm.Message(nil), head...), msg("history", "assistant", "ok"))
	l.recordPromptPrefix(ctx, &llm.Request{Messages: appended})
	ev := obs.snapshot()
	if len(ev) != 1 || ev[0].eventType != "prompt_prefix_checked" || ev[0].details["append_only"] != true {
		t.Fatalf("an appended call must record append_only=true; got %v", ev)
	}

	// A rewrite of message 1 is named by index and kind.
	rewritten := append([]llm.Message(nil), appended...)
	rewritten[1] = msg("memory_index", "system", "idx v2")
	l.recordPromptPrefix(ctx, &llm.Request{Messages: rewritten})
	ev = obs.snapshot()
	last := ev[len(ev)-1]
	if last.details["append_only"] != false || last.details["diverged_at"] != 1 || last.details["diverged_kind"] != "memory_index" {
		t.Fatalf("a rewrite must name message 1 (memory_index); got %v", last.details)
	}
	// And by what changed. Kind alone left the 35B bars turn (2026-12-06, 781e17c7) with three
	// "reflection" rewrites and no record of which overlay note moved: several notes share a kind.
	if last.details["diverged_previous_head"] != "idx v1" || last.details["diverged_head"] != "idx v2" {
		t.Fatalf("a rewrite must record the head of the old and new message; got %v", last.details)
	}
	if last.status != "warn" {
		t.Fatalf("a rewrite costs a full re-read and must warn; got %q", last.status)
	}
}
