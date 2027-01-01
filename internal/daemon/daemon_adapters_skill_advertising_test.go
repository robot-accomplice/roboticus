package daemon

import (
	"testing"

	"roboticus/internal/session"
)

// TestSkillNamesForPrompt_AdvertisesOnlyWhatTheSurfaceCanDispatch is the coherence property.
//
// The prompt listed every skill in the inventory under "## Active Skills" on every surface, and
// the capability snapshot repeated the claim as "Active skills (N)". But SkillFirstEnabled is true
// for PresetChannel alone, and the ONLY writer of SkillGuidance is the skill-first stage. So on the
// dashboard, API, CLI, TUI, voice, streaming and cron surfaces no skill could ever be dispatched or
// its body injected. skill_steering_injected has ZERO rows in recorded production history, while 32
// skills were advertised on every turn.
//
// That is not merely wasted prefix. It makes the agent wrong about its own capabilities, which is
// the one subject it must be unerring on, and invites it to promise a skill it cannot apply.
func TestSkillNamesForPrompt_AdvertisesOnlyWhatTheSurfaceCanDispatch(t *testing.T) {
	names := func() []string { return []string{"alpha", "beta", "gamma"} }

	dispatchable := session.New("s-yes", "a", "Bot")
	dispatchable.SetSkillsDispatchable(true)
	if got := skillNamesForPrompt(dispatchable, names); len(got) != 3 {
		t.Errorf("a surface that CAN dispatch skills must advertise them; got %v", got)
	}

	inert := session.New("s-no", "a", "Bot")
	inert.SetSkillsDispatchable(false)
	if got := skillNamesForPrompt(inert, names); len(got) != 0 {
		t.Errorf("a surface where skill-first is disabled must advertise NO active skills, "+
			"or the agent is told it has capabilities nothing can apply; got %v", got)
	}
}

// Nil-safety: an unwired provider or session advertises nothing rather than panicking, because the
// honest answer to "which skills are active" when we cannot tell is none.
func TestSkillNamesForPrompt_NilSafe(t *testing.T) {
	if got := skillNamesForPrompt(nil, func() []string { return []string{"a"} }); got != nil {
		t.Errorf("nil session must advertise nothing, got %v", got)
	}
	s := session.New("s", "a", "Bot")
	s.SetSkillsDispatchable(true)
	if got := skillNamesForPrompt(s, nil); got != nil {
		t.Errorf("nil provider must advertise nothing, got %v", got)
	}
}
