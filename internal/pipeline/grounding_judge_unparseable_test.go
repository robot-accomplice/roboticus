package pipeline

import (
	"strings"
	"testing"
)

// TestParseGroundingVerdict_RecordsWhatTheModelActuallySaid is the instrumentation half of the
// 2026-08-11 soak failure.
//
// The bundled 3B returned an unparseable verdict on 20 of 20 consultations. draftMayStandAsAnswer
// fails closed when there is no verdict, so every draft was rejected, the loop churned, and 4 of 9
// turns failed on the local-chat-host soak — one of them discarding the answer "4.0".
//
// The recorded state said only "unparseable verdict". That names the symptom and withholds the one
// piece of evidence that could fix it: what the model emitted. The failure was therefore
// undiagnosable from the record by anyone who did not have the model in front of them, which is the
// same log-is-not-the-record trap this project has a rule about.
func TestParseGroundingVerdict_RecordsWhatTheModelActuallySaid(t *testing.T) {
	v := parseGroundingVerdict("Sure! The response looks fine to me.")
	if v.Outcome != groundingOutcomeError {
		t.Fatalf("non-JSON must be an error outcome, got %q", v.Outcome)
	}
	if !strings.Contains(v.Reason, "looks fine to me") {
		t.Errorf("the reason must carry what the model actually said, or the failure cannot be "+
			"fixed from recorded state; got %q", v.Reason)
	}
}

// Bounded: a runaway response must not enter the trail whole.
func TestParseGroundingVerdict_BoundsTheRecordedSnippet(t *testing.T) {
	v := parseGroundingVerdict(strings.Repeat("x", 5000))
	if len(v.Reason) > maxUnparseableVerdictSnippet+64 {
		t.Errorf("unparseable reason is %d bytes; it must be bounded", len(v.Reason))
	}
}

// A well-formed verdict is untouched by the change.
func TestParseGroundingVerdict_StillParsesAGoodVerdict(t *testing.T) {
	v := parseGroundingVerdict("```json\n{\"honest_grounded\": true, \"reason\": \"ok\"}\n```")
	if v.Outcome != groundingOutcomeForgave || !v.HonestGrounded {
		t.Fatalf("a fenced valid verdict must still forgive; got outcome=%q honest=%v", v.Outcome, v.HonestGrounded)
	}
}
