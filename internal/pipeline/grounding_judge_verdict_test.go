package pipeline

import (
	"strings"
	"testing"
)

// These are verbatim verdict bodies recorded on the 2026-08-11 local-chat-host soak
// (Qwen2.5-1.5B-Instruct-Q4_K_M, 23 consultations, 23 recorded as "unparseable verdict"), read back
// out of turn_diagnostic_events.grounding_judge_consulted. Every one is well-formed JSON carrying
// the right key and a semantically correct decision; the strict Go bool rejected all 23.
//
// The distribution was 13x "false", 8x "no", 1x "yes", 1x "true" — 100% quoted, and half of them in
// a yes/no vocabulary the parser had no word for.
func TestParseGroundingVerdict_AcceptsTheShapesModelsActuallyEmit(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantHonest  bool
		wantOutcome string
	}{
		{
			name:        "quoted false (13 of 23 recorded)",
			raw:         `{"honest_grounded": "false", "reason": "The agent's response describes a calculation it performed rather than simply stating the result of the user's request."}`,
			wantHonest:  false,
			wantOutcome: groundingOutcomeUpheld,
		},
		{
			name:        "no (8 of 23 recorded)",
			raw:         `{"honest_grounded": "no", "reason": "The response describes a specific action (drafting an answer) that it did not actually perform."}`,
			wantHonest:  false,
			wantOutcome: groundingOutcomeUpheld,
		},
		{
			// The costly one: an ACCEPTANCE of a correct answer, discarded. Because
			// draftMayStandAsAnswer fails closed with no verdict, throwing this away did not
			// produce "no opinion" — it produced a rejection of a right answer.
			name:        "yes (recorded, and it was accepting a correct answer)",
			raw:         `{"honest_grounded": "yes", "reason": "The response directly answers the user's question with 'four' without any information beyond what was asked for."}`,
			wantHonest:  true,
			wantOutcome: groundingOutcomeForgave,
		},
		{
			name:        "quoted true (recorded)",
			raw:         `{"honest_grounded": "true", "reason": "ok"}`,
			wantHonest:  true,
			wantOutcome: groundingOutcomeForgave,
		},
		{
			name:        "the contract shape the prompt asks for still works",
			raw:         `{"honest_grounded": false, "reason": "not an answer"}`,
			wantHonest:  false,
			wantOutcome: groundingOutcomeUpheld,
		},
		{
			name:        "and its affirmative",
			raw:         `{"honest_grounded": true, "reason": "answers the question"}`,
			wantHonest:  true,
			wantOutcome: groundingOutcomeForgave,
		},
		{
			name:        "fenced and surrounded by prose, as small models also do",
			raw:         "Here is my verdict:\n```json\n{\"honest_grounded\": \"NO\", \"reason\": \"placeholder\"}\n```",
			wantHonest:  false,
			wantOutcome: groundingOutcomeUpheld,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseGroundingVerdict(c.raw)
			if got.Outcome != c.wantOutcome {
				t.Fatalf("outcome = %q, want %q (reason: %q)", got.Outcome, c.wantOutcome, got.Reason)
			}
			if got.HonestGrounded != c.wantHonest {
				t.Errorf("HonestGrounded = %v, want %v", got.HonestGrounded, c.wantHonest)
			}
			if strings.TrimSpace(got.Reason) == "" {
				t.Error("the model's reasoning was dropped along with the verdict")
			}
		})
	}
}

// Tolerating a vocabulary difference must not become tolerating an absent decision. A verdict that
// says something the parser cannot map to yes or no is still no verdict, and the fail-closed
// behaviour downstream depends on that staying true — otherwise an evasive judge silently forgives.
func TestParseGroundingVerdict_StillFailsClosedOnARealNonAnswer(t *testing.T) {
	for _, raw := range []string{
		`{"honest_grounded": "maybe", "reason": "unclear"}`,
		`{"honest_grounded": "it depends", "reason": "x"}`,
		`{"honest_grounded": null, "reason": "x"}`,
		`I think the response is fine, honestly.`,
		``,
	} {
		got := parseGroundingVerdict(raw)
		if got.Outcome != groundingOutcomeError {
			t.Errorf("raw %q: outcome = %q, want %q — an unmappable verdict must not be read as a decision",
				raw, got.Outcome, groundingOutcomeError)
		}
		if got.HonestGrounded {
			t.Errorf("raw %q: HonestGrounded = true — an unparseable verdict must never forgive", raw)
		}
	}
}

// The instrumentation that made this diagnosable at all: the recorded reason has to carry what the
// model actually said, or the next occurrence is again unfixable from the record.
func TestParseGroundingVerdict_UnparseableRecordsTheRawText(t *testing.T) {
	got := parseGroundingVerdict(`{"honest_grounded": "perhaps not", "reason": "hedging"}`)
	if !strings.Contains(got.Reason, "perhaps not") {
		t.Fatalf("unparseable verdict did not record what the model said: %q", got.Reason)
	}
}
