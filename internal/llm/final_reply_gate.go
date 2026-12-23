package llm

import (
	"encoding/json"
	"regexp"
	"strings"
)

// ThinkingBudgetMessage is the exact prompt injected by llama-server's
// --reasoning-budget-message flag. If a model echoes it as the final answer,
// it must be stripped or rejected (#297).
const ThinkingBudgetMessage = "You have reached your thinking budget. Stop reasoning now and give your final answer directly and concisely."

var (
	thinkingBudgetMessageRE = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(ThinkingBudgetMessage))
	fencedCodeBlockSplitRE  = regexp.MustCompile("(?s)(```.*?```)")
	boundaryMarkerLineRE   = regexp.MustCompile(`(?im)^\s*<<<(?:END_)?UNTRUSTED_CONTENT[^\n]*>>>?\s*$`)
	compactedStubLineRE    = regexp.MustCompile(`(?im)^\s*(?:\[compacted tool result[^\n]*|call\s+recall_memory\s+with\s+tool_call_id[^\n]*)$`)
	toolResultBlockRE      = regexp.MustCompile(`(?is)<tool_result\b[^>]*>.*?</tool_result>`)
	toolResultUnclosedRE   = regexp.MustCompile(`(?is)<tool_result\b[^>]*>.*$`)
	standaloneToolCallRE   = regexp.MustCompile(`(?is)(?:^|\n)[ \t]*<tool_call\b[^>]*>.*?</tool_call>[ \t]*(?:\n|$)`)
	bareBracketToolCallRE  = regexp.MustCompile(`^\[[a-z][a-z0-9_]{1,48}\]$`)
	evidenceHeaderLineRE   = regexp.MustCompile(`(?im)^\s*(?:#+\s*)?(?:AUTHORITATIVE OBSERVED RESULTS|KEY TOOL OUTCOMES|OPEN ISSUES|FINALIZATION INSTRUCTION|EVIDENCE NOTES)\s*:?\s*$`)
	evidenceOutcomeLineRE  = regexp.MustCompile(`(?im)^\s*[-*]\s+[a-z][a-z0-9_]+\s+\[(?:ok|error|denied|suppressed|failed)\]\s*:`)
)

// SanitizeAndValidateFinalReply is the single canonical gate for final replies
// shared across reflect, finalizeContent, requestFinalReply, and the benchmark
// grader (#297).
//
// It strips non-answer scaffolding (thinking-budget message, boundary markers,
// stub lines, invented <tool_result> blocks, standalone <tool_call> blocks,
// provider replay transcripts, empty code fences) when mixed with a usable
// answer, and rejects replies that are empty, promise-only, pure tool-call
// markup, internal evidence notes, or pathological repeated-line loops.
func SanitizeAndValidateFinalReply(text string) (cleaned string, ok bool, reason string) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return "", false, "empty"
	}

	hadBudgetMsg := containsThinkingBudgetMessage(raw)
	hadBoundary := boundaryMarkerLineRE.MatchString(raw)
	hadToolResult := toolResultBlockRE.MatchString(raw) || toolResultUnclosedRE.MatchString(raw)
	hadToolCallTag := standaloneToolCallRE.MatchString(raw)
	hadReplay := IsProviderReplayTranscript(raw)
	hadStub := compactedStubLineRE.MatchString(raw)

	// Reject internal evidence notes before stripping so multi-section TOTOF /
	// evidence dumps are never misclassified as normal prose.
	if looksLikeInternalEvidenceNotes(raw) {
		return "", false, "internal_evidence_notes"
	}

	// Reject severe repeated-line loops (e.g. a single line emitted dozens or
	// hundreds of times). Checked on the raw text before stripping so a loop of
	// invented tool results or notes is caught cleanly.
	if hasRepeatedLineLoop(raw) {
		return "", false, "repeated_line_loop"
	}

	s := stripNonAnswerScaffolding(raw)
	s = strings.TrimSpace(StripEmptyCodeFences(s))

	if s == "" {
		switch {
		case hadBudgetMsg:
			return "", false, "thinking_budget_message"
		case hadToolResult:
			return "", false, "tool_result_markup"
		case hadToolCallTag:
			return "", false, "tool_call_markup"
		case hadBoundary:
			return "", false, "boundary_markers"
		case hadReplay:
			return "", false, "provider_replay_transcript"
		case hadStub:
			return "", false, "stub_text"
		default:
			return "", false, "empty"
		}
	}

	if looksLikePureToolCallText(s) {
		return "", false, "tool_call_markup"
	}
	if IsPromiseOnlyReply(s) {
		return "", false, "promise_only"
	}
	if looksLikeInternalEvidenceNotes(s) {
		return "", false, "internal_evidence_notes"
	}
	if hasRepeatedLineLoop(s) {
		return "", false, "repeated_line_loop"
	}
	return s, true, ""
}

func containsThinkingBudgetMessage(text string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(ThinkingBudgetMessage))
}

// stripNonAnswerScaffolding removes known non-answer artifacts outside fenced
// code blocks so legitimate code examples (e.g. a shell script or an explanation
// of tool-call JSON inside a code fence) are preserved intact.
func stripNonAnswerScaffolding(text string) string {
	parts := fencedCodeBlockSplitRE.Split(text, -1)
	fences := fencedCodeBlockSplitRE.FindAllString(text, -1)

	var b strings.Builder
	for i, part := range parts {
		b.WriteString(stripScaffoldingOutsideFences(part))
		if i < len(fences) {
			b.WriteString(fences[i])
		}
	}
	out := strings.TrimSpace(b.String())
	if IsProviderReplayTranscript(out) {
		out = strings.TrimSpace(StripProviderReplayTranscript(out))
	}
	return out
}

func stripScaffoldingOutsideFences(s string) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	// Remove exact thinking-budget message (case-insensitive).
	s = thinkingBudgetMessageRE.ReplaceAllString(s, "")
	// Remove boundary marker lines and compacted stub lines.
	s = boundaryMarkerLineRE.ReplaceAllString(s, "")
	s = compactedStubLineRE.ReplaceAllString(s, "")
	// Remove invented <tool_result> blocks (closed and unclosed).
	s = toolResultBlockRE.ReplaceAllString(s, "")
	s = toolResultUnclosedRE.ReplaceAllString(s, "")
	// Remove standalone <tool_call>...</tool_call> blocks on their own lines
	// (inline mentions like `Use <tool_call>...</tool_call>` stay intact).
	s = standaloneToolCallRE.ReplaceAllString(s, "\n")
	return s
}

func looksLikePureToolCallText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if bareBracketToolCallRE.MatchString(trimmed) {
		return true
	}
	// Check if the entire reply is a single JSON tool-call object.
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			if _, ok := obj["tool_call"]; ok {
				return true
			}
			if _, hasName := obj["name"]; hasName {
				if _, hasArgs := obj["arguments"]; hasArgs && len(obj) <= 3 {
					return true
				}
			}
		}
	}
	return false
}

func looksLikeInternalEvidenceNotes(text string) bool {
	headers := evidenceHeaderLineRE.FindAllString(text, -1)
	if len(headers) >= 2 {
		return true
	}
	outcomes := evidenceOutcomeLineRE.FindAllString(text, -1)
	if len(headers) >= 1 && len(outcomes) >= 1 {
		return true
	}
	if len(outcomes) >= 3 {
		return true
	}
	return false
}

func hasRepeatedLineLoop(text string) bool {
	lines := strings.Split(text, "\n")
	counts := make(map[string]int, len(lines))
	nonEmpty := 0
	maxCount := 0
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		nonEmpty++
		// Ignore very short structural lines (braces, "fi", "done", "---").
		if len(line) < 12 {
			continue
		}
		counts[line]++
		if counts[line] > maxCount {
			maxCount = counts[line]
		}
	}
	if maxCount >= 8 {
		return true
	}
	if nonEmpty >= 10 && maxCount >= 5 && maxCount*2 >= nonEmpty {
		return true
	}
	return false
}
