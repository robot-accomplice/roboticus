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

	// White-box margin dump for threshold calibration (same package).
	classifier.ensureCentroids(ctx)
	subjectVec, _ := ec.EmbedSingle(ctx, subject, llm.TaskClassification)
	var falsePositives, falseNegatives, shifts int
	for _, c := range cases {
		if c.diverge {
			shifts++
		}
		got := classifier.PendingActionTopicDiverges(ctx, c.message, subject)
		mv, _ := ec.EmbedSingle(ctx, c.message, llm.TaskClassification)
		neutralSim := llm.CosineSimilarity(mv, classifier.neutral)
		affMargin := llm.CosineSimilarity(mv, classifier.affirmation) - neutralSim
		relMargin := llm.CosineSimilarity(mv, subjectVec) - neutralSim
		status := "OK"
		switch {
		case got && !c.diverge: // displaced a genuine continuation — the unsafe error
			status = "FALSE-POSITIVE"
			falsePositives++
		case !got && c.diverge: // missed a shift — safe (resumes as before)
			status = "false-negative (safe)"
			falseNegatives++
		}
		t.Logf("[%s] diverge=%v want=%v affMargin=%+.4f relMargin=%+.4f  msg=%q",
			status, got, c.diverge, affMargin, relMargin, c.message)
	}

	// The gate's safety invariant: NEVER displace a genuine continuation. A
	// false-positive is a dropped continuation (the regression we are guarding
	// against) and must fail. False-negatives only preserve the prior resume
	// behavior, so they are tolerated — but if the gate catches no shifts at all
	// it is inert and not worth its cost.
	if falsePositives > 0 {
		t.Fatalf("%d false-positive(s): a genuine continuation was displaced — lower PendingActionAffirmationFloor (now %.3f)",
			falsePositives, PendingActionAffirmationFloor)
	}
	if shifts > 0 && falseNegatives == shifts {
		t.Fatalf("gate is inert: it caught 0/%d shifts — raise sensitivity (DivergenceMargin now %.3f)",
			shifts, PendingActionDivergenceMargin)
	}
	t.Logf("soak ok: 0 false-positives, %d/%d shifts caught (%d safe miss)", shifts-falseNegatives, shifts, falseNegatives)
}
