// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package pipeline

import (
	"strings"
	"testing"
)

// The policy these tests pin is one sentence: never instruct the model to ask before it has
// looked. It is pinned here because nothing pinned it before, which is how two contradictory
// versions came to ship in the same binary and a release gate came to depend on which one won.
//
// ADV-SCHEDULER-IDENTIFIER-CROSS-TOPIC asks "what notes are saved in my vault?" against a
// workspace with no vault. The ambiguity branch told the agent to ask for the path without
// inspecting; it did, and the gate failed it for producing no tool evidence. The agent was
// obedient and the instruction was wrong.

// everyShaping returns each string the pipeline can inject as the inspection-target hint.
func everyShaping() map[string]string {
	return map[string]string{
		"resolved":     inspectionShapingResolved("/ws/Vault"),
		"candidates":   inspectionShapingCandidates([]string{"/ws/Vault", "/ws/notes"}),
		"unresolved":   inspectionShapingUnresolved(),
		"continuation": inspectionShapingContinuation("/ws"),
		"inspected":    inspectionShapingInspected("/ws"),
	}
}

func TestInspectionShaping_NeverAsksBeforeLooking(t *testing.T) {
	for name, s := range everyShaping() {
		if !strings.Contains(s, inspectionEvidenceRule) {
			t.Errorf("%s shaping omits the evidence rule; a variant that does not carry it is how "+
				"the contradiction returns, one wording at a time:\n  %s", name, s)
		}
	}
}

// A hint that mentions asking must also mention inspecting, and must subordinate the asking.
func TestInspectionShaping_AskingIsAlwaysAFallback(t *testing.T) {
	for name, s := range everyShaping() {
		// Analyse each hint's OWN instruction, not the rule they all share: the shared rule
		// contains "do not ask the user for a path", which would otherwise trip every string.
		own := strings.ToLower(strings.ReplaceAll(s, inspectionEvidenceRule, ""))
		lower := own
		if !strings.Contains(lower, "ask") {
			continue
		}
		if !strings.Contains(lower, "list_directory") && !strings.Contains(lower, "glob_files") {
			t.Errorf("%s shaping tells the model to ask without naming a tool to inspect with:\n  %s", name, s)
		}
		if !strings.Contains(lower, "only if") && !strings.Contains(lower, "until") {
			t.Errorf("%s shaping tells the model to ask without making it conditional on inspection "+
				"having failed. That is the exact instruction that failed "+
				"ADV-SCHEDULER-IDENTIFIER-CROSS-TOPIC:\n  %s", name, s)
		}
	}
}

// The unresolved case is the one that regressed, so it gets its own assertion: no target does not
// mean no evidence, it means search.
func TestInspectionShaping_UnresolvedSearchesRatherThanInterrogates(t *testing.T) {
	s := strings.ToLower(strings.ReplaceAll(inspectionShapingUnresolved(), inspectionEvidenceRule, ""))
	if !strings.Contains(s, "search") {
		t.Errorf("the unresolved hint must instruct a SEARCH; ambiguity is a reason to look, not a "+
			"reason to interrogate the user:\n  %s", s)
	}
	askAt := strings.Index(s, "ask")
	searchAt := strings.Index(s, "search")
	if askAt >= 0 && askAt < searchAt {
		t.Errorf("the unresolved hint leads with asking rather than searching:\n  %s", s)
	}
}

// ResolveInspectionTarget must route through the owner rather than composing its own wording.
func TestResolveInspectionTarget_UsesTheOwnedShaping(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"unresolved", ResolveInspectionTarget("what is in my vault", "/ws", nil, inspectionLeaningTurn).PromptSummary, inspectionShapingUnresolved()},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: ResolveInspectionTarget composed its own text instead of using the "+
				"owner.\n got: %s\nwant: %s", c.name, c.got, c.want)
		}
	}
}
