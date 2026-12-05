package llm

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The Qwen chat-template call shape:
//
//	<tool_call>
//	<function=NAME>
//	<parameter=KEY>
//	value
//	</parameter>
//	</function>
//	</tool_call>
//
// A server that parses this shape only for the tools a request offers (Strata does) returns a call
// to any other tool as plain content. Without a matcher for it, that markup went to the user as the
// reply. The template writes a non-string value as JSON text; it is recovered as a string, the same
// as the other XML shapes.
var qwenFunctionPattern = regexp.MustCompile(`(?s)<function=([^>\s]+)>(.*?)</function>`)
var qwenParameterPattern = regexp.MustCompile(`(?s)<parameter=([^>\s]+)>(.*?)</parameter>`)
var qwenToolCallBlockPattern = regexp.MustCompile(`(?s)(?:<tool_call>\s*)?<function=[^>\s]+>.*?</function>(?:\s*</tool_call>)?`)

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

// stripUnterminatedToolCall cuts an unfinished <tool_call> block from the end of the model's text.
// Strata returns a call to a tool the request did not offer as plain content, and the text can stop
// inside the call (turn f5d2fe9a, 2026-12-05). No matcher recovers it, and it is no answer to the
// user. A block inside a code fence is the model showing the shape, so it stays.
func stripUnterminatedToolCall(content string) string {
	i := strings.LastIndex(content, "<tool_call>")
	if i < 0 || strings.Contains(content[i:], "</tool_call>") || strings.Contains(content[i:], "</function>") {
		return content
	}
	if strings.Count(content[:i], "```")%2 == 1 {
		return content
	}
	return strings.TrimSpace(content[:i])
}
