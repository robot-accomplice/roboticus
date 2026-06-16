package pipeline

import (
	"os"
	"strings"
	"testing"
)

func TestPipelineCompletionLogCarriesStableLLMField(t *testing.T) {
	src, err := os.ReadFile("pipeline_run.go")
	if err != nil {
		t.Fatalf("read pipeline_run.go: %v", err)
	}
	text := string(src)
	for _, marker := range []string{
		`Str("llm", outcome.Model)`,
		`Str("model", outcome.Model)`,
		`Msg("pipeline completed")`,
	} {
		if !strings.Contains(text, marker) {
			t.Fatalf("pipeline completion log missing marker %q", marker)
		}
	}
}

func TestPipelineLivenessLogCarriesNonEmptyStableLLMField(t *testing.T) {
	src, err := os.ReadFile("pipeline_watchdog.go")
	if err != nil {
		t.Fatalf("read pipeline_watchdog.go: %v", err)
	}
	text := string(src)
	for _, marker := range []string{
		`llmRoute := model`,
		`llmRoute = provider + "/" + model`,
		`llmRoute = "unknown"`,
		`Str("llm", llmRoute)`,
		`Msg(live.Message)`,
	} {
		if !strings.Contains(text, marker) {
			t.Fatalf("pipeline liveness log missing marker %q", marker)
		}
	}
}
