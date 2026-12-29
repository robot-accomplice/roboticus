package agent

import (
	"strings"
	"testing"
)

// #24/#26: answer-fidelity shaping must reach the model on EVERY turn, in both contract tiers.
// Per shaping-over-guards the cure is generation-time steering, not a reactive output guard: the
// model is told to (a) not narrate internal tool-plumbing (request_tools/get_tool_list/catalog),
// (b) not name/invent tools it doesn't have, and (c) not confabulate framework rationale. This
// test encodes WHY — it fails if the shaping is dropped from either tier, which would let the
// tool-plumbing leak and invented-tool/rationale confabulation recur.
func TestBehavioralContract_CarriesAnswerFidelityShaping(t *testing.T) {
	for _, tier := range []int{0, 1, 2, 3} {
		c := buildBehavioralContract(tier)
		lower := strings.ToLower(c)
		if !strings.Contains(lower, "request_tools") || !strings.Contains(lower, "get_tool_list") {
			t.Errorf("tier %d: contract must steer against narrating tool-plumbing (request_tools/get_tool_list)", tier)
		}
		if !strings.Contains(lower, "never name a tool") && !strings.Contains(lower, "never invent") && !strings.Contains(lower, "don't actually have") {
			t.Errorf("tier %d: contract must steer against invented/unavailable tool names", tier)
		}
		if !strings.Contains(lower, "framework") && !strings.Contains(lower, "how the system works") && !strings.Contains(lower, "how you 'work'") {
			t.Errorf("tier %d: contract must steer against confabulated framework rationale", tier)
		}
		if !strings.Contains(lower, "per-turn") || !strings.Contains(lower, "permanent capability") {
			t.Errorf("tier %d: contract must clarify that loaded tools are a per-turn subset, not a permanent capability boundary (KOP-413)", tier)
		}
		if !strings.Contains(lower, "delegating") || !strings.Contains(lower, "subagent") {
			t.Errorf("tier %d: contract must forbid narrating delegation without invoking a delegation tool (KOP-413)", tier)
		}
	}
}
