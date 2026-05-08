package pipeline

import (
	"os"
	"strings"
	"testing"
)

func TestPipelineCompletionLogCarriesStableLLMField(t *testing.T) {
	src, err := os.ReadFile("pipeline.go")
	if err != nil {
		t.Fatalf("read pipeline.go: %v", err)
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
