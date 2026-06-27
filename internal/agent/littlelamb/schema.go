// Package littlelamb implements a constrained-call BACKSTOP: when the weak local
// model emits no tool call (native tool-calling and the documented text-fallback
// both produced nothing), it grammar-forces a single valid tool call by replaying
// a MINIMAL prompt through the bundled chat sidecar's non-OAI /completion endpoint
// with a JSON Schema constraint. The sidecar build (llama-server b9632) honors a
// `json_schema` field on /completion (it does NOT honor OAI response_format
// json_schema on /v1/chat/completions), so the grammar — not model comprehension —
// does the forcing.
//
// Design (operator-approved Phase 1): opt-in, fail-open, backstop-not-replace.
// The name-enum is the load-bearing constraint: it pins the tool name to the
// exact set the agent offered this turn, so the model cannot name an off-surface
// or hallucinated tool. Arguments are intentionally loose ({type:object}) in P1.
package littlelamb

import "roboticus/internal/llm"

// DirectAnswerAction is the sentinel the constrained router may select INSTEAD of
// a tool, signalling "no tool is needed — keep the model's direct answer." It is
// appended to the name enum so the grammar lets the model DECLINE a tool rather
// than being forced to fabricate one on a conversational / answerable turn. The
// value is uppercase + underscored so it cannot collide with a real (lowercase,
// snake_case) tool name.
const DirectAnswerAction = "DIRECT_ANSWER"

// toolCallJSONSchema builds the JSON Schema the sidecar's /completion endpoint
// uses to constrain output to a single routing decision. The `name` enum is the
// passed-in tool names PLUS DirectAnswerAction — the tool names bound the model to
// the on-surface set (it cannot name an off-surface or hallucinated tool), and the
// sentinel gives it a structurally-valid way to choose NOT to call a tool.
// `arguments` is left an open object: validating argument shapes per-tool is
// Phase B scope (the name-enum is what stops fabrication; loose args still route
// through the canonical tool-call path where normalization and execution own
// argument handling).
func toolCallJSONSchema(tools []llm.ToolDef) map[string]any {
	names := make([]any, 0, len(tools)+1)
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	names = append(names, DirectAnswerAction)
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name": map[string]any{
				"type": "string",
				"enum": names,
			},
			"arguments": map[string]any{
				"type": "object",
			},
		},
		"required": []any{"name", "arguments"},
	}
}
