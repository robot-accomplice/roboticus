package agent

import (
	"encoding/json"

	"roboticus/internal/llm"
)

// browserRefActuationTools are the browser tools whose `ref` parameter targets a concrete element the
// agent saw in the latest read. Their ref space is shaped per turn to the actual refs on the page.
var browserRefActuationTools = map[string]bool{
	"browser_click":          true,
	"browser_type":           true,
	"browser_set_file_input": true,
}

// constrainBrowserRefsToLiveSet shapes the browser actuation ref space AT GENERATION. For each browser
// actuation tool, when a live ref set from the latest read is available, it rewrites the tool's `ref`
// parameter schema to an enum of exactly those refs, makes `ref` required, and drops the `selector`
// parameter. A ref outside the live set (a fabrication like "submit_button") then cannot be formed by a
// decoder that honors the parameter schema, rather than being caught after the fact. This is the pull
// side of the shaping that flows into (a) native tool-callers that honor param enums and (b) the
// LittleLamb constrained-router's argument grammar (which uses each tool's own parameter schema).
//
// With no live ref set (no read since the last navigation), the tools are left untouched so a CSS
// selector remains the agent's only lever until it reads the page. Any unparseable schema is left as-is
// (fail-open): shaping never blocks a turn.
func constrainBrowserRefsToLiveSet(tools []llm.ToolDef, refs []string) {
	if len(refs) == 0 {
		return
	}
	enum := make([]any, len(refs))
	for i, r := range refs {
		enum[i] = r
	}
	for i := range tools {
		if browserRefActuationTools[tools[i].Function.Name] {
			tools[i].Function.Parameters = constrainRefParam(tools[i].Function.Parameters, enum)
		}
	}
}

// constrainRefParam rewrites a browser tool's parameter schema so `ref` is an enum of the live refs and
// required, and `selector` is removed. Returns the input unchanged if the schema cannot be parsed or has
// no `ref` property (fail-open).
func constrainRefParam(params json.RawMessage, enum []any) json.RawMessage {
	var schema map[string]any
	if err := json.Unmarshal(params, &schema); err != nil {
		return params
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return params
	}
	ref, ok := props["ref"].(map[string]any)
	if !ok {
		return params
	}
	ref["enum"] = enum
	ref["description"] = "The element to act on. Must be one of the refs in this enum: the live set from the latest browser_read_page. Do not invent a ref."
	props["ref"] = ref
	delete(props, "selector")
	schema["required"] = requiredWithRef(schema["required"])
	out, err := json.Marshal(schema)
	if err != nil {
		return params
	}
	return out
}

// requiredWithRef returns the required-property list with "ref" added (preserving any existing entries,
// e.g. browser_set_file_input's "files"). Now that a selector is not an option, an actuation must name a
// real ref.
func requiredWithRef(existing any) []any {
	out := []any{"ref"}
	if arr, ok := existing.([]any); ok {
		for _, v := range arr {
			if s, ok := v.(string); ok && s != "ref" {
				out = append(out, s)
			}
		}
	}
	return out
}
