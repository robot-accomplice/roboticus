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
