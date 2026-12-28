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
		{
			name:  "recorded TOOL_USE:C2 pipe-delimited tool_result",
			input: `Here is what I found.<|tool_call|><tool_result|tool_name="list_directory"|result="README.md">`,
		},
		{
			name:  "unclosed tool_call tag",
			input: `<tool_call>{"name":"query_table","arguments":{"table":"sessions"}}`,
		},
		{
			name:  "GLM arg_key/arg_value markup",
			input: `<arg_key>table</arg_key><arg_value>sessions</arg_value></tool_call>`,
		},
		{
			name:  "bracketed recall_memory call lines",
			input: "[recall_memory tool_call_id=call-1]\n[recall_memory tool_call_id=call-2]",
		},
		{
			name:  "BOUNDARY with run tool_call",
			input: "[BOUNDARY:deadbeef]<run>tool_call</run>",
		},
		{
			name:  "fenced JSON tool call alone (#438)",
			input: "```json\n{\"name\": \"list_directory\", \"arguments\": {\"path\": \"/Users/operator/code/outrider/kopos-engine\"}}\n```",
		},
		{
			name:  "promise lead-in plus fenced JSON tool call (#438)",
			input: "Let me explore the codebase first.\n\n```json\n{\"name\": \"list_directory\", \"arguments\": {\"path\": \"/Users/operator/code/outrider/kopos-engine\"}}\n```",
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
	input := ThinkingBudgetMessage + "\n\nDisk usage is 42% on /dev/sda1.\n<<<UNTRUSTED_CONTENT id=abc>>>\n<<<END_UNTRUSTED_CONTENT id=abc>>>"
	cleaned, ok, reason := SanitizeAndValidateFinalReply(input)
	if !ok {
		t.Fatalf("expected usable answer after stripping scaffolding, got ok=false reason=%q", reason)
	}
	if !strings.Contains(cleaned, "Disk usage is 42% on /dev/sda1.") {
		t.Errorf("cleaned = %q, want real answer preserved", cleaned)
	}
	if strings.Contains(cleaned, ThinkingBudgetMessage) || strings.Contains(cleaned, "UNTRUSTED_CONTENT") {
		t.Errorf("cleaned = %q, scaffolding was not stripped", cleaned)
	}
}

func TestSanitizeAndValidateFinalReply_AllowsLegitimateAnswers(t *testing.T) {
	repeatedCodeReturn := "Here is the parser function:\n\n```go\nfunc parse(xs []string) (int, error) {\n" +
		strings.Repeat("\tif len(xs) == 0 { return 0, err }\n", 9) +
		"\treturn 1, nil\n}\n```"
	gemmaNotFound := `I searched my memory for "deployment project," "deployment," and "project," but I couldn't find any information related to a deployment project. If you have more specific details, a different keyword, or a particular context I should use, please let me know and I will search again.`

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
		{
			name:  "honest not-found reply with conditional follow-up offer",
			input: gemmaNotFound,
		},
		{
			name:  "valid Go code repeating return 0, err inside a code fence",
			input: repeatedCodeReturn,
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

func TestStripEmptyCodeFences_PreservesAdjacentBlocks(t *testing.T) {
	t.Run("adjacent blocks with blank line unchanged", func(t *testing.T) {
		input := "Done.\n\n```go\nfunc A() {}\n```\n\n```go\nfunc B() {}\n```"
		got, ok, reason := SanitizeAndValidateFinalReply(input)
		if !ok {
			t.Fatalf("SanitizeAndValidateFinalReply failed: reason=%q", reason)
		}
		if got != input {
			t.Errorf("adjacent blocks with blank line were modified:\ngot:\n%s\nwant:\n%s", got, input)
		}
	})

	t.Run("adjacent blocks without blank line unchanged", func(t *testing.T) {
		input := "Done.\n\n```go\nfunc A() {}\n```\n```go\nfunc B() {}\n```"
		got, ok, reason := SanitizeAndValidateFinalReply(input)
		if !ok {
			t.Fatalf("SanitizeAndValidateFinalReply failed: reason=%q", reason)
		}
		if got != input {
			t.Errorf("adjacent blocks without blank line were modified:\ngot:\n%s\nwant:\n%s", got, input)
		}
	})

	t.Run("adjacent blocks with empty block between them removes only empty block", func(t *testing.T) {
		input := "Done.\n\n```go\nfunc A() {}\n```\n\n```json\n```\n\n```go\nfunc B() {}\n```"
		got := StripEmptyCodeFences(input)
		if !strings.Contains(got, "```go\nfunc A() {}\n```") {
			t.Errorf("first block damaged: %q", got)
		}
		if !strings.Contains(got, "```go\nfunc B() {}\n```") {
			t.Errorf("second block damaged: %q", got)
		}
		if strings.Contains(got, "```json") {
			t.Errorf("empty json block was not removed: %q", got)
		}
		if strings.Count(got, "```") != 4 {
			t.Errorf("expected 4 fence markers (2 blocks), got %d in %q", strings.Count(got, "```"), got)
		}
	})

	t.Run("empty block and stray trailing fence still stripped", func(t *testing.T) {
		if got := StripEmptyCodeFences("```json\n```"); got != "" {
			t.Errorf("empty json block = %q, want empty", got)
		}
		if got := StripEmptyCodeFences("Done.\n```"); got != "Done." {
			t.Errorf("stray trailing fence = %q, want %q", got, "Done.")
		}
	})
}

// #406: A growing/mutating phrase loop (e.g. qwen36 MEMORY_RECALL:C4) must be
// rejected by the final-reply gate and scored as a quality failure by the
// exercise grader instead of passing at 0.955 (A).
func TestSanitizeAndValidateFinalReply_RejectsGrowingRepetitionLoop(t *testing.T) {
	base := `I will search for "infrastructure migration risks mitigation strategies plan document approval committee members relationship graph data export format csv`
	var b strings.Builder
	b.WriteString("I will search the memory system for the infrastructure migration project.\n\n")
	var acc []string
	for i := 0; i < 15; i++ {
		acc = append(acc, string(rune('a'+i%26))+"x")
		b.WriteString(base)
		b.WriteByte(' ')
		b.WriteString(strings.Join(acc, " "))
		b.WriteString("\".\n")
	}
	degenerate := b.String()

	if _, ok, reason := SanitizeAndValidateFinalReply(degenerate); ok || reason != "degenerate_repetition_loop" {
		t.Fatalf("SanitizeAndValidateFinalReply = (ok=%v, reason=%q), want (false, degenerate_repetition_loop)", ok, reason)
	}

	prompt := ExercisePrompt{
		Intent:     IntentMemoryRecall,
		Complexity: ComplexityExpert,
		Prompt:     "Cross-reference your episodic and semantic memories about the infrastructure migration project.",
	}
	score, _, reasons := ScoreExerciseResponseWithReasons(prompt, degenerate, ResponseEvidence{})
	if ExerciseRowPassed(score, nil) {
		t.Fatalf("expected degenerated response to fail ExerciseRowPassed, got score=%.2f reasons=%v", score, reasons)
	}
	if !strings.Contains(strings.Join(reasons, "; "), "degenerate_repetition_loop") {
		t.Fatalf("expected degenerate_repetition_loop in reasons, got %v", reasons)
	}
}
