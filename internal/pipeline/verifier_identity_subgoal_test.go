package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/session"
)

// RCA 2026-07-08 (Duncan prod recorded state): self-referential IDENTITY questions were
// derived as executive-state subgoals ("subgoal verified: Am I a human operator or a
// Roboticus agent?"), re-injected into [Working State], and scrambled the model's
// operator-vs-agent pronoun resolution. dropConversationalIdentityGoals (applied at the
// BuildVerificationContext convergence point) must drop them while keeping real tasks.
func TestDropConversationalIdentityGoals(t *testing.T) {
	in := []string{
		"Am I a human operator or a Roboticus agent",
		"Who am I",
		"List the files in /tmp",
		"What is the port",
	}
	got := dropConversationalIdentityGoals(in)
	for _, g := range got {
		if isConversationalIdentityGoal(g) {
			t.Errorf("identity subgoal survived the filter: %q", g)
		}
	}
	if len(got) != 2 {
		t.Errorf("dropConversationalIdentityGoals(%v) = %v, want 2 kept (the real tasks)", in, got)
	}
}

func TestIsConversationalIdentityGoal(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"Am I a human operator or a Roboticus agent", true},
		{"who am i", true},
		{"Who are you", true},
		{"how can i help you evolve today, Duncan", true},
		{"am i really the operator", true},
		// Over-filtering guards (swarm review): real tasks that merely start with "what am i" /
		// "am i" must NOT be filtered.
		{"what am i supposed to do", false},
		{"what am i building next", false},
		{"am i allowed to deploy to staging", false},
		{"read the config file", false},
		{"list files in /tmp", false},
		{"what is the port", false},
	} {
		if got := isConversationalIdentityGoal(tc.in); got != tc.want {
			t.Errorf("isConversationalIdentityGoal(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// TestBuildVerificationContext_FiltersIdentityFromTaskSubgoals is the swarm-review Path-A
// guard: subgoals from task synthesis / the decomposition gate reach the executive state via
// session.TaskSubgoals(), bypassing the fallback filter. The convergence-point filter in
// BuildVerificationContext must catch them too — filtering only verificationSubgoals missed this.
func TestBuildVerificationContext_FiltersIdentityFromTaskSubgoals(t *testing.T) {
	s := session.New("sess-identity", "agent-1", "Duncan")
	s.AddUserMessage("Am I a human operator or a Roboticus agent?")
	s.SetTaskVerificationHints("task", "simple", "execute_directly",
		[]string{"Am I a human operator or a Roboticus agent?", "List the files in /tmp"})

	ctx := BuildVerificationContext(s)
	for _, g := range ctx.Subgoals {
		if isConversationalIdentityGoal(g) {
			t.Fatalf("identity subgoal %q survived into the verification context (Path A bypass); Subgoals=%v", g, ctx.Subgoals)
		}
	}
	// The real task subgoal must survive (no over-filtering).
	kept := false
	for _, g := range ctx.Subgoals {
		if strings.Contains(strings.ToLower(g), "/tmp") {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("real task subgoal was dropped; ctx.Subgoals=%v", ctx.Subgoals)
	}
}

// Path B: with no task subgoals, the fallback derives subgoals from the user prompt; an
// identity question there must also be filtered at the convergence point.
func TestBuildVerificationContext_FiltersIdentityFromUserPromptFallback(t *testing.T) {
	s := session.New("sess-identity-fb", "agent-1", "Duncan")
	s.AddUserMessage("Who am I?")
	ctx := BuildVerificationContext(s)
	for _, g := range ctx.Subgoals {
		if isConversationalIdentityGoal(g) {
			t.Fatalf("identity subgoal %q survived via the user-prompt fallback; Subgoals=%v", g, ctx.Subgoals)
		}
	}
}
