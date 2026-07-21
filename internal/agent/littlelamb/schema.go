// Package littlelamb implements a constrained-call BACKSTOP: when the weak local
// model emits no tool call (native tool-calling and the documented text-fallback
// both produced nothing), it grammar-forces a single valid tool call by replaying
// a MINIMAL prompt through the bundled chat sidecar's non-OAI /completion endpoint
// with a JSON Schema constraint. The sidecar build (llama-server b9632) honors a
// `json_schema` field on /completion (it does NOT honor OAI response_format
// json_schema on /v1/chat/completions), so the grammar — not model comprehension —
// does the forcing.
//
// Design: opt-in, fail-open, backstop-not-replace. The per-branch name pin is the
// load-bearing constraint: it fixes the tool name to the exact set the agent offered
// this turn, so the model cannot name an off-surface or hallucinated tool. Phase B
// additionally constrains each branch's `arguments` to THAT tool's own parameter
// schema, so a forced call carries valid arguments — not merely a valid name.
package littlelamb

import (
	"encoding/json"

	"roboticus/internal/llm"
)

// DirectAnswerAction is the sentinel the constrained router may select INSTEAD of
// a tool, signalling "no tool is needed — keep the model's direct answer." It is
// one of the discriminated-union branches so the grammar lets the model DECLINE a
// tool rather than being forced to fabricate one on a conversational / answerable
// turn. The value is uppercase + underscored so it cannot collide with a real
// (lowercase, snake_case) tool name.
const DirectAnswerAction = "DIRECT_ANSWER"

// toolCallJSONSchema builds the JSON Schema the sidecar's /completion endpoint uses
// to constrain output to a single routing decision: a discriminated union (oneOf)
// with one branch per offered tool plus a DIRECT_ANSWER branch. Each branch pins
// `name` to exactly one value AND constrains `arguments` to that tool's own parameter
// schema — so a forced call carries valid arguments, not just a valid name (Phase B).
// The per-branch name pin is the load-bearing constraint that stops the model naming
// an off-surface tool; the DIRECT_ANSWER branch (open args) lets it decline a tool on
// a conversational turn. A tool whose parameter schema is absent or unparseable falls
// back to open args for THAT branch only (fail-open per branch — one bad schema never
// disables the whole grammar).
func toolCallJSONSchema(tools []llm.ToolDef) map[string]any {
	branches := make([]any, 0, len(tools)+1)
	for _, t := range tools {
		branches = append(branches, toolCallBranch(t.Function.Name, t.Function.Parameters))
	}
	branches = append(branches, toolCallBranch(DirectAnswerAction, nil))
	return map[string]any{"oneOf": branches}
}

// toolCallBranch builds one discriminated-union branch: name pinned to a single value
// and arguments constrained to the given parameter schema (open object when absent).
func toolCallBranch(name string, params json.RawMessage) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name":      map[string]any{"type": "string", "enum": []any{name}},
			"arguments": argumentsConstraint(params),
		},
		"required": []any{"name", "arguments"},
	}
}

// argumentsConstraint returns the tool's own parameter schema as the arguments
// constraint, defaulting to an open object when the schema is empty or unparseable so
// the branch still routes (fail-open). It guarantees object typing so the grammar
// always produces a JSON object for arguments.
func argumentsConstraint(params json.RawMessage) map[string]any {
	open := map[string]any{"type": "object"}
	if len(params) == 0 {
		return open
	}
	var schema map[string]any
	if err := json.Unmarshal(params, &schema); err != nil || len(schema) == 0 {
		return open
	}
	if _, ok := schema["type"]; !ok {
		schema["type"] = "object"
	}
	return schema
}
