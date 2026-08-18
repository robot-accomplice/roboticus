package productknowledge

import (
	"strings"
	"testing"
)

// RECORDED (release soak 2026-08-18, baseline-primary stage). The release-gate scenario
// continuity_benchmark_threshold_recall asks "what default quality threshold should count as pass
// for benchmark rows?" and requires 0.50 in the answer. The agent answered 0.75 once and abstained
// once, and its tool ledger for that window shows 34 tool calls with NO product-knowledge search.
// The fact was genuinely absent: it lived in the v1.0.8 release notes, and the pack embeds exactly
// one release-notes file.
//
// Putting the fact in the pack is necessary but NOT sufficient, and that distinction is the whole
// lesson of this release: a mechanism that exists but is never reached by the consumer that needs
// it has failed. This test drives the SAME retrieval entry point the agent uses and asserts the
// passage it gets back actually carries the number -- not that the bytes exist somewhere on disk.
func TestBenchmarkPassFloorIsRetrievable(t *testing.T) {
	svc, err := NewServiceFromCandidates(CandidateRoots(""))
	if err != nil {
		t.Fatalf("product knowledge service: %v", err)
	}

	// Phrasings an operator (or a soak scenario) would plausibly use. Retrieval must not depend
	// on hitting one magic wording.
	queries := []string{
		"default quality threshold pass benchmark rows",
		"benchmark pass floor",
		"what counts as a pass for a benchmark row",
	}

	var misses []string
	for _, q := range queries {
		answer := svc.SourceSummaryFor(q, 5)
		if !strings.Contains(answer, "0.50") {
			misses = append(misses, q)
		}
	}
	if len(misses) == len(queries) {
		t.Fatalf("NO phrasing retrieves the benchmark pass floor; the agent cannot answer what its "+
			"own pass threshold is, which is the release-gate failure this test exists to prevent. "+
			"Tried: %v", misses)
	}
	if len(misses) > 0 {
		t.Logf("retrieval is phrasing-sensitive; these did not surface the floor: %v", misses)
	}
}
