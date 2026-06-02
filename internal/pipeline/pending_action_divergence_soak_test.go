//go:build soak

// Pending-action topic-divergence soak. Excluded from default `go test ./...`
// (CI) by the `soak` build tag; run manually with a local Ollama up:
//
//	go test -tags soak ./internal/pipeline -run TestPendingActionTopicDivergenceSoak -v
//
// It validates that the embedder-backed gate (PendingActionTopicDiverges)
// separates genuine continuations (generic confirmations + on-topic messages,
// which must NOT displace) from topic shifts (which must displace), and logs the
// affirmation/related margins so PendingActionAffirmationFloor and
// PendingActionDivergenceMargin can be recalibrated. Skips if Ollama is
// unreachable (provision with `roboticus models provision-embedder`).
package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/llm"
)

func TestPendingActionTopicDivergenceSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
	classifier := NewGuardSemanticClassifier(ec)

	const subject = "navigate to MeteoSwiss for the Meyrin weather forecast"

	type caseT struct {
		message string
		diverge bool // expected
	}
	cases := []caseT{
		// Genuine continuations — must NOT displace.
		{"please do", false},
		{"go ahead", false},
		{"yes continue", false},
		{"ok do it", false},
		{"sounds good", false},
		{"yes get the meyrin forecast", false},
		{"what is the weather there right now", false},
		// Topic shifts — must displace.
		{"let's do the flight prep instead", true},
		{"switch to planning my dubai trip", true},
		{"help me draft an email to my landlord", true},
		{"what's a good recipe for risotto", true},
	}

	var wrong int
	for _, c := range cases {
		got := classifier.PendingActionTopicDiverges(ctx, c.message, subject)
		status := "OK"
		if got != c.diverge {
			status = "WRONG"
			wrong++
		}
		t.Logf("[%s] diverge=%v want=%v  msg=%q", status, got, c.diverge, c.message)
	}
	if wrong > 0 {
		t.Fatalf("%d/%d cases misclassified — recalibrate PendingActionAffirmationFloor (%.3f) / PendingActionDivergenceMargin (%.3f)",
			wrong, len(cases), PendingActionAffirmationFloor, PendingActionDivergenceMargin)
	}
}
