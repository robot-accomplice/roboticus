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

// toolCallJSONSchema builds the JSON Schema the sidecar's /completion endpoint
// uses to constrain output to a single tool call. The `name` enum is exactly the
// passed-in tool names — the critical P1 constraint that bounds the model to the
// on-surface tool set. `arguments` is left an open object: validating argument
// shapes per-tool is out of P1 scope (the name-enum is what stops fabrication;
// loose args still route through the canonical tool-call path where normalization
// and execution own argument handling).
func toolCallJSONSchema(tools []llm.ToolDef) map[string]any {
	names := make([]any, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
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
