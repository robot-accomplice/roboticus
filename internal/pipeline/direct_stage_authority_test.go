package pipeline

import (
	"testing"

	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// Every direct short-circuit stage that MUTATES must be gated by the same authority rule the
// model path gets. Eleven stages reach real effects without traversing the policy engine; one
// (stageSkillFirst) threads authority, ten did not.
//
// The worst was stageSchedulerDirectMutation: it creates a PERSISTENT cron job straight from
// inbound message text, with no authority, policy or approval check -- `grep -c
// "Authority|secClaim|policy"` over that file returned 0. So an External sender, including the
// deliberately pinned-External ambient microphone turn, was escalated into a recurring
// AuthoritySelfGenerated turn whose payload they authored and whose output returns to their
// own channel. The model-driven equivalent IS gated: CronTool.Risk() is RiskCaution, and
// authorityRule denies RiskCaution below AuthorityPeer.
//
// daemon_build.go states an ambient listen turn cannot clear the RiskDangerous floor because
// PresetListen pins it External. This stage bridged exactly that line.
//
// The table below is the gate. A new direct stage must classify itself here or the
// enumeration test fails: that is what makes this a class fix rather than a patch on the one
// stage the premortem happened to find.
func TestDirectStagesDeclareTheirEffectRisk(t *testing.T) {
	for _, s := range directStages() {
		if s.name == "" || s.fn == nil {
			t.Fatalf("direct stage table has an unnamed or nil entry: %+v", s)
		}
	}
	if len(directStages()) < 12 {
		t.Fatalf("expected every direct stage to be registered; got %d", len(directStages()))
	}
}

// The table IS the dispatcher now, so its order is the dispatch order. These stages
// short-circuit -- first matching trigger answers the turn -- and an earlier draft grouped
// mutating stages first, which was tidier and silently changed which stage wins for a given
// input. Pinned positionally so a future tidy-up cannot do it quietly.
// The RISK CLASSIFICATION is the gate. Pinning names and order does not pin it: an earlier
// version of this file did both, and downgrading scheduler_direct_mutation to RiskSafe --
// re-opening the exact dealbreaker -- passed every test here. A classification nothing checks
// is a gate that always allows.
func TestMutatingDirectStagesAreClassifiedAsSuchS(t *testing.T) {
	// Stages that reach persistence, the scheduler or the filesystem. Each MUST require at
	// least Peer, which is what keeps an External sender (and the pinned-External ambient
	// microphone turn) out of them.
	mutating := map[string]bool{
		"skill_first": true, "scheduler_direct_mutation": true, "tool_action_direct": true,
		"artifact_write_direct": true, "memory_intake_direct": true,
	}
	seen := map[string]bool{}
	for _, s := range directStages() {
		if !mutating[s.name] {
			continue
		}
		seen[s.name] = true
		if directStageAuthorized(core.AuthorityExternal, s.risk) {
			t.Errorf("BLOCKER (authority bypass): direct stage %q MUTATES but its declared "+
				"risk %v admits AuthorityExternal. An unallowlisted sender, or the ambient "+
				"microphone turn that is pinned External on purpose, reaches this effect "+
				"without traversing the policy engine.", s.name, s.risk)
		}
	}
	for name := range mutating {
		if !seen[name] {
			t.Errorf("mutating stage %q is no longer in the table; if it was renamed, update "+
				"this list, and if it was removed, say so here", name)
		}
	}
}

func TestDirectStageOrderIsPinned(t *testing.T) {
	want := []string{
		"skill_first", "scheduler_direct_mutation", "tool_action_direct",
		"filesystem_count_direct", "artifact_blocked_destination_direct",
		"artifact_write_direct", "file_existence_direct", "filesystem_listing_direct",
		"memory_intake_direct", "filesystem_distribution_direct",
		"architecture_inspection_direct", "shortcut",
	}
	got := directStages()
	if len(got) != len(want) {
		t.Fatalf("stage count changed: got %d, want %d. If a stage was added, place it at its "+
			"real dispatch position and add it here.", len(got), len(want))
	}
	for i := range want {
		if got[i].name != want[i] {
			t.Errorf("dispatch order changed at %d: got %q, want %q", i, got[i].name, want[i])
		}
	}
}

// The authority rule this mirrors is engine_rules.go: RiskCaution requires Peer or higher.
func TestDirectStageAuthorityMirrorsThePolicyEngine(t *testing.T) {
	cases := []struct {
		authority core.AuthorityLevel
		risk      tools.RiskLevel
		allowed   bool
	}{
		{core.AuthorityExternal, tools.RiskCaution, false}, // the ambient-mic / unallowlisted sender
		{core.AuthorityPeer, tools.RiskCaution, true},
		{core.AuthoritySelfGenerated, tools.RiskCaution, true},
		{core.AuthorityExternal, tools.RiskSafe, true}, // reads stay open
		{core.AuthorityPeer, tools.RiskDangerous, false},
		{core.AuthoritySelfGenerated, tools.RiskDangerous, true},
	}
	for _, c := range cases {
		if got := directStageAuthorized(c.authority, c.risk); got != c.allowed {
			t.Errorf("BLOCKER (authority bypass): authority=%v risk=%v allowed=%v, want %v",
				c.authority, c.risk, got, c.allowed)
		}
	}
}

// A read-only turn (such as an autonomous agency observe/summarize/diagnose run with
// AuthoritySelfGenerated and ReadOnlyToolSurface=true) must never execute mutating
// direct stages (#451). Read-only (RiskSafe) direct stages remain allowed.
func TestDirectStages_ReadOnlySurfaceBlocksAllMutatingStages(t *testing.T) {
	authorities := []core.AuthorityLevel{
		core.AuthorityExternal,
		core.AuthorityPeer,
		core.AuthoritySelfGenerated,
		core.AuthorityOperator,
	}
	for _, auth := range authorities {
		claim := core.SecurityClaim{Channel: "api", Authority: auth}
		for _, stage := range directStages() {
			dec := evaluateDirectStage(&claim, stage.risk, true)
			if stage.risk > tools.RiskSafe {
				if !dec.Denied() {
					t.Errorf("BLOCKER (read-only bypass): mutating direct stage %q (risk=%v) allowed on ReadOnlyToolSurface at authority=%v",
						stage.name, stage.risk, auth)
				}
				if dec.Rule != "read_only_surface" {
					t.Errorf("stage %q denied by rule %q, want %q", stage.name, dec.Rule, "read_only_surface")
				}
			} else if !dec.Allowed {
				t.Errorf("RiskSafe direct stage %q was unexpectedly blocked on ReadOnlyToolSurface at authority=%v: %+v",
					stage.name, auth, dec)
			}
		}
	}
}

// Exhaustive parity check: evaluateDirectStage and policy.EvaluateAuthority must agree
// for every (AuthorityLevel, RiskLevel) pair when the sender is allowed to instruct the EA.
func TestDirectStageAuthority_ExhaustivePolicyParity(t *testing.T) {
	authorities := []core.AuthorityLevel{
		core.AuthorityExternal,
		core.AuthorityPeer,
		core.AuthoritySelfGenerated,
		core.AuthorityOperator,
	}
	risks := []tools.RiskLevel{
		tools.RiskSafe,
		tools.RiskCaution,
		tools.RiskDangerous,
		tools.RiskForbidden,
	}
	for _, auth := range authorities {
		claim := core.SecurityClaim{Channel: "api", Authority: auth}
		for _, risk := range risks {
			want := policy.EvaluateAuthority(auth, risk)
			got := evaluateDirectStage(&claim, risk, false)
			if got.Allowed != want.Allowed || got.Rule != want.Rule {
				t.Errorf("parity mismatch for authority=%v risk=%v: direct=%+v policy=%+v",
					auth, risk, got, want)
			}
		}
	}
}
