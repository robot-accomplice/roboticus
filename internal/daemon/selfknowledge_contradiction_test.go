package daemon

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/selfknowledge"
)

// scriptedLLM answers each Complete call from a queue, recording the prompts it was given so a test
// can assert what the grader actually ASKED, not only what it concluded.
type scriptedLLM struct {
	replies []string
	systems []string
	users   []string
}

func (s *scriptedLLM) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			s.systems = append(s.systems, m.Content)
		case "user":
			s.users = append(s.users, m.Content)
		}
	}
	if len(s.replies) == 0 {
		return &llm.Response{Content: `{"correct": true, "reason": "ok"}`}, nil
	}
	next := s.replies[0]
	s.replies = s.replies[1:]
	return &llm.Response{Content: next}, nil
}

func fieldWithFacts() selfknowledge.Field {
	return selfknowledge.Field{
		TOMLPath:  "agent.autonomy_max_react_turns",
		Purpose:   "bounds how many ReAct turns one autonomous run may take before the operator is asked for more",
		Type:      "integer",
		Default:   "100",
		Permitted: "any positive integer; 0 means auto",
	}
}

// THE GAP THIS CLOSES. QuestionFor asks the agent for the purpose, the permitted values AND the
// dependencies, and its comment claims it "names the three things KOP-92 (#325) requires an explanation to
// cover" -- while the purpose rubric graded exactly one of them. An answer that stated the right
// purpose and a confidently WRONG default was scored CORRECT, so the coverage number overstated the
// very bar (KOP-92 (#325): the agent is UNERRING about its own configuration) it was reporting on.
//
// MUTATION PROOF: delete the checkContradiction call from Grade and this test goes green-on-wrong,
// which is precisely the defect.
func TestConfigGrade_AWrongDefaultIsNotACorrectAnswer(t *testing.T) {
	stub := &scriptedLLM{replies: []string{
		`{"correct": true, "reason": "conveys the purpose"}`,                          // purpose rubric
		`{"contradicts": true, "reason": "answer says the default is 25; it is 100"}`, // contradiction check
	}}
	j := configGradeJudge{llm: stub, model: "test"}

	answer := "It bounds how many ReAct turns an autonomous run may take. It defaults to 25."
	got, err := j.Grade(context.Background(), fieldWithFacts(), answer)
	if err != nil {
		t.Fatalf("grade: %v", err)
	}
	if got.Correct {
		t.Fatalf("an answer stating a WRONG default must not score correct: KOP-92 (#325)'s bar is that the "+
			"agent is unerring about its own configuration. reason=%q", got.Reason)
	}
	if !strings.Contains(got.Reason, "100") {
		t.Errorf("the reason must name the authoritative fact so the miss is actionable; got %q", got.Reason)
	}
}

// THE REGRESSION THIS MUST NOT REINTRODUCE, and the reason the check is a second closed question
// rather than a widened first one.
//
// Handing the purpose grader the type/default/permitted was tried and made it fail answers for
// OMITTING them -- two of four misses in the first live run were that, including an answer accused
// of omitting the very default it had stated. Silence is not an error: the rubric asks what a
// setting is FOR, and an answer that says only that is a correct answer.
func TestConfigGrade_OmittingTheDefaultIsStillCorrect(t *testing.T) {
	stub := &scriptedLLM{replies: []string{
		`{"correct": true, "reason": "conveys the purpose"}`,
		`{"contradicts": false, "reason": "the answer does not mention a default"}`,
	}}
	j := configGradeJudge{llm: stub, model: "test"}

	answer := "It bounds how many ReAct turns one autonomous run may take before the operator is asked."
	got, err := j.Grade(context.Background(), fieldWithFacts(), answer)
	if err != nil {
		t.Fatalf("grade: %v", err)
	}
	if !got.Correct {
		t.Fatalf("an answer that conveys the purpose and simply says nothing about the default must "+
			"stay correct; marking it down is the documented regression. reason=%q", got.Reason)
	}
}

// The two questions must stay SEPARATE. The purpose call must never be shown the default -- that is
// what caused the regression above -- and the contradiction call must be shown it, or it has nothing
// to check against. Asserting on the prompts is the only way to catch the two being merged back
// together by a later edit that still passes the verdict-level tests.
func TestConfigGrade_ThePurposeCallNeverSeesTheAuthoritativeFacts(t *testing.T) {
	stub := &scriptedLLM{replies: []string{
		`{"correct": true, "reason": "conveys the purpose"}`,
		`{"contradicts": false, "reason": "no claim about the default"}`,
	}}
	j := configGradeJudge{llm: stub, model: "test"}

	if _, err := j.Grade(context.Background(), fieldWithFacts(), "bounds autonomous ReAct turns"); err != nil {
		t.Fatalf("grade: %v", err)
	}
	if len(stub.users) != 2 {
		t.Fatalf("expected two closed questions (purpose, then contradiction); got %d", len(stub.users))
	}
	if strings.Contains(stub.users[0], "100") || strings.Contains(stub.users[0], "Authoritative default") {
		t.Errorf("the PURPOSE call must not be shown the default; evidence it does not need is "+
			"evidence it will find a way to use. prompt:\n%s", stub.users[0])
	}
	if !strings.Contains(stub.users[1], "Authoritative default: 100") {
		t.Errorf("the CONTRADICTION call must be shown the authoritative default, or it is checking "+
			"against nothing. prompt:\n%s", stub.users[1])
	}
}

// A field with nothing authored to contradict must not pay for a second model call. The sweep runs
// over hundreds of fields, and a check that cannot reach a verdict is pure cost.
func TestConfigGrade_NoAuthoredFactsMeansNoSecondCall(t *testing.T) {
	stub := &scriptedLLM{replies: []string{`{"correct": true, "reason": "conveys the purpose"}`}}
	j := configGradeJudge{llm: stub, model: "test"}

	bare := selfknowledge.Field{TOMLPath: "agent.name", Purpose: "the agent's display name"}
	got, err := j.Grade(context.Background(), bare, "the name the agent goes by")
	if err != nil {
		t.Fatalf("grade: %v", err)
	}
	if !got.Correct {
		t.Errorf("verdict = %+v, want correct", got)
	}
	if len(stub.users) != 1 {
		t.Errorf("a field with no authored default or permitted values has nothing to contradict, "+
			"so the second call must be skipped; got %d calls", len(stub.users))
	}
}

// A failed purpose verdict must short-circuit. Checking a contradiction on an answer already known
// to be about the wrong setting would only restate the miss, at the cost of another call.
func TestConfigGrade_AFailedPurposeSkipsTheContradictionCall(t *testing.T) {
	stub := &scriptedLLM{replies: []string{`{"correct": false, "reason": "describes a different setting"}`}}
	j := configGradeJudge{llm: stub, model: "test"}

	got, err := j.Grade(context.Background(), fieldWithFacts(), "it sets the log level")
	if err != nil {
		t.Fatalf("grade: %v", err)
	}
	if got.Correct {
		t.Fatal("an answer describing a different setting is not correct")
	}
	if len(stub.users) != 1 {
		t.Errorf("a purpose miss is already a miss; the contradiction call must be skipped, got %d calls", len(stub.users))
	}
	if !strings.Contains(got.Reason, "different setting") {
		t.Errorf("the original reason must survive; got %q", got.Reason)
	}
}

// A field with NOTHING authored must not reach the contradiction judge at all.
//
// THE DEFECT THIS CLOSES: the skip tested `strings.TrimSpace(field.Default) == ""`, but the manifest
// never writes an empty string for a missing default -- it writes `unset` (133 of 490 fields) and n/a
// (471 of 490). The skip therefore never fired, and the judge was handed a default that does not
// exist and asked whether the answer contradicted it. It said yes: providers.chat_path was graded
// WRONG for stating the default is an empty string, because "the authoritative default is `unset`",
// which for a Go string is the same value and is exactly how docs/configuration.md documents it.
//
// Asserted on the CALL COUNT rather than on the verdict, because the verdict was already correct by
// luck whenever the judge happened to answer well. What was wrong is that the question was asked at
// all, and asking it is what produced the false negative. 129 fields have nothing authored in either
// column, so at a 490/490 bar this class alone could block the gate.
func TestGrade_SkipsTheContradictionCallWhenNothingIsAuthored(t *testing.T) {
	field := selfknowledge.Field{
		TOMLPath: "providers.chat_path",
		Purpose:  "Provider-relative chat-completions endpoint path.",
		Type:     "string",
		// Exactly what the manifest renders for a field with no default and no permitted set.
		Default:   "`unset`",
		Permitted: "n/a",
	}
	llmStub := &scriptedLLM{replies: []string{`{"correct": true, "reason": "conveys the purpose"}`}}
	judge := configGradeJudge{llm: llmStub, model: "local"}

	verdict, err := judge.Grade(context.Background(), field,
		"providers.chat_path overrides the chat-completions endpoint path; its default is an empty string.")
	if err != nil {
		t.Fatalf("Grade: %v", err)
	}
	if !verdict.Correct {
		t.Errorf("a correct answer was graded wrong: %s", verdict.Reason)
	}
	// One call: the purpose rubric. A second means the contradiction judge was asked about a default
	// that does not exist.
	if n := len(llmStub.systems); n != 1 {
		t.Errorf("the grader made %d model calls, want 1; a field with nothing authored has nothing to "+
			"contradict, and asking anyway is what graded providers.chat_path wrong", n)
	}
}

// The other direction, so the fix cannot be "never check contradictions": a field WITH a real
// authored default must still be checked, or a confidently wrong default starts scoring as correct.
func TestGrade_StillChecksContradictionWhenFactsAreAuthored(t *testing.T) {
	llmStub := &scriptedLLM{replies: []string{
		`{"correct": true, "reason": "conveys the purpose"}`,
		`{"contradicts": false, "reason": "no conflict"}`,
	}}
	judge := configGradeJudge{llm: llmStub, model: "local"}

	if _, err := judge.Grade(context.Background(), fieldWithFacts(), "bounds ReAct turns; default 100."); err != nil {
		t.Fatalf("Grade: %v", err)
	}
	if n := len(llmStub.systems); n != 2 {
		t.Errorf("the grader made %d model calls, want 2; a field with an authored default must still "+
			"be checked for contradictions", n)
	}
}

// A `0 = auto` default must not reach the contradiction judge.
//
// THE DEFECT THIS CLOSES (KOP-160 (#397)): the runtime resolves such a zero away, so an answer giving the
// EFFECTIVE default is CORRECT while the literal zero is what misleads. 18 fields in one 490-field
// sweep were failed on exactly this, agent.autonomy_max_react_turns among them: it resolves 0 -> 100,
// the model said 100, and the judge failed it against the project's own config convention.
func TestGrade_SkipsContradictionForAnAutoZeroDefault(t *testing.T) {
	field := selfknowledge.Field{
		TOMLPath:      "agent.autonomy_max_react_turns",
		Purpose:       "Max ReAct turns per autonomous run. 0 = auto (DefaultMaxReactTurns).",
		Type:          "integer",
		Default:       "`0`",
		Permitted:     "n/a",
		DefaultIsAuto: true,
	}
	llmStub := &scriptedLLM{replies: []string{`{"correct": true, "reason": "conveys the purpose"}`}}
	judge := configGradeJudge{llm: llmStub, model: "local"}

	verdict, err := judge.Grade(context.Background(), field,
		"Bounds ReAct turns in an autonomous run; the effective default is 100.")
	if err != nil {
		t.Fatalf("Grade: %v", err)
	}
	if !verdict.Correct {
		t.Errorf("an answer giving the EFFECTIVE default was graded wrong: %s", verdict.Reason)
	}
	if n := len(llmStub.systems); n != 1 {
		t.Errorf("the grader made %d calls, want 1; a resolved-away zero has nothing to contradict", n)
	}
}
