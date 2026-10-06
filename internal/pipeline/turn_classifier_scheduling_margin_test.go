package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"kopos/internal/llm"
)

// classifierWithFixedTurn returns a classifier whose centroids are set by hand and whose embedder
// returns turn for every input, so Classify's arithmetic is tested without a model.
func classifierWithFixedTurn(t *testing.T, turn []float32, sched, web, self []float32) *TurnClassifier {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": turn}}})
	}))
	t.Cleanup(srv.Close)
	tc := NewTurnClassifier(llm.NewEmbeddingClient(&llm.Provider{
		Name: "fixed", URL: srv.URL, Format: llm.FormatOpenAI, EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m", IsLocal: true,
	}))
	tc.once.Do(func() {})
	tc.requiresTool, tc.selfContained = self, self
	tc.schedulingTurn, tc.liveWebTurn, tc.selfContained = sched, web, self
	return tc
}

// A turn leans scheduling only when it is nearer the scheduler centroid than BOTH the live-web
// centroid and the self-contained one. The old margin compared scheduling with live web only, so a
// turn that is neither (a discussion of agent behaviour) still leaned one way: "Narrow it again to
// what happens after a user interrupts a topic with a tool request." beat web by 0.026 on the
// bundled embedder, got the scheduling envelope and a scheduling-proof obligation no answer could
// discharge, and looped (suites at cdc90ebe and 13f4f191). It was 0.005 from self-contained.
func TestTurnClassification_SchedulingMustBeatWebAndSelfContained(t *testing.T) {
	sched := []float32{1, 0, 0}
	web := []float32{0, 1, 0}
	self := []float32{0, 0, 1}
	ctx := context.Background()

	discussion := classifierWithFixedTurn(t, []float32{0.6, 0.4, 0.6}, sched, web, self).Classify(ctx, "a discussion turn")
	if discussion.LeansScheduling() {
		t.Fatalf("a turn as near self-contained as scheduling must not lean scheduling (margin %.4f)", discussion.SchedulingMargin)
	}
	scheduler := classifierWithFixedTurn(t, []float32{0.8, 0.3, 0.3}, sched, web, self).Classify(ctx, "a scheduler turn")
	if !scheduler.LeansScheduling() {
		t.Fatalf("a turn clearly nearest the scheduler centroid must lean scheduling (margin %.4f)", scheduler.SchedulingMargin)
	}
}
