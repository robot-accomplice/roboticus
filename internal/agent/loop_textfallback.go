// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"roboticus/internal/llm"
	"strings"

	"github.com/rs/zerolog/log"
)

type textFallbackToolCall struct {
	Name     string
	Argument string
	Selected bool
}

type textFallbackToolCallEnvelope struct {
	ToolCall *struct {
		Name      string          `json:"name"`
		Params    json.RawMessage `json:"params"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"tool_call"`
	ToolCalls []struct {
		Name      string          `json:"name"`
		Params    json.RawMessage `json:"params"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"tool_calls"`
}

func (l *Loop) applyTextFallbackToolCalls(ctx context.Context, req *llm.Request, resp *llm.Response) {
	if resp == nil || len(resp.ToolCalls) > 0 || req == nil || len(req.Tools) == 0 {
		return
	}
	call, ok := parseTextFallbackToolCall(resp.Content, req.Tools)
	if !ok {
		return
	}
	resp.ToolCalls = []llm.ToolCall{{
		ID:   fmt.Sprintf("text_fallback_tool_call_%d", l.TurnCount()),
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      call.Name,
			Arguments: call.Argument,
		},
	}}
	resp.Content = ""
	resp.FinishReason = "tool_calls"
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		status := "info"
		reason := "text fallback tool call parsed"
		if !call.Selected {
			status = "warning"
			reason = "text fallback tool call was not on selected tool surface"
		}
		obs.RecordEvent("text_fallback_tool_call_parsed", status,
			reason,
			"The model emitted the documented JSON fallback tool-call format. The framework converted it into the canonical tool-call path so selected-surface policy, execution, evidence, and diagnostics remain centralized.",
			map[string]any{
				"tool_name": call.Name,
				"selected":  call.Selected,
			},
		)
	}
	log.Debug().
		Str("tool", call.Name).
		Bool("selected", call.Selected).
		Msg("parsed text fallback tool call into canonical tool-call path")
}

func parseTextFallbackToolCall(content string, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	for _, candidate := range fallbackJSONCandidates(content) {
		call, ok := parseTextFallbackToolCallCandidate(candidate, selected)
		if ok {
			return call, true
		}
	}
	return textFallbackToolCall{}, false
}

func parseTextFallbackToolCallCandidate(candidate string, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || !strings.Contains(candidate, "tool_call") {
		return textFallbackToolCall{}, false
	}
	var env textFallbackToolCallEnvelope
	if err := json.Unmarshal([]byte(candidate), &env); err != nil {
		return textFallbackToolCall{}, false
	}
	if env.ToolCall != nil {
		if call, ok := buildTextFallbackToolCall(env.ToolCall.Name, env.ToolCall.Params, env.ToolCall.Arguments, selected); ok {
			return call, true
		}
	}
	for _, item := range env.ToolCalls {
		if call, ok := buildTextFallbackToolCall(item.Name, item.Params, item.Arguments, selected); ok {
			return call, true
		}
	}
	return textFallbackToolCall{}, false
}

func buildTextFallbackToolCall(name string, params, arguments json.RawMessage, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return textFallbackToolCall{}, false
	}
	args := fallbackToolArguments(params, arguments)
	return textFallbackToolCall{
		Name:     name,
		Argument: args,
		Selected: fallbackToolNameSelected(name, selected),
	}, true
}

func fallbackToolArguments(params, arguments json.RawMessage) string {
	raw := params
	if len(raw) == 0 {
		raw = arguments
	}
	if len(raw) == 0 {
		return "{}"
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	if strings.HasPrefix(trimmed, "\"") {
		var unquoted string
		if err := json.Unmarshal(raw, &unquoted); err == nil && strings.TrimSpace(unquoted) != "" {
			return unquoted
		}
	}
	return trimmed
}

func fallbackToolNameSelected(name string, selected []llm.ToolDef) bool {
	for _, def := range selected {
		if strings.EqualFold(strings.TrimSpace(def.Function.Name), strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

func fallbackJSONCandidates(content string) []string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	var candidates []string
	for _, block := range fencedCodeBlocks(trimmed) {
		if strings.Contains(block, "tool_call") {
			candidates = append(candidates, block)
		}
	}
	if strings.Contains(trimmed, "tool_call") {
		candidates = append(candidates, balancedJSONObjectCandidates(trimmed)...)
		if strings.HasPrefix(trimmed, "{") {
			candidates = append(candidates, trimmed)
		}
	}
	return candidates
}

func fencedCodeBlocks(content string) []string {
	var blocks []string
	remaining := content
	for {
		start := strings.Index(remaining, "```")
		if start < 0 {
			return blocks
		}
		afterStart := remaining[start+3:]
		if newline := strings.Index(afterStart, "\n"); newline >= 0 {
			afterStart = afterStart[newline+1:]
		}
		end := strings.Index(afterStart, "```")
		if end < 0 {
			return blocks
		}
		blocks = append(blocks, strings.TrimSpace(afterStart[:end]))
		remaining = afterStart[end+3:]
	}
}

func balancedJSONObjectCandidates(content string) []string {
	var candidates []string
	for idx := 0; idx < len(content); idx++ {
		if content[idx] != '{' {
			continue
		}
		if end, ok := balancedJSONObjectEnd(content[idx:]); ok {
			candidate := strings.TrimSpace(content[idx : idx+end])
			if strings.Contains(candidate, "tool_call") {
				candidates = append(candidates, candidate)
			}
			idx += end - 1
		}
	}
	return candidates
}

func balancedJSONObjectEnd(content string) (int, bool) {
	depth := 0
	inString := false
	escaped := false
	for idx, r := range content {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '"' {
				inString = false
			}
			continue
		}
		switch r {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return idx + 1, true
			}
		}
	}
	return 0, false
}
