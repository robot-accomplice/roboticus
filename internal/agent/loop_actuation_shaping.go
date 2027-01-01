package agent

import (
	"context"
	"encoding/json"

	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/llm"
)

// enforceGroundedActuationRef makes a browser actuation on a web turn act on a REAL ref (2B of ref-space
// shaping). Phase 2A puts an enum of the live ref set on the actuation tools' `ref` parameter, which a
// grammar-honoring decoder obeys, but a native decoder that ignores param enums (observed: the bundled
// local model fabricating browser_click{ref:"submit_button"} at an apply form) does not. So when the
// PRIMARY decode emitted a browser actuation call whose `ref` is NOT in the live set, the ref-constrained
// decode (LittleLamb, whose grammar admits only the live refs, per argumentsConstraint) RE-PRODUCES the
// call grounded and replaces the fabricated one in place.
//
// This shapes the output via a grammar-enforcing decoder rather than rejecting the action with an error
// the model must react to next turn (the selector curb's shape): the tool call is (re)generated grounded,
// not merely refused. A primary-decode actuation call that already names a live ref is kept untouched (no
// wasted inference), and a turn with no actuation call / no live ref set is left entirely to the primary
// decode and the existing no-tool backstop. Fail-open: any router error leaves the primary call for the
// after-the-fact stale-ref recovery.
//
// Returns true when it changed resp.ToolCalls (replaced or dropped a fabricated actuation call).
func (l *Loop) enforceGroundedActuationRef(ctx context.Context, req *llm.Request, resp *llm.Response) bool {
	if l == nil || l.littleLamb == nil || l.browser == nil || req == nil || resp == nil {
		return false
	}
	refs := l.browser.CurrentRefs()
	if len(refs) == 0 {
		return false
	}
	idx := fabricatedActuationCallIndex(resp.ToolCalls, refs)
	if idx < 0 {
		return false // no actuation call, or the actuation call already names a live ref
	}
	// Readiness gate: while the bundled sidecar is loading, fail open (~2s health probe) rather than
	// stall on the router's timeout. The stale-ref recovery still catches the fabricated ref at execution.
	if llm.BundledChatSidecarLoading() {
		return false
	}
	fabricated := resp.ToolCalls[idx]
	convo := recentConversation(req)
	decision, tc, err := l.littleLamb.Route(ctx, convo, resp.Content, req.Tools)
	obs := llm.InferenceObserverFromContext(ctx)
	if err != nil {
		if obs != nil {
			obs.RecordEvent("actuation_ref_shaping_failed", "warning",
				"constrained actuation decode failed; left the fabricated ref to the after-the-fact recovery",
				"The ref-constrained decode could not run (sidecar error), so the fabricated-ref actuation was left for the stale-ref recovery to catch at execution instead of being re-grounded here.",
				map[string]any{"error": err.Error(), "fabricated_ref": extractRefArg(fabricated.Function.Arguments)},
			)
		}
		return false
	}
	if decision != littlelamb.DecisionToolCall {
		// The constrained decoder chose no tool. Do NOT execute invented refs: drop EVERY
		// fabricated actuation call in this batch while keeping valid sibling calls intact
		// (KOP-82: prevents batch confabulation where a model emits multiple invented refs).
		droppedCount := 0
		resp.ToolCalls, droppedCount = dropFabricatedActuationCalls(resp.ToolCalls, refs)
		if len(resp.ToolCalls) == 0 {
			resp.FinishReason = "stop" // no tool remains; loop_think preserves the draft answer
		}
		if obs != nil {
			obs.RecordEvent("actuation_ref_shaping_declined", "info",
				"constrained decode declined a tool for a fabricated-ref actuation; dropped invented calls",
				"The primary decode invented one or more refs and the constrained decoder chose no tool for this turn, so the framework dropped all fabricated actuations rather than clicking elements that do not exist. Valid sibling tool calls in the same response were preserved.",
				map[string]any{
					"fabricated_ref":  extractRefArg(fabricated.Function.Arguments),
					"dropped_count":   droppedCount,
					"remaining_calls": len(resp.ToolCalls),
				},
			)
		}
		return true
	}
	// Replace the first fabricated call in place with the grounded call, and drop any
	// remaining fabricated actuation calls in the same batch while keeping valid siblings intact.
	resp.ToolCalls[idx] = tc
	droppedExtra := 0
	resp.ToolCalls, droppedExtra = dropFabricatedActuationCalls(resp.ToolCalls, refs)
	resp.FinishReason = "tool_calls"
	if obs != nil {
		obs.RecordEvent("actuation_ref_shaped", "info",
			"replaced a fabricated-ref actuation with a ref-constrained call",
			"The primary decode named a ref that was not in the live read set (a fabrication the native decoder produced by ignoring the ref enum); the ref-constrained decode re-produced the actuation on a real ref and dropped any additional fabricated actuations in the same batch.",
			map[string]any{
				"fabricated_tool": fabricated.Function.Name,
				"fabricated_ref":  extractRefArg(fabricated.Function.Arguments),
				"grounded_tool":   tc.Function.Name,
				"grounded_args":   llBoundedSnippet(tc.Function.Arguments, 400),
				"dropped_extra":   droppedExtra,
			},
		)
	}
	return true
}

func dropFabricatedActuationCalls(calls []llm.ToolCall, refs []string) ([]llm.ToolCall, int) {
	live := make(map[string]struct{}, len(refs))
	for _, r := range refs {
		live[r] = struct{}{}
	}
	kept := make([]llm.ToolCall, 0, len(calls))
	dropped := 0
	for _, c := range calls {
		if browserRefActuationTools[c.Function.Name] {
			if ref := extractRefArg(c.Function.Arguments); ref != "" {
				if _, ok := live[ref]; !ok {
					dropped++
					continue
				}
			}
		}
		kept = append(kept, c)
	}
	return kept, dropped
}

// fabricatedActuationCallIndex returns the index of the first browser actuation tool call whose `ref`
// argument is present but NOT in the live ref set (a fabrication), or -1 when there is no actuation call,
// or every actuation call names a live ref, or the ref is absent (a missing ref is a different failure,
// left to the normal path).
func fabricatedActuationCallIndex(calls []llm.ToolCall, refs []string) int {
	live := make(map[string]struct{}, len(refs))
	for _, r := range refs {
		live[r] = struct{}{}
	}
	for i := range calls {
		if !browserRefActuationTools[calls[i].Function.Name] {
			continue
		}
		ref := extractRefArg(calls[i].Function.Arguments)
		if ref == "" {
			continue
		}
		if _, ok := live[ref]; !ok {
			return i
		}
	}
	return -1
}

// extractRefArg pulls the `ref` argument from a tool call's JSON arguments ("" if absent/unparseable).
func extractRefArg(arguments string) string {
	var a struct {
		Ref string `json:"ref"`
	}
	_ = json.Unmarshal([]byte(arguments), &a)
	return a.Ref
}
