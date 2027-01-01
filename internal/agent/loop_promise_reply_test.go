package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestLoop_PromiseOnlyReplyTriggersOneContinuationWithWriteTool(t *testing.T) {
	llmc := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "m",
				Provider:     "p",
				FinishReason: "stop",
				Content:      "The file ./disk_check.sh doesn't exist yet, so I'll create it with the check logic (default threshold 90%, log alerts under /var/log/disk_check.log).",
			},
			{
				Model:        "m",
				Provider:     "p",
				FinishReason: "stop",
				Content:      "I cannot write ./disk_check.sh right now because of a test constraint.",
			},
		},
	}
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "glob_files")
	registerLoopTestTool(t, reg, "write_file")

	cfg := DefaultLoopConfig()
	cfg.MaxTurns = 6
	loop := NewLoop(cfg, LoopDeps{
		LLM:     llmc,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-promise-c3", "agent-1", "TestBot")
	sess.AddUserMessage("Write a shell script to ./disk_check.sh that checks disk usage and alerts if any partition is over 90%.")
	// Start with only glob_files selected to prove write_file is added onto the continuation surface.
	sess.SetSelectedToolDefs([]llm.ToolDef{reg.DefFor("glob_files")})

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("loop.Run error: %v", err)
	}
	if len(llmc.requests) != 2 {
		t.Fatalf("expected 2 model calls (initial promise + 1 continuation), got %d", len(llmc.requests))
	}
	hasWriteTool := false
	for _, def := range llmc.requests[1].Tools {
		if def.Function.Name == "write_file" {
			hasWriteTool = true
			break
		}
	}
	if !hasWriteTool {
		t.Fatalf("expected write_file on continuation surface, got tools=%v", llmc.requests[1].Tools)
	}
	if !requestCarries(llmc.requests[1], "You said you would create ./disk_check.sh") {
		t.Fatalf("expected continuation instruction naming ./disk_check.sh")
	}

	var foundEvent bool
	for _, ev := range obs.events {
		if ev.eventType == "promise_only_reply_continued" {
			foundEvent = true
			if got, _ := ev.details["missing_action"].(string); !strings.Contains(got, "./disk_check.sh") {
				t.Errorf("missing_action = %q, want ./disk_check.sh", got)
			}
		}
	}
	if !foundEvent {
		t.Fatalf("expected promise_only_reply_continued event, got %+v", obs.events)
	}
}

func TestLoop_CompletedWriteReplyEndsTurnWithoutContinuation(t *testing.T) {
	llmc := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "m",
				Provider:     "p",
				FinishReason: "stop",
				Content:      "Created ./disk_check.sh",
			},
		},
	}
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "write_file")
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     llmc,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-promise-neg", "agent-1", "TestBot")
	sess.AddUserMessage("Write a shell script to ./disk_check.sh that checks disk usage and alerts if any partition is over 90%.")
	got, err := loop.Run(context.Background(), sess)
	if err != nil {
		t.Fatalf("loop.Run error: %v", err)
	}
	if len(llmc.requests) != 1 {
		t.Fatalf("negative control: completed write reply must not trigger continuation, got %d calls", len(llmc.requests))
	}
	if got != "Created ./disk_check.sh" {
		t.Fatalf("reply = %q, want Created ./disk_check.sh", got)
	}
}

func TestFinalizeContent_RejectsPromiseOnlyFinalReplyAndShipsBlocker(t *testing.T) {
	const promise = "I'll help you refactor the configuration parser. Let me first locate the relevant files in the workspace.\n[KIMG4755UOSIC7A2SGJ22SLVTUI]"
	l, llmc := finalReplyLoop(
		&llm.Response{Content: promise},
		&llm.Response{Content: promise}, // retry also returns a promise
	)
	l.terminate("loop terminated: exploratory read-only tool churn")

	s := NewSession("sess-promise-c4", "agent-1", "TestBot")
	s.AddUserMessage("Refactor the configuration parser to support hot-reload.")
	s.AddToolResult("call-1", "search_capabilities", "no_match", false)

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	got := l.finalizeContent(ctx, s)

	if len(llmc.requests) != 2 {
		t.Fatalf("expected 2 tools-off calls (initial + strict no-promise retry), got %d", len(llmc.requests))
	}
	if strings.Contains(got, "I'll help you refactor") {
		t.Fatalf("shipped answer must not be the promise text, got: %q", got)
	}
	if got == "" {
		t.Fatalf("expected plain blocker fallback instead of empty reply")
	}
	var finalEv *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "final_reply_requested" {
			finalEv = &obs.events[i]
			break
		}
	}
	if finalEv == nil {
		t.Fatalf("expected final_reply_requested event")
	}
	if usable, _ := finalEv.details["usable"].(bool); usable {
		t.Fatalf("expected usable=false on final_reply_requested, got %+v", finalEv.details)
	}
}

func TestAnswerIsReadable_RejectsEmptyCodeFence(t *testing.T) {
	for _, raw := range []string{"```json\n```", "```\n```", "```"} {
		if _, ok, _ := validateFinalReply(raw); ok {
			t.Errorf("validateFinalReply(%q) = ok, want false", raw)
		}
	}
}
