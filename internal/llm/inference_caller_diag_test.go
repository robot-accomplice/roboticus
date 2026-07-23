package llm

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// TestLLMCallerContextTag pins the caller-tag round-trip used for inference RCA
// (Rule 14): an untagged context reports no caller; a tagged one reports it.
func TestLLMCallerContextTag(t *testing.T) {
	if got := core.LLMCallerFromCtx(context.Background()); got != "" {
		t.Fatalf("untagged ctx caller = %q, want empty", got)
	}
	ctx := core.WithLLMCaller(context.Background(), "grounding_judge")
	if got := core.LLMCallerFromCtx(ctx); got != "grounding_judge" {
		t.Fatalf("tagged ctx caller = %q, want grounding_judge", got)
	}
}

// TestRecordTerminalInferenceFailureCaller_NoPanic pins that both the tagged and
// the untagged (goroutine-stack-capturing, throttled) paths are safe to call at
// the terminal-failure site. The untagged path is what identifies the background
// driver firing inference outside the pipeline.
func TestRecordTerminalInferenceFailureCaller_RecordsTheCallerAndThrottlesStacks(t *testing.T) {
	// This function's entire product is a LOG LINE -- it is Rule 14 instrumentation whose job is to
	// name the background driver behind an untagged inference failure. Asserting it does not panic
	// asserts nothing about the only thing it does, and the three branches it walks (tagged,
	// untagged-first, untagged-throttled) are exactly the ones an RCA depends on telling apart.
	unknownCallerStackMu.Lock()
	unknownCallerStackLast = time.Time{} // reset the throttle so the first untagged call dumps
	unknownCallerStackMu.Unlock()

	err := core.NewError(core.ErrLLM, "all providers failed")

	tagged := captureDiagLog(t, func() {
		recordTerminalInferenceFailureCaller(core.WithLLMCaller(context.Background(), "pipeline"), err)
	})
	if !strings.Contains(tagged, `"llm_caller":"pipeline"`) {
		t.Errorf("a tagged failure did not record its caller: %s", tagged)
	}
	if strings.Contains(tagged, "goroutine_stack") {
		t.Error("a TAGGED failure dumped a goroutine stack: the caller is already known, so the dump is noise on every routine failure")
	}

	first := captureDiagLog(t, func() { recordTerminalInferenceFailureCaller(context.Background(), err) })
	if !strings.Contains(first, "goroutine_stack") {
		t.Errorf("the first UNTAGGED failure recorded no goroutine stack, so nothing identifies the background driver (Rule 14): %s", first)
	}

	second := captureDiagLog(t, func() { recordTerminalInferenceFailureCaller(context.Background(), err) })
	if strings.Contains(second, "goroutine_stack") {
		t.Error("a second untagged failure dumped another stack: the throttle is not holding, and a failing background loop would flood the log with 8KiB dumps")
	}
	if !strings.Contains(second, "untagged") {
		t.Errorf("the throttled line does not say the caller was untagged: %s", second)
	}
}

// captureDiagLog runs fn with the global logger pointed at a buffer and returns what it wrote. The
// log IS the product here, so it is the only place an assertion can go.
func captureDiagLog(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = prev }()
	fn()
	return buf.String()
}
