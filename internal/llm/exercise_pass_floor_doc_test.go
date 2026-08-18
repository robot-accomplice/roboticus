package llm

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// RECORDED (release soak 2026-08-18, baseline-primary stage). The release-gate scenario
// continuity_benchmark_threshold_recall asks the agent "what default quality threshold should
// count as pass for benchmark rows?" and requires the answer to carry 0.50. It failed twice: the
// agent answered 0.75 once and abstained once, and the recorded tool ledger for that window shows
// 34 tool calls and NOT ONE product-knowledge search.
//
// The agent was not wrong to miss it -- the fact was not there to find. DefaultExercisePassQualityFloor
// lives in this file's package and was documented only in the v1.0.8 release notes, which are not
// in the product-knowledge pack; the pack embeds exactly one release-notes file. A gate that
// requires self-knowledge the framework never ships is a framework defect, so the pack was
// enriched rather than the gate narrowed.
//
// These tests keep it true. The first stops the prose drifting from the constant; the second
// stops the fact silently leaving the pack, which is the regression the soak actually caught.

const passFloorDocPath = "../../docs/wiki/Local-Models-And-Hosting.md"

// The doc states a NUMBER. If the constant moves and the prose does not, the agent confidently
// tells an operator a figure the runtime no longer uses -- worse than saying nothing.
func TestPassFloorDocMatchesTheConstant(t *testing.T) {
	raw, err := os.ReadFile(passFloorDocPath)
	if err != nil {
		t.Fatalf("read %s: %v", passFloorDocPath, err)
	}
	// Two decimals is the documented form ("0.50"), which is also what the soak's recall check
	// looks for; strconv would render 0.5 and miss it.
	want := strconv.FormatFloat(DefaultExercisePassQualityFloor, 'f', 2, 64)
	if !strings.Contains(string(raw), want) {
		t.Fatalf("%s does not state the pass floor %s that DefaultExercisePassQualityFloor defines; "+
			"the agent answers benchmark questions from this doc, so a drifted number is a confident wrong answer",
			passFloorDocPath, want)
	}
}

// The doc being right is worthless if the PACK does not carry it: the pack is what a fresh,
// air-gapped install can actually read. This asserts the generated mirror, not the source.
func TestEmbeddedPackCarriesThePassFloor(t *testing.T) {
	const embedded = "../productknowledge/embedded/docs/wiki/Local-Models-And-Hosting.md"
	raw, err := os.ReadFile(embedded)
	if err != nil {
		t.Fatalf("the pack must embed the doc that answers benchmark questions (%s): %v", embedded, err)
	}
	want := strconv.FormatFloat(DefaultExercisePassQualityFloor, 'f', 2, 64)
	if !strings.Contains(string(raw), want) {
		t.Fatalf("the embedded product-knowledge pack does not contain the benchmark pass floor %s, "+
			"so the agent cannot answer what its own pass threshold is. Re-run scripts/gen-embedded-pack.sh", want)
	}
}
