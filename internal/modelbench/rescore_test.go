package modelbench

import (
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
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
