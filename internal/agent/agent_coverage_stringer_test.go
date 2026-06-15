// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"testing"
)

func TestPlannedAction_String(t *testing.T) {
	cases := []struct {
		action PlannedAction
		want   string
	}{
		{ActionInfer, "infer"},
		{ActionDelegate, "delegate"},
		{ActionSkillExec, "skill_exec"},
		{ActionRetrieve, "retrieve"},
		{ActionEscalate, "escalate"},
		{ActionWait, "wait"},
		{ActionNormRetry, "normalization_retry"},
		{ActionSurfaceBlock, "return_blocker"},
		{PlannedAction(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.action.String(); got != tc.want {
			t.Errorf("PlannedAction(%d).String() = %q, want %q", int(tc.action), got, tc.want)
		}
	}
}

func TestGovernorDecision_String(t *testing.T) {
	cases := []struct {
		d    GovernorDecision
		want string
	}{
		{GovernorAllow, "allow"},
		{GovernorThrottle, "throttle"},
		{GovernorDeny, "deny"},
		{GovernorDecision(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.d.String(); got != tc.want {
			t.Errorf("GovernorDecision(%d).String() = %q, want %q", int(tc.d), got, tc.want)
		}
	}
}

func TestTaskPlannedAction_String(t *testing.T) {
	cases := []struct {
		a    TaskPlannedAction
		want string
	}{
		{ActionAnswerDirectly, "answer_directly"},
		{ActionContinueCentralized, "continue_centralized"},
		{ActionInspectMemory, "inspect_memory"},
		{ActionComposeSkill, "compose_skill"},
		{ActionComposeSubagent, "compose_subagent"},
		{ActionDelegateToSpecialist, "delegate_to_specialist"},
		{TaskActionReturnBlocker, "return_blocker"},
		{TaskActionNormalizationRetry, "normalization_retry"},
		{TaskPlannedAction(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.a.String(); got != tc.want {
			t.Errorf("TaskPlannedAction(%d).String() = %q, want %q", int(tc.a), got, tc.want)
		}
	}
}

func TestLoopState_String(t *testing.T) {
	cases := []struct {
		s    LoopState
		want string
	}{
		{StateThinking, "thinking"},
		{StateActing, "acting"},
		{StateObserving, "observing"},
		{StatePersisting, "persisting"},
		{StateReflecting, "reflecting"},
		{StateIdle, "idle"},
		{StateDone, "done"},
		{LoopState(99), "unknown(99)"},
	}
	for _, tc := range cases {
		if got := tc.s.String(); got != tc.want {
			t.Errorf("LoopState(%d).String() = %q, want %q", int(tc.s), got, tc.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Interview tests (all at 0%)
// ---------------------------------------------------------------------------
