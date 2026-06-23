package llm

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var blankLinePattern = regexp.MustCompile(`\n[ \t]*\n+`)
var dsmlInvokePattern = regexp.MustCompile(`(?s)<｜｜DSML｜｜invoke\s+name="([^"]+)"\s*>(.*?)</｜｜DSML｜｜invoke>`)
var dsmlSelfClosingInvokePattern = regexp.MustCompile(`(?s)<｜｜DSML｜｜invoke\s+name="([^"]+)"\s*/>`)
var dsmlParameterPattern = regexp.MustCompile(`(?s)<｜｜DSML｜｜parameter\s+name="([^"]+)"[^>]*>(.*?)</｜｜DSML｜｜parameter>`)
var dsmlToolCallsPattern = regexp.MustCompile(`(?s)<｜｜DSML｜｜tool_calls(?:\s+[^>]*)?>\s*(.*?)\s*</｜｜DSML｜｜tool_calls>`)

// Anthropic-style (<function_calls><invoke name=...><parameter name=...>) and
// plain XML (<tool_call name=...><param name=...>) tool-call formats that
// deepseek-v4-pro also emits inline. Recovered like DSML/JSON so the tool
// actually executes instead of leaking as text (prod: 18 + 15 leaked calls that
// never ran, surfacing as "tool not available" denials).
var xmlInvokePattern = regexp.MustCompile(`(?s)<invoke\s+name="([^"]+)"\s*>(.*?)</invoke>`)
var xmlInvokeParamPattern = regexp.MustCompile(`(?s)<parameter\s+name="([^"]+)"[^>]*>(.*?)</parameter>`)
var xmlToolCallPattern = regexp.MustCompile(`(?s)<tool_call\s+name="([^"]+)"\s*>(.*?)</tool_call>`)
var xmlToolCallParamPattern = regexp.MustCompile(`(?s)<param\s+name="([^"]+)"[^>]*>(.*?)</param>`)
var xmlFunctionCallsWrapperPattern = regexp.MustCompile(`</?function_calls>`)

// Provenance gate for the inline XML/Anthropic recovery: a model DISPLAYING tool
// syntax (an echoed example, a pasted doc, a syntax explanation) wraps it in a
// code fence or blockquote; a genuine invocation does not. Quoted regions are
// redacted before recovery so a `<invoke>`/`<tool_call name=...>` inside them is
// never recovered or executed — a command-injection guard, since the agent holds
// wallet, filesystem, web, and scheduling tools and the recovery path is the
// steady state for weak local models.
var fencedCodeBlockPattern = regexp.MustCompile("(?s)```.*?```|~~~.*?~~~")
var blockquoteLinePattern = regexp.MustCompile(`(?m)^[ \t]*>.*$`)

func redactQuotedRegions(content string) string {
	content = fencedCodeBlockPattern.ReplaceAllString(content, "")
	content = blockquoteLinePattern.ReplaceAllString(content, "")
	return content
}

func containsTextToolCallMarker(content string) bool {
	return strings.Contains(content, `"tool_call"`) ||
		strings.Contains(content, `"functionCall"`) ||
		strings.Contains(content, "<｜｜DSML｜｜tool_calls") ||
		strings.Contains(content, "<｜｜DSML｜｜invoke") ||
		strings.Contains(content, "<function_calls") ||
		strings.Contains(content, "<invoke name") ||
		strings.Contains(content, "<tool_call name")
}

// ParseToolCallsFromText extracts tool calls embedded in LLM text output.
// This is the fallback parser for models that don't use structured tool calls.
// Matches Rust's parse_tool_calls: scans for {"tool_call": ...} blocks with
// brace-depth tracking and truncation recovery.
//
// Called after the format-specific unmarshaller when ToolCalls is empty but
// content contains tool call markers.
func ParseToolCallsFromText(content string) []ToolCall {
	var calls []ToolCall
	calls = append(calls, parseDSMLToolCallsFromText(content)...)
	// Provenance gate: recover the common inline XML/Anthropic formats only from
	// non-quoted content (a fenced/quoted call is display, not an invocation).
	unquoted := redactQuotedRegions(content)
	calls = append(calls, parseXMLInvokeToolCalls(unquoted, xmlInvokePattern, xmlInvokeParamPattern, "text_xml_invoke")...)
	calls = append(calls, parseXMLInvokeToolCalls(unquoted, xmlToolCallPattern, xmlToolCallParamPattern, "text_xml_toolcall")...)
	calls = append(calls, parseMarkedJSONToolCalls(content, `"tool_call"`)...)
	calls = append(calls, parseMarkedJSONToolCalls(content, `"functionCall"`)...)

	// Fallback: single tool call from end of response (Rust: parse_tool_call).
	if len(calls) == 0 {
		if tc, ok := parseToolCallFromEnd(content); ok {
			calls = append(calls, tc)
		}
	}

	return calls
}

type toolCallTextSpan struct {
	start int
	end   int
}

func parseMarkedJSONToolCalls(content, marker string) []ToolCall {
	var calls []ToolCall
	for _, s := range findMarkedJSONSpans(content, marker, true) {
		jsonStr := content[s.start:s.end]
		if s.end == len(content) && unbalancedBraceDepth(jsonStr) > 0 {
			for depth := unbalancedBraceDepth(jsonStr); depth > 0; depth-- {
				jsonStr += "}"
			}
		}
		if tc, ok := extractToolInvocation(jsonStr); ok {
			calls = append(calls, tc)
		}
	}
	return calls
}

// StripToolCallsFromText removes embedded tool-call JSON blocks from text
// content after they've been parsed into structured ToolCalls. This prevents
// raw invocation payloads from leaking back into assistant-visible content.
func StripToolCallsFromText(content string) string {
	if !containsTextToolCallMarker(content) {
		return strings.TrimSpace(content)
	}
	content = dsmlToolCallsPattern.ReplaceAllString(content, "")
	content = xmlInvokePattern.ReplaceAllString(content, "")
	content = xmlToolCallPattern.ReplaceAllString(content, "")
	content = xmlFunctionCallsWrapperPattern.ReplaceAllString(content, "")

	type span struct {
		start int
		end   int
	}
	var spans []span
	for _, marker := range []string{`"tool_call"`, `"functionCall"`} {
		for _, s := range findMarkedJSONSpans(content, marker, false) {
			if _, ok := extractToolInvocation(content[s.start:s.end]); ok {
				spans = append(spans, span(s))
			}
		}
	}

	if len(spans) == 0 {
		return normalizeStrippedToolCallText(content)
	}

	var out strings.Builder
	last := 0
	for _, s := range spans {
		if s.start > last {
			out.WriteString(content[last:s.start])
		}
		last = s.end
	}
	if last < len(content) {
		out.WriteString(content[last:])
	}
	return normalizeStrippedToolCallText(out.String())
}

func findMarkedJSONSpans(content, marker string, allowTruncated bool) []toolCallTextSpan {
	var spans []toolCallTextSpan
	searchFrom := 0
	for searchFrom < len(content) {
		idx := strings.Index(content[searchFrom:], marker)
		if idx < 0 {
			break
		}
		idx += searchFrom

		braceStart := -1
		for i := idx - 1; i >= searchFrom; i-- {
			if content[i] == '{' {
				braceStart = i
				break
			}
		}
		if braceStart < 0 || hasClosingBraceBetween(content, braceStart+1, idx) {
			searchFrom = idx + 1
			continue
		}

		braceEnd := findBalancedBraceEnd(content, braceStart)
		if braceEnd < 0 {
			if allowTruncated && unbalancedBraceDepth(content[braceStart:]) > 0 {
				spans = append(spans, toolCallTextSpan{start: braceStart, end: len(content)})
			}
			searchFrom = idx + 1
			continue
		}
		spans = append(spans, toolCallTextSpan{start: braceStart, end: braceEnd})
		searchFrom = braceEnd
	}
	return spans
}

func hasClosingBraceBetween(content string, start, end int) bool {
	for i := start; i < end; i++ {
		if content[i] == '}' {
			return true
		}
	}
	return false
}

func findBalancedBraceEnd(content string, start int) int {
	depth := 0
	for i := start; i < len(content); i++ {
		switch content[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func unbalancedBraceDepth(content string) int {
	depth := 0
	for _, c := range content {
		switch c {
		case '{':
			depth++
		case '}':
			depth--
		}
	}
	return depth
}

func normalizeStrippedToolCallText(content string) string {
	cleaned := strings.ReplaceAll(content, "\r\n", "\n")
	cleaned = blankLinePattern.ReplaceAllString(cleaned, "\n")
	return strings.TrimSpace(cleaned)
}

func parseDSMLToolCallsFromText(content string) []ToolCall {
	blocks := dsmlToolCallsPattern.FindAllStringSubmatch(content, -1)

	var calls []ToolCall
	for _, block := range blocks {
		if len(block) < 2 {
			continue
		}
		calls = append(calls, parseDSMLInvokes(block[1], len(calls))...)
	}
	if len(calls) == 0 {
		calls = append(calls, parseDSMLInvokes(content, 0)...)
	}
	return calls
}

func parseDSMLInvokes(content string, offset int) []ToolCall {
	var calls []ToolCall
	for _, match := range dsmlInvokePattern.FindAllStringSubmatch(content, -1) {
		if len(match) < 3 {
			continue
		}
		if call, ok := buildDSMLToolCall(match[1], match[2], offset+len(calls)+1); ok {
			calls = append(calls, call)
		}
	}
	for _, match := range dsmlSelfClosingInvokePattern.FindAllStringSubmatch(content, -1) {
		if len(match) < 2 {
			continue
		}
		if call, ok := buildDSMLToolCall(match[1], "", offset+len(calls)+1); ok {
			calls = append(calls, call)
		}
	}
	return calls
}

func buildDSMLToolCall(rawName, rawBody string, index int) (ToolCall, bool) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return ToolCall{}, false
	}
	args := map[string]string{}
	for _, param := range dsmlParameterPattern.FindAllStringSubmatch(rawBody, -1) {
		if len(param) < 3 {
			continue
		}
		paramName := strings.TrimSpace(param[1])
		if paramName == "" {
			continue
		}
		args[paramName] = strings.TrimSpace(param[2])
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return ToolCall{}, false
	}
	return ToolCall{
		ID:   fmt.Sprintf("text_dsml_%d", index),
		Type: "function",
		Function: ToolCallFunc{
			Name:      name,
			Arguments: string(encoded),
		},
	}, true
}

// parseXMLInvokeToolCalls recovers the Anthropic-style and plain-XML inline
// tool-call formats (same invoke/parameter shape as DSML, without the DSML
// delimiters). invokePat captures (name, body); paramPat captures (name, value)
// inside the body. Mirrors buildDSMLToolCall.
func parseXMLInvokeToolCalls(content string, invokePat, paramPat *regexp.Regexp, idPrefix string) []ToolCall {
	var calls []ToolCall
	for _, match := range invokePat.FindAllStringSubmatch(content, -1) {
		if len(match) < 3 {
			continue
		}
		name := strings.TrimSpace(match[1])
		if name == "" {
			continue
		}
		args := map[string]string{}
		for _, param := range paramPat.FindAllStringSubmatch(match[2], -1) {
			if len(param) < 3 {
				continue
			}
			paramName := strings.TrimSpace(param[1])
			if paramName == "" {
				continue
			}
			args[paramName] = strings.TrimSpace(param[2])
		}
		encoded, err := json.Marshal(args)
		if err != nil {
			continue
		}
		calls = append(calls, ToolCall{
			ID:   fmt.Sprintf("%s_%d", idPrefix, len(calls)+1),
			Type: "function",
			Function: ToolCallFunc{
				Name:      name,
				Arguments: string(encoded),
			},
		})
	}
	return calls
}

// extractToolInvocation parses a JSON block into a ToolCall.
// Handles flexible field naming matching Rust's extract_tool_invocation:
// - name: checks "name", "tool_name", "tool"
// - params: checks "params", "arguments", "args", "input"
func extractToolInvocation(jsonStr string) (ToolCall, bool) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &raw); err != nil {
		return ToolCall{}, false
	}

	// The tool call payload may be nested under "tool_call" or
	// provider-style "functionCall" keys.
	var callPayload map[string]json.RawMessage
	if tc, ok := raw["tool_call"]; ok {
		// Try parsing as object.
		if err := json.Unmarshal(tc, &callPayload); err != nil {
			// Could be a string shorthand: {"tool_call": "bash", "params": {...}}
			var name string
			if err := json.Unmarshal(tc, &name); err == nil {
				// Shorthand: name is the tool_call value, params from root.
				params := extractParams(raw)
				return ToolCall{
					ID:   fmt.Sprintf("text_%s", name),
					Type: "function",
					Function: ToolCallFunc{
						Name:      name,
						Arguments: params,
					},
				}, true
			}
			return ToolCall{}, false
		}
	} else if fc, ok := raw["functionCall"]; ok {
		if err := json.Unmarshal(fc, &callPayload); err != nil {
			return ToolCall{}, false
		}
	} else {
		callPayload = raw
	}

	// Extract name (priority: name > tool_name > tool).
	name := extractString(callPayload, "name", "tool_name", "tool")
	if name == "" {
		return ToolCall{}, false
	}

	// Extract params (priority: params > parameters > arguments > args > input).
	params := extractParams(callPayload)

	return ToolCall{
		ID:   fmt.Sprintf("text_%s", name),
		Type: "function",
		Function: ToolCallFunc{
			Name:      name,
			Arguments: params,
		},
	}, true
}

// parseToolCallFromEnd searches backward from end of content for a single tool call.
func parseToolCallFromEnd(content string) (ToolCall, bool) {
	// Find last "tool_call" marker.
	idx := strings.LastIndex(content, `"tool_call"`)
	if idx < 0 {
		return ToolCall{}, false
	}

	// Find preceding opening brace.
	for i := idx - 1; i >= 0; i-- {
		if content[i] == '{' {
			// Try to parse from here to end.
			jsonStr := content[i:]
			// Try with truncation repair.
			depth := 0
			for _, c := range jsonStr {
				switch c {
				case '{':
					depth++
				case '}':
					depth--
				}
			}
			for depth > 0 {
				jsonStr += "}"
				depth--
			}
			if tc, ok := extractToolInvocation(jsonStr); ok {
				return tc, true
			}
			break
		}
	}
	return ToolCall{}, false
}

func extractString(m map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err == nil {
				return s
			}
		}
	}
	return ""
}

func extractParams(m map[string]json.RawMessage) string {
	for _, key := range []string{"params", "parameters", "arguments", "args", "input"} {
		if v, ok := m[key]; ok {
			return string(v)
		}
	}
	return "{}"
}

// ---------- Provider error classification (Rust parity) ----------

// ClassifyProviderError maps a raw error string into one of 8 canonical
// categories, matching Rust's classify_provider_error().
func ClassifyProviderError(raw string) string {
	lower := strings.ToLower(raw)

	switch {
	case strings.Contains(lower, "circuit breaker"):
		return "provider temporarily unavailable"
	case strings.Contains(lower, "no api key") || strings.Contains(lower, "no provider configured"):
		return "no provider configured for this model"
	case strings.Contains(lower, "401") || strings.Contains(lower, "403") || strings.Contains(lower, "authentication"):
		return "provider authentication error"
	case strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "rate_limit"):
		return "provider rate limit reached"
	case strings.Contains(lower, "402") || strings.Contains(lower, "quota") || strings.Contains(lower, "billing") || strings.Contains(lower, "credit"):
		return "provider quota or billing issue"
	case strings.Contains(lower, "500") || strings.Contains(lower, "502") || strings.Contains(lower, "503") || strings.Contains(lower, "504"):
		return "provider server error"
	case strings.Contains(lower, "request failed") || strings.Contains(lower, "timeout") || strings.Contains(lower, "connection"):
		return "network error reaching provider"
	default:
		return "provider error"
	}
}

// ProviderFailureUserMessage generates a user-facing message for a provider
// failure, matching Rust's provider_failure_user_message().
// When messageStored is true the user's input was persisted and will be retried;
// otherwise the user should re-send.
func ProviderFailureUserMessage(lastError string, messageStored bool) string {
	classified := ClassifyProviderError(lastError)
	if messageStored {
		return fmt.Sprintf("I wasn't able to process your message (%s). Your message has been saved and I'll try again shortly.", classified)
	}
	return fmt.Sprintf("I wasn't able to process your message (%s). Could you please try sending it again?", classified)
}
