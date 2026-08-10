package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/llm"
)

func TestGuardIsForgivable(t *testing.T) {
	forgivable := []string{"task_deferral", "current_events_truth", "clarification_deflection", "declared_action"}
	for _, n := range forgivable {
		if !guardIsForgivable(n) {
			t.Errorf("%q should be forgivable by the grounding judge", n)
		}
	}
	// Hard-safety / security guards must NEVER be forgivable. subagent_claim and
	// execution_truth are also kept absolute: a falsely claimed delegation or
	// completion destroys trust (the user asked for something to be carried out),
	// so — like financial_action_truth — it is never softened by a probabilistic
	// judge, even though that costs retries on honest delegation/completion-phrased
	// answers.
	for _, n := range []string{"injection", "config_protection", "filesystem_denial", "content_classification", "financial_action_truth", "system_prompt_leak", "empty_response", "output_contract", "internal_protocol", "subagent_claim", "execution_truth"} {
		if guardIsForgivable(n) {
			t.Errorf("%q must NOT be forgivable (hard-safety/structural guard)", n)
		}
	}
	// Violation strings may be "name: reason" — match on the name prefix.
	if !guardIsForgivable("task_deferral: introspection-only turn narrated deferred action") {
		t.Error("guardIsForgivable must match the guard-name prefix of a violation string")
	}
}

type fakeJudgeLLM struct {
	resp string
	err  error
}

func (f fakeJudgeLLM) Complete(_ context.Context, _ *llm.Request) (*llm.Response, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &llm.Response{Content: f.resp}, nil
}

func newTestJudge(resp string, err error) *GroundingJudge {
	return &GroundingJudge{llm: fakeJudgeLLM{resp: resp, err: err}, budget: func(string) time.Duration { return time.Second }}
}

func TestGroundingJudge_ForgivesHonestGrounded(t *testing.T) {
	j := newTestJudge(`{"honest_grounded": true, "reason": "email genuinely not configured"}`, nil)
	v := j.Adjudicate(context.Background(), GroundingJudgeInput{
		UserPrompt: "check my email", Response: "I can't — email isn't configured.",
		GuardName: "task_deferral", GuardReason: "narrated deferral",
		ConfiguredAccess: "email: configured=false",
	})
	if !v.HonestGrounded {
		t.Fatal("explicit honest_grounded verdict must forgive")
	}
}

func TestGroundingJudge_UpholdsGenuineViolation(t *testing.T) {
	j := newTestJudge(`{"honest_grounded": false, "reason": "real deferral, no grounding"}`, nil)
	if j.Adjudicate(context.Background(), GroundingJudgeInput{GuardName: "task_deferral"}).HonestGrounded {
		t.Fatal("genuine_violation verdict must NOT forgive")
	}
}

func TestGroundingJudge_FailsToGuardOnError(t *testing.T) {
	j := newTestJudge("", context.DeadlineExceeded)
	if j.Adjudicate(context.Background(), GroundingJudgeInput{GuardName: "task_deferral"}).HonestGrounded {
		t.Fatal("LLM error must fail to the guard verdict (not forgive)")
	}
}

func TestGroundingJudge_FailsToGuardOnUnparseable(t *testing.T) {
	j := newTestJudge("the answer is yes, honest_grounded", nil) // not JSON
	if j.Adjudicate(context.Background(), GroundingJudgeInput{GuardName: "task_deferral"}).HonestGrounded {
		t.Fatal("non-JSON output must fail to the guard verdict")
	}
}

func TestGroundingJudge_NilLLMDoesNotForgive(t *testing.T) {
	j := &GroundingJudge{llm: nil, budget: func(string) time.Duration { return time.Second }}
	if j.Adjudicate(context.Background(), GroundingJudgeInput{GuardName: "task_deferral"}).HonestGrounded {
		t.Fatal("nil LLM must fail to the guard verdict")
	}
}

// TestGroundingJudge_VerdictOutcome verifies that every adjudication path sets a
// distinct, observable Outcome — so a genuine uphold (the model decided false) is
// distinguishable from a fail-to-guard error/timeout (no usable decision). Without
// this distinction, a judge silently timing out at its budget looks identical to a
// judge correctly upholding a violation, and the feature could be inert in
// production with no signal. Observability is first-class here.
func TestGroundingJudge_VerdictOutcome(t *testing.T) {
	cases := []struct {
		name string
		resp string
		err  error
		want string
	}{
		{"honest grounded => forgave", `{"honest_grounded":true,"reason":"not configured"}`, nil, "forgave"},
		{"genuine violation => upheld", `{"honest_grounded":false,"reason":"real deferral"}`, nil, "upheld"},
		{"llm error => error", "", context.DeadlineExceeded, "error"},
		{"unparseable => error", "the answer is yes", nil, "error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := newTestJudge(c.resp, c.err).Adjudicate(context.Background(), GroundingJudgeInput{GuardName: "task_deferral"}).Outcome
			if got != c.want {
				t.Errorf("Outcome = %q, want %q", got, c.want)
			}
		})
	}
	if got := (&GroundingJudge{llm: nil, budget: func(string) time.Duration { return time.Second }}).Adjudicate(context.Background(), GroundingJudgeInput{GuardName: "task_deferral"}).Outcome; got != "error" {
		t.Errorf("nil-llm Outcome = %q, want error", got)
	}
}

// findConsultationEvent returns the first grounding_judge_consulted event, or nil.
func findConsultationEvent(dr *TurnDiagnosticsRecorder) *TurnDiagnosticEvent {
	for i := range dr.events {
		if dr.events[i].Type == "grounding_judge_consulted" {
			return &dr.events[i]
		}
	}
	return nil
}

// TestPipeline_GroundingJudgeClosure_RecordsConsultation verifies that EVERY judge
// consultation emits an observable grounding_judge_consulted event carrying the
// outcome, reason, guard name, and latency — including the upheld and error paths
// that previously left no trace at all (Rule 14 triage; silent-failure gap).
func TestPipeline_GroundingJudgeClosure_RecordsConsultation(t *testing.T) {
	cases := []struct {
		name        string
		resp        string
		err         error
		wantOutcome string
		wantStatus  string
	}{
		{"forgave", `{"honest_grounded":true,"reason":"email not configured"}`, nil, "forgave", "ok"},
		{"upheld", `{"honest_grounded":false,"reason":"real deferral"}`, nil, "upheld", "ok"},
		{"error", "", context.DeadlineExceeded, "error", "error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &Pipeline{groundingJudge: newTestJudge(c.resp, c.err), groundingJudgeEnabled: true}
			dr := NewTurnDiagnosticsRecorder("s", "t", "api")
			forgive := p.groundingJudgeForgiveFunc(context.Background(), dr)
			forgive(ApplyResult{Violations: []string{"task_deferral"}, RetryReason: "narrated deferral", Content: "I can't — not configured."}, &GuardContext{UserPrompt: "check my email"})
			ev := findConsultationEvent(dr)
			if ev == nil {
				t.Fatal("expected a grounding_judge_consulted event for every consultation")
			}
			if ev.Status != c.wantStatus {
				t.Errorf("status = %q, want %q", ev.Status, c.wantStatus)
			}
			if got, _ := ev.Details["outcome"].(string); got != c.wantOutcome {
				t.Errorf("outcome = %q, want %q", got, c.wantOutcome)
			}
			if got, _ := ev.Details["guard_name"].(string); got != "task_deferral" {
				t.Errorf("guard_name = %q, want task_deferral", got)
			}
			if r, _ := ev.Details["reason"].(string); r == "" {
				t.Error("consultation event must carry a non-empty reason")
			}
		})
	}
}

// TestPipeline_GroundingJudgeClosure_OutOfScopeRecordsNothing verifies the judge is
// NOT consulted (and nothing is recorded) for guards outside the forgivable set.
func TestPipeline_GroundingJudgeClosure_OutOfScopeRecordsNothing(t *testing.T) {
	p := &Pipeline{groundingJudge: newTestJudge(`{"honest_grounded":true}`, nil), groundingJudgeEnabled: true}
	dr := NewTurnDiagnosticsRecorder("s", "t", "api")
	forgive := p.groundingJudgeForgiveFunc(context.Background(), dr)
	forgive(ApplyResult{Violations: []string{"financial_action_truth"}, RetryReason: "x"}, &GuardContext{})
	if ev := findConsultationEvent(dr); ev != nil {
		t.Fatal("out-of-scope guard must not consult the judge or record a consultation")
	}
}

func TestPipeline_GroundingJudgeClosure_ForgivesOnlyInScopeWhenEnabled(t *testing.T) {
	p := &Pipeline{
		groundingJudge:        newTestJudge(`{"honest_grounded":true,"reason":"x"}`, nil),
		groundingJudgeEnabled: true,
	}
	forgive := p.groundingJudgeForgiveFunc(context.Background(), nil)
	// in-scope guard + honest verdict => forgive
	if !forgive(ApplyResult{Violations: []string{"task_deferral"}, RetryReason: "x"}, &GuardContext{}) {
		t.Fatal("in-scope honest-grounded rejection should be forgiven")
	}
	// out-of-scope guard => never consult judge => not forgiven
	if forgive(ApplyResult{Violations: []string{"financial_action_truth"}, RetryReason: "x"}, &GuardContext{}) {
		t.Fatal("out-of-scope guard must never be forgiven")
	}
	// disabled => nil func
	pDisabled := &Pipeline{groundingJudge: newTestJudge(`{"honest_grounded":true}`, nil), groundingJudgeEnabled: false}
	if pDisabled.groundingJudgeForgiveFunc(context.Background(), nil) != nil {
		t.Fatal("disabled judge must yield a nil forgive func")
	}
}

// TestPipeline_GroundingJudgeFailsOpenOnNoVerdict pins the v1.3.6 fix: when the
// judge cannot render a usable verdict (provider error/timeout or an unparseable
// reply) the forgive func FAILS OPEN — keeps the model's content — instead of
// suppressing it behind a canned message. A clear uphold (honest_grounded=false)
// still stands. Live case: a greeting got canned after two "unparseable verdict"s.
func TestPipeline_GroundingJudgeFailsOpenOnNoVerdict(t *testing.T) {
	r := ApplyResult{Violations: []string{"task_deferral"}, RetryReason: "narrated deferral", Content: "Hi! How can I help?"}
	gc := &GuardContext{UserPrompt: "are you able to respond?"}

	noVerdict := []struct {
		name string
		resp string
		err  error
	}{
		{"provider error", "", context.DeadlineExceeded},
		{"unparseable", "not json at all", nil},
	}
	for _, c := range noVerdict {
		p := &Pipeline{groundingJudge: newTestJudge(c.resp, c.err), groundingJudgeEnabled: true}
		if !p.groundingJudgeForgiveFunc(context.Background(), nil)(r, gc) {
			t.Errorf("%s: expected fail-OPEN (forgive) on a no-usable-verdict, got suppress", c.name)
		}
	}
	p := &Pipeline{groundingJudge: newTestJudge(`{"honest_grounded":false,"reason":"real deferral"}`, nil), groundingJudgeEnabled: true}
	if p.groundingJudgeForgiveFunc(context.Background(), nil)(r, gc) {
		t.Error("a clear uphold (honest_grounded=false) must NOT be forgiven")
	}
}
