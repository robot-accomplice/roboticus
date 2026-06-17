package llm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceStreamingFallbackLogsCarryStableLLMField(t *testing.T) {
	// The provider-fallback log emitters are spread across the service source
	// files (service_stream.go for the streaming path, service_attempt.go for
	// the non-streaming attempt path), so scan all non-test package sources
	// rather than coupling to a single filename.
	matches, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob package sources: %v", err)
	}
	var builder strings.Builder
	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		builder.Write(src)
	}
	text := builder.String()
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
