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

func containsTextToolCallMarker(content string) bool {
	return strings.Contains(content, `"tool_call"`) ||
		strings.Contains(content, `"tool_calls"`) ||
		strings.Contains(content, `"functionCall"`) ||
		strings.Contains(content, "<｜｜DSML｜｜tool_calls") ||
		strings.Contains(content, "<｜｜DSML｜｜invoke") ||
		strings.Contains(content, "<function_calls") ||
		strings.Contains(content, "<invoke name") ||
		strings.Contains(content, "<tool_call name") ||
		strings.Contains(content, "<tool_call>") ||
		strings.Contains(content, "</tool_call>")
}

// ParseToolCallsFromText extracts tool calls embedded in LLM text output.
// This is the fallback parser for models that don't use structured tool calls.
// Matches Rust's parse_tool_calls: scans for {"tool_call": ...} blocks with
// brace-depth tracking and truncation recovery.
//
// Called after the format-specific unmarshaller when ToolCalls is empty but
// content contains tool call markers.
func ParseToolCallsFromText(content string) []ToolCall {
	calls, _ := ParseToolCallsFromTextWithShapes(content)
	return calls
}

// ParseToolCallsFromTextWithShapes is ParseToolCallsFromText plus the NAME of each matcher that
// produced calls.
//
// The shape is the part an operator decision turns on and the part nothing recorded. The system
// prompt teaches exactly one of these shapes ({"tool_call": ...}) on every turn, in the cacheable
// prefix, and the recovery log says only THAT a recovery happened, never WHICH matcher fired. So
// "is that instruction load-bearing, or is every real recovery an XML or bare-tag shape the prompt
// never mentions?" was unanswerable from recorded state - and a mechanism you cannot attribute is
// one you cannot safely delete.
func ParseToolCallsFromTextWithShapes(content string) ([]ToolCall, []string) {
	var calls []ToolCall
	var shapes []string
	record := func(shape string, found []ToolCall) {
		if len(found) == 0 {
			return
		}
		calls = append(calls, found...)
		shapes = append(shapes, shape)
	}

	record("dsml", parseDSMLToolCallsFromText(content))
	// Provenance gate: recover the common inline XML/Anthropic formats only from
	// content that is neither quoted (fenced/blockquoted) nor attributed (introduced
	// by a quoting cue) — both are the model DISPLAYING tool syntax, not invoking it.
	unquoted := redactAttributedCalls(redactQuotedRegions(content))
	record("xml_invoke", parseXMLInvokeToolCalls(unquoted, xmlInvokePattern, xmlInvokeParamPattern, "text_xml_invoke"))
	record("xml_toolcall", parseXMLInvokeToolCalls(unquoted, xmlToolCallPattern, xmlToolCallParamPattern, "text_xml_toolcall"))
	record("qwen_function", parseXMLInvokeToolCalls(unquoted, qwenFunctionPattern, qwenParameterPattern, "text_qwen_function"))
	record("bare_tag", parseBareTagToolCalls(unquoted))
	record("tool_calls_array", parseToolCallsArrayEnvelope(content))
	// The one shape the system prompt documents.
	record("json_tool_call", parseMarkedJSONToolCalls(content, `"tool_call"`))
	record("json_function_call", parseMarkedJSONToolCalls(content, `"functionCall"`))

	// Fallback: single tool call from end of response (Rust: parse_tool_call).
	if len(calls) == 0 {
		if tc, ok := parseToolCallFromEnd(content); ok {
			record("trailing_object", []ToolCall{tc})
		}
	}

	return uniqueRecoveredIDs(calls), shapes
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
	content = qwenToolCallBlockPattern.ReplaceAllString(content, "")
	content = xmlToolCallPattern.ReplaceAllString(content, "")
	content = stripBareTagToolCalls(content)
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

// bareToolCallPattern matches the ATTRIBUTE-LESS Qwen2.5 / ChatML / Hermes tool call:
//
//	<tool_call>
//	{"name": "...", "arguments": {...}}
//	</tool_call>
//
// Distinct from xmlToolCallPattern, which requires a name="..." ATTRIBUTE (a deepseek shape). That
// attribute requirement is why the dialect of the model family we bundle and pin as the local chat
// host was invisible to this parser: its GGUF's own jinja template instructs it, verbatim, to
// "return a json object with function name and arguments within <tool_call></tool_call> XML tags".
var bareToolCallPattern = regexp.MustCompile(`(?s)<tool_call>\s*(\{.*?\})\s*</tool_call>`)

// parseBareTagToolCalls recovers attribute-less tool-call blocks, including the ORPHANED-CLOSER
// shape a real capture produced.
//
// Why scan back from a lone </tool_call>: when the model emits a junk token inside the block,
// llama-server consumes the OPENER, starts its own tool-call parse, hits non-JSON, aborts, and
// returns the remainder as plain content with finish_reason=stop. The opener is already eaten, so
// what reaches us is prose + junk + JSON + a closer with no opener. The tool call is intact and
// recoverable; only the framing is gone. Before this, the loop saw no tool calls, treated the turn
// as a final answer, and terminated MID-TASK.
//
// Callers pass provenance-redacted content (see ParseToolCallsFromText): a model DISPLAYING tool
// syntax is not invoking it, which matters most for THIS dialect because the template puts a literal
// <tool_call> example in the model's own system prompt.
func parseBareTagToolCalls(content string) []ToolCall {
	var calls []ToolCall
	for _, m := range bareToolCallPattern.FindAllStringSubmatch(content, -1) {
		if tc, ok := extractToolInvocation(m[1]); ok {
			tc.ID = fmt.Sprintf("text_bare_toolcall_%d", len(calls)+1)
			calls = append(calls, tc)
		}
	}
	if len(calls) > 0 {
		return calls
	}
	// Orphaned closer: no opener survived, so take the nearest preceding balanced object.
	idx := strings.LastIndex(content, "</tool_call>")
	if idx < 0 {
		return nil
	}
	if tc, ok := lastBalancedObjectBefore(content[:idx]); ok {
		tc.ID = "text_bare_toolcall_orphaned_1"
		return []ToolCall{tc}
	}
	return nil
}

// lastBalancedObjectBefore returns the last complete {...} object in s that parses as a tool
// invocation. Scanning for a BALANCED object (rather than the first brace) is what steps over the
// model's junk emission without mistaking it for the payload.
func lastBalancedObjectBefore(s string) (ToolCall, bool) {
candidates:
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] != '{' {
			continue
		}
		depth := 0
		for j := i; j < len(s); j++ {
			switch s[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					if tc, ok := extractToolInvocation(s[i : j+1]); ok {
						return tc, true
					}
					// This object closed but is not an invocation: abandon it and try the next
					// candidate brace. A bare break here would only leave the switch, letting the
					// scan run on past the object's end with a depth that no longer means anything.
					continue candidates
				}
			}
		}
	}
	return ToolCall{}, false
}

// stripBareTagToolCalls removes attribute-less Qwen2.5/ChatML tool-call blocks that
// parseBareTagToolCalls recovers, so a recovered call does not ALSO survive as text.
//
// The orphaned-closer shape needs the same back-scan as recovery: llama-server ate the opener, so
// what remains is junk + JSON + a lone closer. Leaving that in content would carry the raw
// invocation into the user's reply and the next turn's history -- noise, and a re-parse hazard.
func stripBareTagToolCalls(content string) string {
	content = bareToolCallPattern.ReplaceAllString(content, "")
	idx := strings.LastIndex(content, "</tool_call>")
	if idx < 0 {
		return content
	}
	head := content[:idx]
	if start, ok := lastInvocationObjectStart(head); ok {
		return head[:start] + content[idx+len("</tool_call>"):]
	}
	return strings.ReplaceAll(content, "</tool_call>", "")
}

// lastInvocationObjectStart returns the start offset of the last balanced {...} in s that parses as
// a tool invocation. Shares lastBalancedObjectBefore's scan so recovery and stripping can never
// disagree about which span was the call.
func lastInvocationObjectStart(s string) (int, bool) {
candidates:
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] != '{' {
			continue
		}
		depth := 0
		for j := i; j < len(s); j++ {
			switch s[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					if _, ok := extractToolInvocation(s[i : j+1]); ok {
						return i, true
					}
					continue candidates
				}
			}
		}
	}
	return 0, false
}

// toolCallsArrayPattern matches the PLURAL envelope {"tool_calls": [ ... ]}.
//
// `"tool_calls"` does not contain the substring `"tool_call"` -- the closing quote differs -- so this
// shape missed the marker gate and every matcher behind it. It was reachable only through the agent
// layer's own duplicate parser, which is exactly the drift that keeping two parsers produces.
var toolCallsArrayPattern = regexp.MustCompile(`(?s)\{\s*"tool_calls"\s*:\s*(\[.*?\])\s*\}`)

// parseToolCallsArrayEnvelope recovers every invocation from a plural {"tool_calls": [...]} block.
func parseToolCallsArrayEnvelope(content string) []ToolCall {
	var calls []ToolCall
	for _, m := range toolCallsArrayPattern.FindAllStringSubmatch(content, -1) {
		var items []json.RawMessage
		if err := json.Unmarshal([]byte(m[1]), &items); err != nil {
			continue
		}
		for _, item := range items {
			if tc, ok := extractToolInvocation(string(item)); ok {
				tc.ID = fmt.Sprintf("text_tool_calls_%d", len(calls)+1)
				calls = append(calls, tc)
			}
		}
	}
	return calls
}
