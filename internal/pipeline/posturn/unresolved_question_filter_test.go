package posturn

import "testing"

// TestIsCapturableUnresolvedQuestion pins the P2 fix: the autonomy loop should not
// record polite declines, acknowledgments, or bare internal IDs as "unresolved
// questions" and then autonomously inspect them every tick. Recorded prod
// over-captures: "thanks, but I don't need that", "working_memory:<hash>".
func TestIsCapturableUnresolvedQuestion(t *testing.T) {
	notQuestions := []string{
		"thanks, but I don't need that",
		"no thanks",
		"never mind",
		"all set",
		"working_memory:cbb0f80b2b1ba1d185bb6c51429fbc02",
		"session:8faa17de3b475d7aa22e3283862f00ca",
		"",
		// Trivial acknowledgements / closures (whole-utterance filler) — the prod
		// junk: "unresolved: sure" re-opened every agency tick.
		"sure",
		"ok",
		"ok thanks",
		"sounds good",
		"got it",
		"yes",
		"will do",
		"perfect, thanks",
		// Bare timestamp / date stubs (perception artifacts, not questions).
		"2026-06-24T10:30:00Z",
		"2026-06-24",
		"10:30 am",
		// Metadata key-value stubs and system/deploy/agency notices (Round 6).
		"created_at:2026-12-29 21:42:19",
		"updated_at:2026-12-29 21:42:19",
		"System notice: Redeployed kopos-engine develop",
		"[Deploy notice] Redeployed kopos-engine develop",
		"[Delegated to agency] Autonomous agency action",
	}
	for _, s := range notQuestions {
		if isCapturableUnresolvedQuestion(s) {
			t.Errorf("must NOT capture %q as an unresolved question", s)
		}
	}
	realQuestions := []string{
		"which failover route still needs verification",
		"identify the missing wallet configuration value",
		"confirm whether the migration completed",
		// Substance-bearing goals that merely CONTAIN a filler token / a time —
		// must survive (whole-utterance match, not substring).
		"make sure the vendor invoice is paid",
		"schedule the digest for 10:30 am",
	}
	for _, s := range realQuestions {
		if !isCapturableUnresolvedQuestion(s) {
			t.Errorf("must capture genuine open subgoal %q", s)
		}
	}
}
