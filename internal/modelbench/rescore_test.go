package modelbench

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func TestClassifyLegacyExerciseError_ProviderContractSignatures(t *testing.T) {
	cases := []struct {
		name string
		err  string
	}{
		{
			name: "openrouter nested function schema rejection",
			err:  `provider openrouter returned 400: {"error":{"message":"Provider returned error","code":400,"metadata":{"raw":"{\"error\":{\"message\":\"Invalid schema for function 'cron': schema must have type 'object' and not have 'oneOf'/'anyOf'/'allOf'/'enum'/'not' at the top level.\",\"type\":\"invalid_request_error\",\"param\":\"tools[5].function.parameters\",\"code\":\"invalid_function_parameters\"}}"}}}`,
		},
		{
			name: "deepseek reasoning replay rejection",
			err:  `provider deepseek returned 400: {"error":{"message":"The reasoning_content in the thinking mode must be passed back to the API.","type":"invalid_request_error"}}`,
		},
		{
			name: "ollama invalid template",
			err:  `provider ollama returned 400: {"error":{"message":"invalid template: tools are not supported by this model","type":"invalid_request_error"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLegacyExerciseError(tc.err)
			if got != string(llm.ExerciseOutcomeInvalidRequest) {
				t.Fatalf("classifyLegacyExerciseError() = %q, want %q", got, llm.ExerciseOutcomeInvalidRequest)
			}
		})
	}
}

func TestNormalizeExerciseResultClass_FrameworkWithheldContent(t *testing.T) {
	withheld := "We held this back rather than send it — it repeatedly failed a required accuracy or safety check."
	got := NormalizeExerciseResultClass(db.ExerciseResultRow{
		Content: withheld,
		Passed:  false,
		Quality: 0.72,
	})
	if got != string(llm.ExerciseOutcomeResponseRejected) {
		t.Fatalf("NormalizeExerciseResultClass() = %q, want %q", got, llm.ExerciseOutcomeResponseRejected)
	}
	if ExerciseResultClassCountsAsEfficacy(got) {
		t.Fatalf("%q must not count as efficacy evidence", got)
	}
}

// #13: the two efficacy predicates diverged — the rescore-side one wrongly counted
// auth/credit/circuit failures as efficacy evidence (they hit the default) while the
// live predicate excludes them. After delegating to the single source of truth, all
// three must be excluded on the rescore path too. Two sources of truth is what let
// grader defect #6 hide; this closes it.
func TestExerciseResultClassCountsAsEfficacy_ExcludesAuthCreditCircuit(t *testing.T) {
	for _, class := range []llm.ExerciseOutcomeClass{
		llm.ExerciseOutcomeAuthenticationFailure,
		llm.ExerciseOutcomeCreditExhausted,
		llm.ExerciseOutcomeCircuitOpen,
	} {
		if ExerciseResultClassCountsAsEfficacy(string(class)) {
			t.Errorf("%q must not count as efficacy evidence on the rescore path", class)
		}
	}
	// A genuine quality outcome still counts.
	if !ExerciseResultClassCountsAsEfficacy(string(llm.ExerciseOutcomeCleanPass)) {
		t.Error("clean_pass must count as efficacy evidence")
	}
}

// #13: the rescore-side classifier must re-derive the framework-driving cause classes
// from stored error text, mirroring the live classifier — else a rescore cannot relabel
// e.g. the 404 wrong-model-id rows from a mislabel to model_not_found.
func TestClassifyLegacyExerciseError_FrameworkDrivingCauses(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want llm.ExerciseOutcomeClass
	}{
		{"404 wrong model id", `provider moonshot returned 404: {"error":{"message":"Not found the model kimi-k3-code or Permission denied","type":"resource_not_found_error"}}`, llm.ExerciseOutcomeModelNotFound},
		{"ignored tool_choice", "reflection failed: provider openrouter ignored tool_choice=required (returned no tool calls)", llm.ExerciseOutcomeForcedToolChoiceUnsupported},
		{"empty choices", "thinking failed: empty choices in OpenAI response", llm.ExerciseOutcomeParseEmptyChoices},
		{"max turns", "max turns exceeded (25)", llm.ExerciseOutcomeMaxTurnsExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyLegacyExerciseError(tc.msg); got != string(tc.want) {
				t.Fatalf("classifyLegacyExerciseError() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRescoreExerciseResults_RefusesToWriteWhenPromptsMissTheMatrix pins the refusal that stops a
// destructive regrade under a retired rubric.
//
// THE DEFECT THIS CLOSES: the matrix prompt literals gained an inline delivery clause, and the
// resolver exact-matches persisted prompt text against them. 121 of 160 stored CODING rows therefore
// missed, received a zero-value scoring contract, silently skipped the coding oracle, and would have
// been regraded by the lexicons this release retired -- written in place, with no prior-value column,
// --dry-run defaulting to false, and every row stamped prompt_contract_v1 regardless.
//
// The refusal is the fix rather than a warning, because the write is unrecoverable and it feeds the
// scorecard the router reads. A dry run must still report, so the operator can see what is wrong.
func TestRescoreExerciseResults_RefusesToWriteWhenPromptsMissTheMatrix(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// A row whose prompt cannot be in the matrix. Stands in for every historical row persisted
	// before a matrix prompt literal was edited.
	if err := db.InsertExerciseResult(ctx, store, db.ExerciseResultRow{
		ID:          db.NewID(),
		RunID:       "run-mismatch",
		Model:       "test/model",
		IntentClass: "CODING",
		Complexity:  "TRIVIAL",
		Prompt:      "a prompt that is deliberately not in the exercise matrix",
		Content:     "```go\nfunc Upper(s string) string { return s }\n```",
		Quality:     0.82,
		Passed:      true,
		ResultClass: string(llm.ExerciseOutcomeCleanPass),
	}); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	// A write must be REFUSED, not attempted.
	res, err := RescoreExerciseResults(ctx, store, RescoreRequest{DryRun: false})
	if err == nil {
		t.Fatal("rescore wrote (or reported success) with unmatched prompts present; it must refuse")
	}
	if !errors.Is(err, ErrRescoreMatrixMismatch) {
		t.Fatalf("expected ErrRescoreMatrixMismatch, got %v", err)
	}
	if res.MatrixMisses == 0 {
		t.Error("the miss was not counted, so nothing would have told the operator why")
	}
	if res.Updated != 0 {
		t.Errorf("refusal must write nothing, but Updated=%d", res.Updated)
	}

	// The stored score must be untouched -- the whole point is that the old measurement survives.
	var quality float64
	if err := store.QueryRowContext(ctx,
		`SELECT quality FROM exercise_results WHERE run_id = 'run-mismatch'`).Scan(&quality); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if quality != 0.82 {
		t.Errorf("persisted quality changed to %.3f despite the refusal; the write was not prevented", quality)
	}

	// A DRY RUN must still report, so the mismatch is diagnosable rather than merely blocked.
	dry, err := RescoreExerciseResults(ctx, store, RescoreRequest{DryRun: true})
	if err != nil {
		t.Fatalf("dry run must report rather than error: %v", err)
	}
	if dry.MatrixMisses == 0 {
		t.Error("dry run did not report the miss")
	}
	if dry.ScoringRegime == "prompt_contract_v1" {
		t.Error("regime label still claims prompt_contract_v1 while unmatched rows are present")
	}
	if len(dry.UnmatchedPrompts) == 0 {
		t.Error("dry run reported no sample prompt, leaving the mismatch undiagnosable")
	}
}
