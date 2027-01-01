// Code organization: part of package pipeline, companion to turn_policy_filter.go (~500-line cap).
// Keeps the offered tool set stable across turns of an active session so embedding-rank jitter
// or a mid-session conversational turn does not rewrite the tool preamble and clear the local
// model's KV prefix cache (GitHub #41).
package pipeline

import (
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
)

// stabilizeSessionToolDefs preserves the session's previously offered tools in their exact
// prior order when they remain allowed under the current policy, appending only newly required
// pins/floor tools (and, while under maxTools, newly ranked tools) at the tail.
//
// Fresh sessions (len(prev) == 0), read-only confined surfaces, focused-web-read turns, and
// explicitly widened retry surfaces (p.WidenedSurface) bypass stabilization so their stricter
// narrowing or recovery widening semantics apply verbatim.
func stabilizeSessionToolDefs(
	prev, ranked []llm.ToolDef,
	p turnpolicy.TurnEnvelopePolicy,
	pinSet map[string]struct{},
	readOnly bool,
) []llm.ToolDef {
	if len(prev) == 0 || readOnly || p.ToolProfile == turnpolicy.ToolProfileFocusedWebRead || p.WidenedSurface {
		return ranked
	}
	kept, _ := filterToolDefsForPolicy(prev, p, pinSet)
	if len(kept) == 0 {
		return ranked
	}
	present := make(map[string]struct{}, len(kept))
	for _, d := range kept {
		present[d.Function.Name] = struct{}{}
	}
	// Always append any pinned tool from the new ranking that was not yet on the surface.
	for _, d := range ranked {
		if _, ok := present[d.Function.Name]; ok {
			continue
		}
		if _, pinned := pinSet[d.Function.Name]; pinned {
			kept = append(kept, d)
			present[d.Function.Name] = struct{}{}
		}
	}
	// While still under MaxTools, opportunistically append newly ranked tools at the tail
	// without removing or reordering existing entries.
	if p.MaxTools > 0 && len(kept) < p.MaxTools {
		for _, d := range ranked {
			if len(kept) >= p.MaxTools {
				break
			}
			if _, ok := present[d.Function.Name]; ok {
				continue
			}
			kept = append(kept, d)
			present[d.Function.Name] = struct{}{}
		}
	}
	return kept
}
