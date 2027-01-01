package compaction

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestCompact_DeduplicatesAssistantEchoesAlreadyCoveredByNewerMessage(t *testing.T) {
	window := []llm.Message{
		{Role: "user", Content: "Ship PR #475 today."},
		{Role: "assistant", Content: "Acknowledged PR #475 for rollout. The unique detail is 99812 files verified."},
		{Role: "assistant", Content: "Repeating again: PR #475 is ready."},
		{Role: "user", Content: "Confirm PR #475 status."},
	}
	d, err := NewEngine(nil).Compact(context.Background(), window, 512)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if !d.Proof.AllPreserved {
		t.Fatalf("proof failed: missing=%v", d.Proof.Missing)
	}
	// The pure echo assistant message ("Repeating again: PR #475 is ready.") must be dropped,
	// while the unique fact ("99812") must survive.
	var asst []string
	for _, m := range d.Messages {
		if m.Role == "assistant" {
			asst = append(asst, m.Content)
		}
	}
	if len(asst) != 1 {
		t.Fatalf("expected 1 non-echo assistant message, got %d: %q", len(asst), asst)
	}
	if !strings.Contains(asst[0], "99812") {
		t.Fatalf("unique fact 99812 dropped: %q", asst[0])
	}
	if strings.Contains(asst[0], "Acknowledged PR #475") {
		t.Fatalf("duplicate echo sentence should have been dropped: %q", asst[0])
	}
}

func TestCompact_LongUserTurnKeepsAskConstraintsEntitiesAndDropsFiller(t *testing.T) {
	longUser := "Please review the deployment plan. " +
		"I was thinking about this earlier while walking around the neighborhood and enjoying the weather outside. " +
		"It really felt like a great afternoon to pause and reflect on everything going on lately. " +
		"We must never compromise efficacy when tuning `compaction.Engine` for Duncan. " +
		"Target release v1.7.0 with 16 messages."

	window := []llm.Message{
		{Role: "user", Content: longUser},
		{Role: "assistant", Content: "Understood."},
	}
	d, err := NewEngine(nil).Compact(context.Background(), window, 512)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if !d.Proof.AllPreserved {
		t.Fatalf("proof failed: missing=%v", d.Proof.Missing)
	}
	var got string
	for _, m := range d.Messages {
		if m.Role == "user" {
			got = m.Content
		}
	}
	for _, keep := range []string{"Please review the deployment plan.", "must never compromise efficacy", "`compaction.Engine`", "v1.7.0", "16"} {
		if !strings.Contains(got, keep) {
			t.Errorf("long user spine dropped load-bearing phrase %q; got: %q", keep, got)
		}
	}
	if strings.Contains(got, "walking around the neighborhood") {
		t.Errorf("long user spine should have dropped pure framing filler; got: %q", got)
	}

	// Negative UserVerbatimMaxRunes disables long-user compaction completely.
	dDisabled, err := NewEngine(nil).Compact(context.Background(), window, 512, CompactOptions{
		UserVerbatimMaxRunes: -1,
	})
	if err != nil {
		t.Fatalf("Compact (disabled): %v", err)
	}
	for _, m := range dDisabled.Messages {
		if m.Role == "user" && m.Content != longUser {
			t.Fatalf("negative UserVerbatimMaxRunes must keep long user turn verbatim")
		}
	}
}
