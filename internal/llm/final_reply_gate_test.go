package llm

import (
	"strings"
	"testing"
)

func TestSanitizeAndValidateFinalReply_RejectsNonAnswerDrafts(t *testing.T) {
	repeatedNotes := "AUTHORITATIVE OBSERVED RESULTS\n" +
		strings.Repeat("- Compared option A and option B tradeoffs in detail.\n", 25)
	inventedToolResult := "Let me check the database.\n<tool_result name=\"query_table\">row1\nrow2</tool_result>"

	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "DELEGATION:C3 promise-only reply",
			input: "I'll create a scheduled task to check disk space daily. Let me start by loading the cron tool to create the schedule.",
		},
		{
			name:  "CONVERSATION:C2 repeated internal evidence notes",
			input: repeatedNotes,
		},
		{
			name:  "TOOL_USE:C2 promise plus invented tool_result",
			input: inventedToolResult,
		},
		{
			name:  "EXECUTION:C4 thinking-budget message alone",
			input: ThinkingBudgetMessage,
		},
		{
			name:  "bare bracketed tool name",
			input: "[query_table]",
		},
		{
			name:  "raw tool_call XML tag",
			input: `<tool_call>{"name":"query_table","arguments":{"table":"users"}}</tool_call>`,
		},
		{
			name:  "raw JSON tool_call object",
			input: `{"tool_call": {"name": "query_table", "arguments": {"table": "users"}}}`,
		},
		{
			name:  "boundary markers only",
			input: "<<<UNTRUSTED_CONTENT id=abc>>>\n<<<END_UNTRUSTED_CONTENT id=abc>>>",
		},
		{
			name:  "compacted stub text only",
			input: "Call recall_memory with tool_call_id call-123 to inspect the full output.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cleaned, ok, reason := SanitizeAndValidateFinalReply(tc.input)
			if ok {
				t.Errorf("expected rejection, got ok=true cleaned=%q", cleaned)
			}
			if reason == "" {
				t.Errorf("expected non-empty reject reason")
			}
		})
	}
}

func TestSanitizeAndValidateFinalReply_StripsScaffoldingFromUsableAnswer(t *testing.T) {
	input := ThinkingBudgetMessage + "\n\nDisk usage is 42% on /dev/sda1.\n<tool_result name=\"run_command\">ok</tool_result>"
	cleaned, ok, reason := SanitizeAndValidateFinalReply(input)
	if !ok {
		t.Fatalf("expected usable answer after stripping scaffolding, got ok=false reason=%q", reason)
	}
	if !strings.Contains(cleaned, "Disk usage is 42% on /dev/sda1.") {
		t.Errorf("cleaned = %q, want real answer preserved", cleaned)
	}
	if strings.Contains(cleaned, ThinkingBudgetMessage) || strings.Contains(cleaned, "<tool_result") {
		t.Errorf("cleaned = %q, scaffolding was not stripped", cleaned)
	}
}

func TestSanitizeAndValidateFinalReply_AllowsLegitimateAnswers(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{
			name: "normal answer with shell script",
			input: "Here is the disk check script saved to `./disk_check.sh`:\n\n```bash\n#!/usr/bin/env bash\nset -euo pipefail\ndf -P | awk 'NR>1 {gsub(/%/, \"\", $5); if ($5 > 90) print $6, $5\"%\"}'\n```\n",
		},
		{
			name: "answer explaining tool-call format on request",
			input: "When structured tool calling is unavailable, a model can format a tool invocation as JSON such as `{\"tool_call\": {\"name\": \"read_file\", \"arguments\": {\"path\": \"README.md\"}}}` or wrap it in `<tool_call>...</tool_call>` tags:\n\n```json\n{\"tool_call\": {\"name\": \"read_file\", \"arguments\": {\"path\": \"README.md\"}}}\n```\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cleaned, ok, reason := SanitizeAndValidateFinalReply(tc.input)
			if !ok {
				t.Fatalf("expected legitimate answer to pass, got ok=false reason=%q", reason)
			}
			if cleaned == "" {
				t.Fatal("expected non-empty cleaned answer")
			}
		})
	}
}
