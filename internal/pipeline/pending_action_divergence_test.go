package pipeline

import (
	"context"
	"testing"
)

func TestPendingActionTopicDiverges_ConservativeGuards(t *testing.T) {
	ctx := context.Background()

	// A nil classifier never displaces.
	var nilClassifier *GuardSemanticClassifier
	if nilClassifier.PendingActionTopicDiverges(ctx, "anything", "subject") {
		t.Error("nil classifier must not report divergence")
	}

	// A classifier with no embedding client never displaces (no semantic signal).
	noEC := NewGuardSemanticClassifier(nil)
	if noEC.PendingActionTopicDiverges(ctx, "let's do the flight stuff", "navigate MeteoSwiss for Meyrin weather") {
		t.Error("classifier without an embedder must fail safe to non-divergence")
	}

	// Empty inputs never displace (cannot judge divergence).
	if noEC.PendingActionTopicDiverges(ctx, "", "subject") {
		t.Error("empty message must not report divergence")
	}
	if noEC.PendingActionTopicDiverges(ctx, "message", "") {
		t.Error("empty pending subject must not report divergence")
	}
}
