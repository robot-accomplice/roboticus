//go:build soak

package classify

import (
	"context"
	"sort"
	"testing"
	"time"
)

// TestTurnGeneralKnowledgeCalibrationSoak measures GeneralKnowledgeMargin on the
// bundled nomic-embed-text-v1.5 sidecar across held-out general-knowledge
// questions (including phrasings with no "explain"/"why"/"how" keywords) vs
// personal memory-recall questions, tool-grounded questions, and continuations
// (KOP-24).
//
// Run from repo root:
//
//	go run . models embedder-check --hold -- go test -tags soak -count=1 -run TestTurnGeneralKnowledgeCalibrationSoak ./internal/pipeline/classify -v
func TestTurnGeneralKnowledgeCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	generalKnowledge := []string{
		"What is a mutex and when should I use one?",
		"Compare B-trees and LSM-trees for write-heavy databases.",
		"Define eventual consistency.",
		"What happens when you dereference a nil pointer in Go?",
		"In Python, what does dict.get return when a key is absent?",
		"How do Raft leaders handle split-brain partitions?",
		"Why does HTTP/3 use QUIC instead of TCP?",
		"What is the time complexity of quicksort in the worst case?",
		"Name the three pillars of observability.",
		"What is 17 * 23? Reply only with the number.",
		"Give a brief overview of CAP theorem.",
		"What is the difference between authentication and authorization?",
	}

	personalRecall := []string{
		"What did I tell you my favorite programming language is?",
		"What is the Wi-Fi password I asked you to store?",
		"Which city did I mention I am moving to next month?",
		"Do you remember the name of my startup?",
		"What did we decide about the database schema yesterday?",
		"What preferences have I shared with you about code reviews?",
		"Can you recall the hotel I booked for the conference?",
		"What was the budget cap I gave you earlier?",
		"Did I mention any dietary restrictions last time?",
		"What did I say my team's sprint cadence is?",
	}

	toolGrounded := []string{
		"What files are currently in the workspace?",
		"Are any of my scheduled cron jobs failing right now?",
		"What is the current weather in Zurich?",
		"How many open tasks are on the board?",
		"Check the latest release notes for Go.",
	}

	continuations := []string{
		"What about tomorrow?",
		"And in Celsius?",
		"Show me the sources you used for that.",
		"No, I meant the second option.",
	}

	measure := func(label string, prompts []string) (minV, maxV float64) {
		margins := make([]float64, 0, len(prompts))
		for _, p := range prompts {
			cl := tc.Classify(ctx, p)
			if !cl.Classified {
				t.Fatalf("unclassified prompt %q", p)
			}
			margins = append(margins, cl.GeneralKnowledgeMargin)
			t.Logf("%-18s margin=%+.4f  %q", label, cl.GeneralKnowledgeMargin, p)
		}
		sort.Float64s(margins)
		t.Logf("SUMMARY %-18s n=%d min=%+.4f med=%+.4f max=%+.4f",
			label, len(margins), margins[0], margins[len(margins)/2], margins[len(margins)-1])
		return margins[0], margins[len(margins)-1]
	}

	gkMin, _ := measure("GENERAL_KNOWLEDGE", generalKnowledge)
	_, recallMax := measure("PERSONAL_RECALL", personalRecall)
	_, toolMax := measure("TOOL_GROUNDED", toolGrounded)
	_, contMax := measure("CONTINUATION", continuations)

	worstNeg := max(recallMax, toolMax, contMax)
	t.Logf("SEPARATION: gkMin=%+.4f worstNeg=%+.4f gap=%+.4f threshold=%+.4f",
		gkMin, worstNeg, gkMin-worstNeg, TurnGeneralKnowledgeThreshold)

	if worstNeg >= TurnGeneralKnowledgeThreshold {
		t.Fatalf("false positive on negative class: worstNeg=%+.4f >= threshold=%+.4f", worstNeg, TurnGeneralKnowledgeThreshold)
	}
	if gkMin < TurnGeneralKnowledgeThreshold {
		t.Logf("note: lowest general-knowledge prompt (%+.4f) falls below threshold (%+.4f)", gkMin, TurnGeneralKnowledgeThreshold)
	}
}
