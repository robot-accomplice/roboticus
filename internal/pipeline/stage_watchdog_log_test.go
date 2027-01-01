package pipeline

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"roboticus/internal/pipeline/turndiag"

	"github.com/rs/zerolog"
)

// The model-call wait line must name its turn. During the 2026-09-30 RCA,
// "waiting on a later model call in the same turn" carried no turn id, so it was misread as part of
// the failing stream turn when it belonged to a concurrent cron turn sharing the 3B (v1.7.0 RCA).
func TestLogStageLiveness_NamesTheTurn(t *testing.T) {
	var buf bytes.Buffer
	logger := zerolog.New(&buf)
	live := turndiag.LivenessSnapshot{
		Scope:   "model_attempt",
		Phase:   "multi_step_model_call_wait",
		Message: "waiting on a later model call in the same turn",
		Details: map[string]any{"provider": "bundled-llama.cpp", "model": "qwen-3b", "model_call_purpose": "multi_step_followup"},
	}
	logStageLiveness(&logger, "turn-abc123", "inference", live, 26*time.Second)

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("log line is not JSON: %v (%s)", err, buf.String())
	}
	if line["turn_id"] != "turn-abc123" {
		t.Fatalf("turn_id = %#v, want turn-abc123; line = %s", line["turn_id"], buf.String())
	}
	if line["llm"] != "bundled-llama.cpp/qwen-3b" || line["phase"] != "multi_step_model_call_wait" || line["message"] != live.Message {
		t.Errorf("the existing fields must be unchanged; line = %s", buf.String())
	}
}
