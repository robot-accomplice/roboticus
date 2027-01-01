package pipeline

import (
	"encoding/json"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/trace"
	"testing"
)

func TestAnnotatePerceptionTrace_EmitsFullArtifact(t *testing.T) {
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("task_synthesis")
	art := perception.PerceptionArtifact{
		Intent:                "financial_action",
		SourceOfTruth:         perception.SourceSemantic,
		RequiredMemoryTiers:   []string{"semantic", "relationship"},
		DecompositionNeeded:   true,
		ProceduralUncertainty: true,
		FreshnessRequired:     true,
		Confidence:            0.8,
	}
	trace.AnnotatePerceptionTrace(tr, art)
	tr.EndSpan("ok")

	meta := tr.Finish("turn-1", "test").Stages[0].Metadata
	for _, key := range []string{
		"perception.intent", "perception.source_of_truth",
		"perception.required_tiers", "perception.decomposition_needed",
		"perception.procedural_uncertainty", "perception.freshness_required", "perception.confidence",
	} {
		if _, ok := meta[key]; !ok {
			t.Fatalf("expected %s annotation, got %+v", key, meta)
		}
	}

	// Serialising the metadata to JSON should not fail.
	if _, err := json.Marshal(meta); err != nil {
		t.Fatalf("metadata not JSON-serialisable: %v", err)
	}
}
