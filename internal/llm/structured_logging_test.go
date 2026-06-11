package llm

import (
	"os"
	"strings"
	"testing"
)

func TestServiceStreamingFallbackLogsCarryStableLLMField(t *testing.T) {
	src, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatalf("read service.go: %v", err)
	}
	text := string(src)
	for _, marker := range []string{
		`Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("stream provider failed before content, trying next")`,
		`Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("stream provider closed before content, trying next")`,
		`Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("provider failed, trying next")`,
	} {
		if !strings.Contains(text, marker) {
			t.Fatalf("structured service log missing marker %q", marker)
		}
	}
}
