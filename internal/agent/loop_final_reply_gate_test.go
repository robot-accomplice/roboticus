package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestReflectAndFinalizeContent_RejectBadRepliesAndRetry(t *testing.T) {
	repeatedNotes := "AUTHORITATIVE OBSERVED RESULTS\n" +
		strings.Repeat("- SQLite is embedded while Postgres is client-server.\n", 25)

	cases := []struct {
		name        string
		reflectText string
	}{
		{
			name:        "promise-only reply from reflect",
			reflectText: "I'll create a scheduled task for disk checks. Let me start by loading the cron tool to create the schedule.",
		},
		{
			name:        "repeated internal evidence notes from reflect",
			reflectText: repeatedNotes,
		},
		{
			name:        "invented tool_result from reflect",
			reflectText: "Let me inspect the tables.\n<tool_result name=\"query_table\">file1\nfile2</tool_result>",
		},
		{
			name:        "thinking-budget message from reflect",
			reflectText: llm.ThinkingBudgetMessage,
		},
		{
			name:        "bare bracketed tool call from reflect",
			reflectText: "[query_table]",
		},
		{
			name:        "raw tool_call XML from reflect",
			reflectText: `<tool_call>{"name":"query_table","arguments":{}}</tool_call>`,
		},
		{
			name:        "raw JSON tool_call from reflect",
			reflectText: `{"tool_call": {"name": "query_table", "arguments": {}}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			completer := &requestCapturingCompleter{
				responses: []*llm.Response{
					{Content: tc.reflectText},
					{Content: tc.reflectText},
					{Content: tc.reflectText},
				},
			}
			loop := NewLoop(DefaultLoopConfig(), LoopDeps{
				LLM:     completer,
				Context: NewContextBuilder(DefaultContextConfig()),
			})
			sess := NewSession("sess-reflect-gate", "agent-1", "TestBot")
			sess.AddUserMessage("Complete the requested task.")

			action, err := loop.reflect(context.Background(), sess)
			if err != nil {
				t.Fatalf("reflect error: %v", err)
			}
			if action != ActionFinish {
				t.Fatalf("reflect action = %v, want ActionFinish", action)
			}
			if committed := sess.AssistantContentForCurrentTurn(); committed != "" {
				t.Fatalf("reflect must not commit rejected draft %q", committed)
			}

			got := loop.finalizeContent(context.Background(), sess)
			if got == tc.reflectText {
				t.Fatalf("finalizeContent delivered rejected draft verbatim: %q", got)
			}
			if !strings.Contains(strings.ToLower(got), "could not complete") {
				t.Fatalf("expected honest blocker fallback after failed retry, got %q", got)
			}
		})
	}
}

func TestReflectAndFinalizeContent_DeliverLegitimateAnswers(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{
			name: "answer containing shell script",
			text: "Created `./disk_check.sh`:\n\n```bash\n#!/usr/bin/env bash\ndf -h\n```",
		},
		{
			name: "answer explaining tool-call format",
			text: "A tool call can be represented as `{\"tool_call\": {\"name\": \"read_file\", \"arguments\": {\"path\": \"README.md\"}}}` or `<tool_call>...</tool_call>` when explaining the schema.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			completer := &requestCapturingCompleter{
				responses: []*llm.Response{{Content: tc.text}},
			}
			loop := NewLoop(DefaultLoopConfig(), LoopDeps{
				LLM:     completer,
				Context: NewContextBuilder(DefaultContextConfig()),
			})
			sess := NewSession("sess-reflect-ok", "agent-1", "TestBot")
			sess.AddUserMessage("Answer the question.")

			if _, err := loop.reflect(context.Background(), sess); err != nil {
				t.Fatalf("reflect error: %v", err)
			}
			got := loop.finalizeContent(context.Background(), sess)
			if got != tc.text {
				t.Fatalf("got %q, want %q", got, tc.text)
			}
		})
	}
}
