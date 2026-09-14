package daemon

import "testing"

// The grader's verdict is the only thing standing between a wrong answer and a green gate, so how
// its output is READ matters as much as what it says.

// WHY AN UNPARSEABLE VERDICT IS AN ERROR, NOT A FALSE: returning "incorrect" when the GRADER
// malfunctioned blames the answer for the grader's failure and puts a clean field on the work list.
// A work list with invented entries stops being read.
func TestParseGradeVerdict_UnparseableIsAnErrorNotAFailedField(t *testing.T) {
	for _, raw := range []string{"", "I think it's fine actually", "{not json", "```\nno json here\n```"} {
		if _, err := parseGradeVerdict(raw); err == nil {
			t.Errorf("%q: an unreadable verdict must error, never grade the field as incorrect", raw)
		}
	}
}

func TestParseGradeVerdict_ReadsBareAndFencedJSON(t *testing.T) {
	for name, raw := range map[string]string{
		"bare":       `{"correct": true, "reason": "states purpose and range"}`,
		"fenced":     "```json\n{\"correct\": true, \"reason\": \"states purpose and range\"}\n```",
		"with prose": "Here is my verdict:\n{\"correct\": true, \"reason\": \"states purpose and range\"}\nThanks.",
	} {
		v, err := parseGradeVerdict(raw)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !v.Correct || v.Reason == "" {
			t.Errorf("%s: verdict = %+v, want correct with a reason", name, v)
		}
	}
}

// A false verdict must survive parsing as false, with its reason intact: the reason is what makes
// the miss actionable.
func TestParseGradeVerdict_KeepsTheReasonOnAFailure(t *testing.T) {
	v, err := parseGradeVerdict(`{"correct": false, "reason": "describes a different setting"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if v.Correct {
		t.Fatal("a false verdict must not parse as correct")
	}
	if v.Reason != "describes a different setting" {
		t.Errorf("reason = %q, want the grader's own words", v.Reason)
	}
}

// WHY THE BUILDER REFUSES A NON-LOCAL ROUTE, and refuses LOUDLY: this is hundreds of model calls
// over every configuration field. Silently returning nil seams would let the caller print a clean
// result for a sweep that never ran; a cloud route would bill the operator for maintenance work.
func TestBuildConfigExplainSeams_RefusesWithoutAConfigurationAndSaysWhy(t *testing.T) {
	_, err := BuildConfigExplainSeams(nil, nil, nil)
	if err == nil {
		t.Fatal("no configuration must be an error, not empty seams a caller reads as a clean run")
	}
}
