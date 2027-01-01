package compaction

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

type stubSummarizer struct {
	fn func(ctx context.Context, chaff string) (string, error)
}

func (s stubSummarizer) Summarize(ctx context.Context, chaff string) (string, error) {
	return s.fn(ctx, chaff)
}

func TestStructuredIterativeDigest_PreservesPMNarrativeAndProof(t *testing.T) {
	eng := NewEngine(nil)
	window := []llm.Message{
		{Role: "user", Content: "Ship release v2.4.1 by 2026-12-20 with migration 224."},
		{Role: "assistant", Content: "Understood, I will prepare release v2.4.1 and verify migration 224 in /Users/ops/deploy.sh while coordinating with the team on all remaining rollout checklists."},
	}

	first, err := eng.Compact(context.Background(), window, 512, CompactOptions{
		Structured: StructuredContext{
			Goal:      "Ship release v2.4.1 by 2026-12-20",
			Progress:  []string{"Migration 224 drafted"},
			Decisions: []string{"Keep schema guard enabled by default"},
			NextSteps: []string{"Run local-ci and tag v2.4.1"},
		},
	})
	if err != nil {
		t.Fatalf("first CompactWithOptions: %v", err)
	}
	if !first.Proof.AllPreserved {
		t.Fatalf("first proof failed: missing=%v", first.Proof.Missing)
	}
	if first.Model != "none" {
		t.Fatalf("expected model=none when model off, got %q", first.Model)
	}
	prevSummary := ExtractStructuredSummary(first.Messages)
	if !strings.Contains(prevSummary, "Goal: Ship release v2.4.1") || !strings.Contains(prevSummary, "Next steps: Run local-ci and tag v2.4.1") {
		t.Fatalf("structured summary missing goal/next steps:\n%s", prevSummary)
	}

	// Second iterative pass receives the previous digest and updates Next steps.
	second, err := eng.Compact(context.Background(), window, 512, CompactOptions{
		Structured: StructuredContext{
			Goal:           "Ship release v2.4.1 by 2026-12-20",
			Progress:       []string{"Migration 224 drafted", "local-ci passed"},
			Decisions:      []string{"Keep schema guard enabled by default"},
			NextSteps:      []string{"Tag v2.4.1 and publish artifacts"},
			PreviousDigest: prevSummary,
		},
	})
	if err != nil {
		t.Fatalf("second CompactWithOptions: %v", err)
	}
	if !second.Proof.AllPreserved {
		t.Fatalf("second proof failed: missing=%v", second.Proof.Missing)
	}
	nextSummary := ExtractStructuredSummary(second.Messages)
	if !strings.Contains(nextSummary, "Previous digest:") || !strings.Contains(nextSummary, "Tag v2.4.1 and publish artifacts") {
		t.Fatalf("iterative digest did not carry previous digest + updated next steps:\n%s", nextSummary)
	}

	// Third iterative pass must NOT nest "Previous digest:" recursively (max 1 level).
	third, err := eng.Compact(context.Background(), window, 512, CompactOptions{
		Structured: StructuredContext{
			Goal:           "Ship release v2.4.1 by 2026-12-20",
			NextSteps:      []string{"Verify published checksums"},
			PreviousDigest: nextSummary,
		},
	})
	if err != nil {
		t.Fatalf("third CompactWithOptions: %v", err)
	}
	thirdSummary := ExtractStructuredSummary(third.Messages)
	if got := strings.Count(thirdSummary, "Previous digest:"); got != 1 {
		t.Fatalf("iterative digest must cap Previous digest nesting at 1 level, got %d:\n%s", got, thirdSummary)
	}
}

func TestHostileSummarizer_CannotDropLoadBearingTokens(t *testing.T) {
	// A hostile summarizer returns empty/unrelated text attempting to erase facts.
	hostile := stubSummarizer{
		fn: func(context.Context, string) (string, error) {
			return "nothing important happened", nil
		},
	}
	eng := NewEngine(hostile)
	window := []llm.Message{
		{Role: "assistant", Content: "Verified 160 markdown files at /etc/roboticus/config.toml with SHA256 deadbeef12345678 and budget 42.50 USD."},
	}

	digest, err := eng.Compact(context.Background(), window, 256, CompactOptions{
		Structured: StructuredContext{
			Goal: "Verify 160 markdown files",
		},
		ModelName: "cheap-hostile-model",
	})
	if err != nil {
		t.Fatalf("CompactWithOptions: %v", err)
	}
	if !digest.Proof.AllPreserved {
		t.Fatalf("proof must preserve all load-bearing tokens even with hostile summarizer; missing=%v", digest.Proof.Missing)
	}
	if digest.Model != "cheap-hostile-model" {
		t.Fatalf("expected model recorded, got %q", digest.Model)
	}
	var combined strings.Builder
	for _, m := range digest.Messages {
		combined.WriteString(m.Content)
		combined.WriteByte('\n')
	}
	for _, token := range []string{"160", "/etc/roboticus/config.toml", "42.50"} {
		if !strings.Contains(combined.String(), token) {
			t.Fatalf("load-bearing token %q missing from digest:\n%s", token, combined.String())
		}
	}
}
