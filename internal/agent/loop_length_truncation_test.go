package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// #361: When a write_file tool call is cut off by finish_reason=length after emitting
// a complete path and partial content, preserve the partial content on disk and tell
// the model to resume with write_file(append: true) instead of discarding all work.
func TestLoop_TruncatedWriteFilePreservesPartialContentAndContinuesWithAppend(t *testing.T) {
	ws := t.TempDir()
	reg := NewToolRegistry()
	reg.Register(&agenttools.WriteFileTool{})

	cutArgs := `{"path": "docs/design.md", "content": "# Design Doc\n\n## Section 1\nFirst paragraph completed.\n## Section 2\nIn-progress line`
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "qwen3.6",
				Provider:     "bundled-llama.cpp",
				FinishReason: llm.FinishReasonLength,
				Usage:        llm.Usage{InputTokens: 8496, OutputTokens: 6144},
				ToolCalls: []llm.ToolCall{{
					ID:   "call-cut-write",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "write_file",
						Arguments: cutArgs,
					},
				}},
			},
			{
				Model:        "qwen3.6",
				Provider:     "bundled-llama.cpp",
				FinishReason: llm.FinishReasonToolCalls,
				ToolCalls: []llm.ToolCall{{
					ID:   "call-append",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "write_file",
						Arguments: `{"path":"docs/design.md","append":true,"content":" finished cleanly.\n"}`,
					},
				}},
			},
			{
				Model:        "qwen3.6",
				Provider:     "bundled-llama.cpp",
				Content:      "Wrote docs/design.md across two parts.",
				FinishReason: llm.FinishReasonStop,
			},
		},
	}

	cfg := DefaultLoopConfig()
	cfg.TurnBackupRoot = t.TempDir()
	loop := NewLoop(cfg, LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-partial-write", "agent-1", "TestBot")
	session.Workspace = ws
	session.AddUserMessage("Write docs/design.md")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	reply, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(reply, "docs/design.md") {
		t.Fatalf("unexpected final reply: %q", reply)
	}

	gotBytes, err := os.ReadFile(filepath.Join(ws, "docs", "design.md"))
	if err != nil {
		t.Fatalf("expected docs/design.md to exist: %v", err)
	}
	want := "# Design Doc\n\n## Section 1\nFirst paragraph completed.\n## Section 2\nIn-progress line finished cleanly.\n"
	if string(gotBytes) != want {
		t.Fatalf("file content = %q, want %q", string(gotBytes), want)
	}

	if len(mock.requests) < 2 {
		t.Fatalf("expected at least 2 requests, got %d", len(mock.requests))
	}
	var sawAppendGuidance bool
	for _, m := range mock.requests[1].Messages {
		if strings.Contains(m.Content, "docs/design.md") &&
			strings.Contains(m.Content, `"append": true`) &&
			strings.Contains(m.Content, "In-progress line") {
			sawAppendGuidance = true
			break
		}
	}
	if !sawAppendGuidance {
		t.Fatalf("second request must tell the model to continue docs/design.md with append: true; messages=%+v", mock.requests[1].Messages)
	}
}

func TestExtractPartialWriteFileArgs_RefusesIncompletePathAndHandlesEscapes(t *testing.T) {
	if _, ok := extractPartialWriteFileArgs(`{"path": "docs/desig`); ok {
		t.Fatal("must refuse truncated path")
	}
	if _, ok := extractPartialWriteFileArgs(`{"content": "hello world`); ok {
		t.Fatal("must refuse missing path")
	}
	got, ok := extractPartialWriteFileArgs(`{"path": "notes.md", "content": "line 1\nline 2\"quoted\"\\`)
	if !ok {
		t.Fatal("expected valid partial extraction")
	}
	if got.Path != "notes.md" {
		t.Fatalf("path = %q, want notes.md", got.Path)
	}
	if got.Content != "line 1\nline 2\"quoted\"\\" {
		t.Fatalf("content = %q, want decoded prefix", got.Content)
	}
	// Trailing incomplete escape sequence (\u00) must be dropped cleanly.
	got2, ok := extractPartialWriteFileArgs(`{"path": "notes.md", "content": "ok\u00`)
	if !ok || got2.Content != "ok" {
		t.Fatalf("incomplete \\u escape: got=%+v ok=%v, want content=\"ok\"", got2, ok)
	}
}
