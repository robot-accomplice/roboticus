package pipeline

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/pipeline/turndiag"
)

func TestPipelineCompletionLogCarriesStableLLMField(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.InfoLevel)
	defer func() { log.Logger = prev }()

	p := &Pipeline{}
	pc := &pipelineContext{
		session: newTestSession("sess-log-complete"),
		start:   time.Now().Add(-50 * time.Millisecond),
	}
	p.notifyPipelineCompletion(pc, &Outcome{
		Model:     "openai/gpt-4o",
		TokensOut: 42,
	})

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("parse completion log JSON: %v (raw=%q)", err, buf.String())
	}
	if entry["llm"] != "openai/gpt-4o" {
		t.Fatalf("completion log llm = %v, want openai/gpt-4o", entry["llm"])
	}
	if entry["model"] != "openai/gpt-4o" {
		t.Fatalf("completion log model = %v, want openai/gpt-4o", entry["model"])
	}
}

func TestPipelineLivenessLogCarriesNonEmptyStableLLMField(t *testing.T) {
	cases := []struct {
		name    string
		details map[string]any
		wantLLM string
	}{
		{
			name:    "provider and model",
			details: map[string]any{"provider": "openai", "model": "gpt-4o"},
			wantLLM: "openai/gpt-4o",
		},
		{
			name:    "model only",
			details: map[string]any{"model": "gpt-4o"},
			wantLLM: "gpt-4o",
		},
		{
			name:    "neither set degrades to unknown",
			details: map[string]any{},
			wantLLM: "unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := zerolog.New(&buf).Level(zerolog.WarnLevel)
			logStageLiveness(&logger, "turn-1", "inference", turndiag.LivenessSnapshot{
				Scope:   "stage",
				Phase:   "model_call",
				Message: "pipeline stage exceeded threshold",
				Details: tc.details,
			}, 25*time.Second)

			var entry map[string]any
			if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
				t.Fatalf("parse liveness log JSON: %v (raw=%q)", err, buf.String())
			}
			if entry["llm"] != tc.wantLLM {
				t.Fatalf("liveness log llm = %v, want %q", entry["llm"], tc.wantLLM)
			}
			if entry["turn_id"] != "turn-1" {
				t.Fatalf("liveness log turn_id = %v, want turn-1", entry["turn_id"])
			}
		})
	}
}
