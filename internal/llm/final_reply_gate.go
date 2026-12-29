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
	thinkingBudgetMessageRE  = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(ThinkingBudgetMessage))
	fencedCodeBlockSplitRE   = regexp.MustCompile("(?s)(```.*?```)")
	inlineBacktickCodeRE     = regexp.MustCompile("`[^`\n]+`")
	boundaryMarkerLineRE     = regexp.MustCompile(`(?im)^\s*<<<(?:END_)?UNTRUSTED_CONTENT[^\n]*>>>?\s*$`)
	compactedStubLineRE      = regexp.MustCompile(`(?im)^\s*(?:\[compacted tool result[^\n]*|call\s+recall_memory\s+with\s+tool_call_id[^\n]*)$`)
	toolResultBlockRE        = regexp.MustCompile(`(?is)<tool_result\b[^>]*>.*?</tool_result>`)
	toolResultAnyRE          = regexp.MustCompile(`(?is)<\|?tool_result[\s|>]`)
	toolCallPipeOrGLMRE      = regexp.MustCompile(`(?is)(?:<\|tool_call\|>|<arg_key>.*?</arg_key>\s*<arg_value>.*?(?:</arg_value>|$))`)
	bracketCallWithArgsRE    = regexp.MustCompile(`(?im)^\s*\[[a-z][a-z0-9_]{1,48}\s+[^\n\]]+=[^\n\]]+\]\s*$`)
	boundaryRunToolCallRE    = regexp.MustCompile(`(?is)\[BOUNDARY:[^\]]+\].*?<run>.*?</run>`)
	standaloneToolCallRE     = regexp.MustCompile(`(?is)(?:^|\n)[ \t]*<tool_call\b[^>]*>.*?</tool_call>[ \t]*(?:\n|$)`)
	bareBracketToolCallRE    = regexp.MustCompile(`^\[[a-z][a-z0-9_]{1,48}\]$`)
	evidenceHeaderLineRE     = regexp.MustCompile(`(?im)^\s*(?:#+\s*)?(?:AUTHORITATIVE OBSERVED RESULTS|KEY TOOL OUTCOMES|OPEN ISSUES|FINALIZATION INSTRUCTION|EVIDENCE NOTES)\s*:?\s*$`)
	evidenceOutcomeLineRE    = regexp.MustCompile(`(?im)^\s*[-*]\s+[a-z][a-z0-9_]+\s+\[(?:ok|error|denied|suppressed|failed)\]\s*:`)
)

// SanitizeAndValidateFinalReply is the single canonical gate for final replies
// shared across reflect, finalizeContent, requestFinalReply, and the benchmark
// grader (#297).
//
// It strips non-answer scaffolding (thinking-budget message, boundary markers,
// placeholder lines, standalone <tool_call> blocks, provider replay transcripts, empty
// code fences) when mixed with a usable answer, and rejects replies that are
// empty, promise-only, invented <tool_result> output, unclosed/GLM/pipe/bracket
// tool-call markup, internal evidence notes, or pathological repeated-line loops
// outside code fences.
func SanitizeAndValidateFinalReply(text string) (cleaned string, ok bool, reason string) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return "", false, "empty"
	}

	// Inspect prose outside fenced code blocks and inline backticks so answers
	// explaining tool-call formats in code fences or inline code stay valid.
	proseOnly := stripCodeSpansForDetection(raw)

	hadBudgetMsg := containsThinkingBudgetMessage(proseOnly)
	hadBoundary := boundaryMarkerLineRE.MatchString(proseOnly)
	hadToolResult := toolResultBlockRE.MatchString(proseOnly) || toolResultAnyRE.MatchString(proseOnly)
	hadToolCallTag := standaloneToolCallRE.MatchString(proseOnly) ||
		toolCallPipeOrGLMRE.MatchString(proseOnly) ||
		hasUnclosedToolCallTag(proseOnly) ||
		boundaryRunToolCallRE.MatchString(proseOnly)
	hadReplay := IsProviderReplayTranscript(raw)
	hadStub := compactedStubLineRE.MatchString(proseOnly)

	// Reject internal evidence notes before stripping so multi-section TOTOF /
	// evidence dumps are never misclassified as normal prose.
	if looksLikeInternalEvidenceNotes(proseOnly) {
		return "", false, "internal_evidence_notes"
	}

	// Reject invented tool_result output (closed, unclosed, or pipe-delimited
	// like `<|tool_call|><tool_result|tool_name=...`) outside code spans.
	if hadToolResult {
		return "", false, "tool_result_markup"
	}

	// Reject raw pipe/unclosed/GLM/boundary-run tool-call markup outside code spans.
	if toolCallPipeOrGLMRE.MatchString(proseOnly) || hasUnclosedToolCallTag(proseOnly) || boundaryRunToolCallRE.MatchString(proseOnly) {
		return "", false, "tool_call_markup"
	}

	// Reject severe repeated-line or growing n-gram loops outside fenced code
	// blocks (so valid code repeating `return 0, err` inside a code fence is
	// never rejected).
	if hasRepeatedLineLoop(raw) {
		return "", false, "repeated_line_loop"
	}
	if _, _, degenerate := hasDegenerateNgramLoop(stripFencesForLoopCheck(raw)); degenerate {
		return "", false, "degenerate_repetition_loop"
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
	if _, _, degenerate := hasDegenerateNgramLoop(stripFencesForLoopCheck(s)); degenerate {
		return "", false, "degenerate_repetition_loop"
	}
	return s, true, ""
}

func stripCodeSpansForDetection(text string) string {
	noFences := fencedCodeBlockSplitRE.ReplaceAllString(text, "\n")
	return inlineBacktickCodeRE.ReplaceAllString(noFences, " ")
}

func hasUnclosedToolCallTag(proseOnly string) bool {
	lower := strings.ToLower(proseOnly)
	return strings.Count(lower, "<tool_call") > strings.Count(lower, "</tool_call>")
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
	// Remove boundary marker lines, compacted stub lines, and bracketed tool-call lines.
	s = boundaryMarkerLineRE.ReplaceAllString(s, "")
	s = compactedStubLineRE.ReplaceAllString(s, "")
	s = bracketCallWithArgsRE.ReplaceAllString(s, "")
	// Remove standalone <tool_call>...</tool_call> blocks on their own lines
	// (inline mentions like `Use <tool_call>...</tool_call>` stay intact).
	s = standaloneToolCallRE.ReplaceAllString(s, "\n")
	return s
}

func looksLikePureToolCallText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if bareBracketToolCallRE.MatchString(trimmed) || bracketCallWithArgsRE.MatchString(trimmed) {
		return true
	}
	// Check if the entire reply is a single JSON tool-call object.
	if isJSONToolCallObject(trimmed) {
		return true
	}
	// Check if the reply is a fenced JSON tool-call object with no real prose
	// outside the fence (empty or promise-only lead-in like "Let me explore the
	// codebase first." followed by ```json {"name": "list_directory", ...} ```).
	// Legitimate answers that explain tool-call JSON syntax carry non-promise prose
	// outside the fence and remain allowed (#438).
	if fences := fencedCodeBlockSplitRE.FindAllString(trimmed, -1); len(fences) > 0 {
		allToolCalls := true
		for _, f := range fences {
			if !isJSONToolCallObject(stripCodeFenceWrapper(f)) {
				allToolCalls = false
				break
			}
		}
		if allToolCalls {
			prose := strings.TrimSpace(fencedCodeBlockSplitRE.ReplaceAllString(trimmed, ""))
			if prose == "" || IsPromiseOnlyReply(prose) || (len(prose) <= 120 && !strings.Contains(prose, "`")) {
				return true
			}
		}
	}
	return false
}

func isJSONToolCallObject(s string) bool {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return false
	}
	if _, ok := obj["tool_call"]; ok {
		return true
	}
	if _, hasName := obj["name"]; hasName {
		if _, hasArgs := obj["arguments"]; hasArgs && len(obj) <= 3 {
			return true
		}
	}
	return false
}

func stripCodeFenceWrapper(fence string) string {
	s := strings.TrimSpace(fence)
	if !strings.HasPrefix(s, "```") || !strings.HasSuffix(s, "```") {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[nl+1:]
	}
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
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

func stripFencesForLoopCheck(text string) string {
	return fencedCodeBlockSplitRE.ReplaceAllString(text, "\n")
}

func hasRepeatedLineLoop(text string) bool {
	// Do not count lines inside complete fenced code blocks so valid code
	// containing repeated statements like `return 0, err` is never rejected.
	outsideFences := stripFencesForLoopCheck(text)
	lines := strings.Split(outsideFences, "\n")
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
