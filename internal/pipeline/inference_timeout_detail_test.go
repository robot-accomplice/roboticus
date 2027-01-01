package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
)

func TestFormatInferenceFailureDetail_CapturesRouteDeadlineAndError(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC))
	defer cancel()

	dr := turndiag.NewTurnDiagnosticsRecorder("sess-1", "turn-timeout-1", "telegram")
	dr.SetSummaryField("final_provider", "local-chat")
	dr.SetSummaryField("final_model", "qwen3")
	dr.IncrementSummaryCounter("inference_attempts", 2)
	dr.SetSummaryField("primary_diagnosis", "provider_timeout")

	detail := formatInferenceFailureDetail(ctx, errors.New("context deadline exceeded awaiting headers"), dr)
	for _, want := range []string{
		"route=local-chat/qwen3",
		"attempts=2",
		"diagnosis=provider_timeout",
		"deadline=2026-12-18T15:00:00Z",
		"error=context deadline exceeded awaiting headers",
	} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q: %q", want, detail)
		}
	}

	// Verify EndSpanWithOutput persists the output field in StagesJSON (what metrics.js reads).
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("inference")
	tr.EndSpanWithOutput("error", detail)
	pt := tr.Finish("turn-timeout-1", "telegram")
	var spans []trace.TraceSpan
	if err := json.Unmarshal([]byte(pt.StagesJSON()), &spans); err != nil {
		t.Fatalf("unmarshal StagesJSON: %v", err)
	}
	if len(spans) != 1 || spans[0].Output != detail {
		t.Fatalf("expected trace span output=%q, got %+v", detail, spans)
	}
}
