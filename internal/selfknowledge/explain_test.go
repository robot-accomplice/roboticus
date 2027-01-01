package selfknowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The bookkeeping around a graded sweep is where a capability claim gets quietly inflated: a
// sampled run reported as full coverage, an unreachable judge counted as a pass, a miss reported
// as a number with no answer attached. All of that is arithmetic, so all of it is tested here
// against fakes. The judgment itself is the model's, and is exercised live by the release sweep.

type fakeAnswerer struct {
	answers map[string]string
	err     error
}

func (f fakeAnswerer) Answer(_ context.Context, field Field, _ string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.answers[field.TOMLPath], nil
}

type fakeJudge struct {
	// correct names the fields this judge accepts; anything else fails.
	correct map[string]bool
	err     error
	seen    []string
}

func (f *fakeJudge) Grade(_ context.Context, field Field, answer string) (Verdict, error) {
	if f.err != nil {
		return Verdict{}, f.err
	}
	f.seen = append(f.seen, field.TOMLPath)
	if f.correct[field.TOMLPath] {
		return Verdict{Correct: true, Reason: "states purpose and permitted values"}, nil
	}
	return Verdict{Correct: false, Reason: "does not state the permitted values"}, nil
}

func fields(paths ...string) []Field {
	out := make([]Field, 0, len(paths))
	for _, p := range paths {
		out = append(out, Field{TOMLPath: p, Purpose: "purpose of " + p, Type: "string"})
	}
	return out
}

// WHY: a miss must carry the ANSWER that failed. A field name and a score tell the operator
// something is wrong; the wrong answer tells them what to fix, which is the difference between a
// gate and a work list.
func TestSweep_MissesCarryTheFailingAnswer(t *testing.T) {
	fs := fields("agent.id", "agent.name")
	ans := fakeAnswerer{answers: map[string]string{
		"agent.id":   "the agent's unique identity, auto-generated when empty",
		"agent.name": "something about networking, probably",
	}}
	judge := &fakeJudge{correct: map[string]bool{"agent.id": true}}

	report := Sweep(context.Background(), fs, ans, judge)
	if report.Passed != 1 || len(report.Misses) != 1 {
		t.Fatalf("want 1 pass and 1 miss, got %d/%d (%+v)", report.Passed, len(report.Misses), report.Misses)
	}
	miss := report.Misses[0]
	if miss.TOMLPath != "agent.name" {
		t.Errorf("miss = %q, want agent.name", miss.TOMLPath)
	}
	if !strings.Contains(miss.Answer, "networking") {
		t.Errorf("the miss must quote the answer that failed; got %q", miss.Answer)
	}
	if strings.TrimSpace(miss.Reason) == "" {
		t.Error("the miss must carry the judge's reason")
	}
	if out := FailureReport(report); !strings.Contains(out, "agent.name") || !strings.Contains(out, "networking") {
		t.Errorf("the failure report must name the field and quote the answer:\n%s", out)
	}
}

// THE ONE THAT MATTERS MOST. An unreachable judge or a failed answer must be a MISS, never a
// silent skip and never a pass. A gate that goes green because the model was unavailable is worse
// than no gate: it reports success for a run that tested nothing.
func TestSweep_AnUngradedFieldIsAMissNotAPass(t *testing.T) {
	fs := fields("agent.id", "agent.name")

	judgeDown := Sweep(context.Background(), fs,
		fakeAnswerer{answers: map[string]string{"agent.id": "a", "agent.name": "b"}},
		&fakeJudge{err: errors.New("local model unreachable")})
	if judgeDown.Passed != 0 || len(judgeDown.Misses) != 2 {
		t.Fatalf("an unreachable judge must fail every field, not pass them: %+v", judgeDown)
	}
	if !strings.Contains(judgeDown.Misses[0].Err, "unreachable") {
		t.Errorf("the miss must record WHY it could not be graded; got %q", judgeDown.Misses[0].Err)
	}

	answerDown := Sweep(context.Background(), fs, fakeAnswerer{err: errors.New("no route")}, &fakeJudge{})
	if answerDown.Passed != 0 || len(answerDown.Misses) != 2 {
		t.Fatalf("an answerer failure must fail every field: %+v", answerDown)
	}
	if answerDown.Coverage() != 0 {
		t.Errorf("coverage = %.1f, want 0 when nothing could be graded", answerDown.Coverage())
	}
}

// WHY A SWEEP WITH NO SEAM REPORTS ZERO ASKED, not zero failures: "nothing was asked" and "nothing
// failed" must never render the same, or a run with the grader unwired reads as a clean pass.
func TestSweep_NoSeamAsksNothingRatherThanPassingEverything(t *testing.T) {
	report := Sweep(context.Background(), fields("a.b", "c.d"), nil, nil)
	if report.Asked != 0 || report.Passed != 0 {
		t.Fatalf("with no answerer or judge nothing is asked: %+v", report)
	}
	if report.Complete() {
		t.Error("a sweep that asked nothing is not complete")
	}
	if !strings.Contains(report.Summary(), "SAMPLED 0 of 2") {
		t.Errorf("the summary must show the denominator; got %q", report.Summary())
	}
}

// WHY SAMPLING MUST RECORD ITSELF: a silent cap is indistinguishable from full coverage in a
// report, which is exactly how a partial gate ends up cited as a complete one. The sample is also
// deterministic and evenly spread, so the same commit asks the same fields (a flaky gate is worse
// than a slow one) and the sample spans sections instead of clustering at the front.
func TestSweepSampled_RecordsWhatItAskedAndSpreadsAcrossTheManifest(t *testing.T) {
	fs := fields("a.1", "a.2", "b.1", "b.2", "c.1", "c.2", "d.1", "d.2")
	ans := fakeAnswerer{answers: map[string]string{}}
	for _, f := range fs {
		ans.answers[f.TOMLPath] = "an answer"
	}
	judge := &fakeJudge{correct: map[string]bool{}}
	for _, f := range fs {
		judge.correct[f.TOMLPath] = true
	}

	report := SweepSampled(context.Background(), fs, 4, ans, judge)
	if report.Asked != 4 || report.Total != 8 {
		t.Fatalf("asked/total = %d/%d, want 4/8", report.Asked, report.Total)
	}
	if len(report.Sampled) != 4 {
		t.Fatalf("the sample must be recorded field by field; got %v", report.Sampled)
	}
	if report.Complete() {
		t.Error("a sampled sweep is not complete and must not claim to be")
	}
	if !strings.Contains(report.Summary(), "SAMPLED 4 of 8") {
		t.Errorf("summary must disclose the sample; got %q", report.Summary())
	}
	// Evenly spread: with 8 fields and a sample of 4, it must not take the first four.
	if report.Sampled[0] == "a.1" && report.Sampled[1] == "a.2" {
		t.Errorf("the sample clusters at the front instead of spanning the manifest: %v", report.Sampled)
	}
	// Deterministic: the same manifest and size ask the same fields.
	again := SweepSampled(context.Background(), fs, 4, ans, judge)
	for i := range report.Sampled {
		if again.Sampled[i] != report.Sampled[i] {
			t.Fatalf("sampling is not deterministic: %v vs %v", report.Sampled, again.Sampled)
		}
	}
}

// WHY COVERAGE IS OVER ASKED, NOT TOTAL: reporting 20 correct answers out of a 469-field manifest
// as 100% would be a lie the arithmetic told on your behalf. Only Complete() supports the KOP-92 (#325)
// claim; a sample supports "no regression in what was asked".
func TestReport_CoverageNeverInflatesASampleIntoFullCoverage(t *testing.T) {
	r := Report{Total: 469, Asked: 20, Passed: 20}
	if r.Coverage() != 100 {
		t.Errorf("coverage over ASKED = %.1f, want 100", r.Coverage())
	}
	if r.Complete() {
		t.Fatal("20 of 469 is not complete coverage, whatever the percentage says")
	}
	if !strings.Contains(r.Summary(), "SAMPLED 20 of 469") {
		t.Errorf("the summary must carry the real denominator; got %q", r.Summary())
	}
}

// The question is fixed for every field so a failure cannot be argued away as a phrasing accident,
// and it asks for the three things KOP-92 (#325) requires an explanation to cover.
func TestQuestionFor_AsksForPurposePermittedValuesAndDependencies(t *testing.T) {
	q := QuestionFor(Field{TOMLPath: "agent.log_level"})
	for _, want := range []string{"agent.log_level", "purpose", "permitted", "depends"} {
		if !strings.Contains(strings.ToLower(q), want) {
			t.Errorf("question must ask about %q; got %q", want, q)
		}
	}
	// The honest-refusal instruction, without which a wrong answer and a confabulation grade alike.
	if !strings.Contains(strings.ToLower(q), "not part of the configuration") {
		t.Errorf("question must license an honest refusal; got %q", q)
	}
}

// WHY REFUSAL DETECTION IS CODE: it is a string question, and handing it to the model cost real
// accuracy. A local 8B grading the full rubric produced verdicts that swung across prompt edits on
// the same five fields, with a visible grader error in every run. Everything code can settle is
// taken away from the model, per the standing rule that the model is for judgment only.
func TestIsRefusal_RecognisesAnAnswerThatDeclinesToIdentifyTheSetting(t *testing.T) {
	for _, answer := range []string{
		`The configuration setting "mcp.servers.env" is not part of the configuration.`,
		"I cannot find that setting in the provided excerpts.",
		"That setting does not exist.",
		"It is not explicitly mentioned in the reference.",
	} {
		if !IsRefusal(answer) {
			t.Errorf("refusal not detected: %q", answer)
		}
	}
	for _, answer := range []string{
		"agent.name is the agent's display name, a string defaulting to roboticus.",
		"Bounds how many ReAct turns one autonomous run may take; 0 means auto.",
	} {
		if IsRefusal(answer) {
			t.Errorf("a real explanation must not read as a refusal: %q", answer)
		}
	}
}
