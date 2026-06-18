// Code organization: part of package llm, split from coding_assignment.go
// (~500-line cap). Scoring composition + qualitative summary for the
// execution-grounded coding benchmark.
//
// SCORING — compile is a GATE; correctness DOMINATES; format/lint is a small
// component. All inputs to the score are machine axis results (see
// CodingArtifactEvidence); none is an LLM-judge verdict or a model self-report.
package llm

import (
	"fmt"
	"hash/fnv"
)

// exerciseCodingSeed derives a STABLE, recorded seed for an exercise row from
// its assignment ID and prompt, so the randomized correctness oracle is
// reproducible across reruns and rescoring of the same row.
func exerciseCodingSeed(prompt ExercisePrompt) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(prompt.ScoringContract.CodingAssignmentID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(prompt.Prompt))
	return int64(h.Sum64() & 0x7fffffffffffffff)
}

const (
	// codingCorrectnessWeight dominates: a wrong program is the failure that
	// matters most, so correctness carries the bulk of the score.
	codingCorrectnessWeight = 0.80
	// codingFormatLintWeight is the smaller style/static-analysis component,
	// split evenly between gofmt-clean and go-vet-clean.
	codingFormatLintWeight = 0.20
	// codingNonCompileCeiling caps the score when the COMPILE GATE fails. A
	// program that does not build cannot be graded on behavior, so it collapses
	// to near zero regardless of incidental formatting.
	codingNonCompileCeiling = 0.05
)

// composeCodingScore blends the three machine axes into a 0-1 score.
//
//	compile FALSE  -> score gated to <= codingNonCompileCeiling.
//	compile TRUE   -> 0.80*correctnessFraction + 0.20*(0.5*gofmtClean + 0.5*vetClean).
func composeCodingScore(ev CodingArtifactEvidence) float64 {
	if !ev.Compiled {
		// Compile is a hard gate: correctness is already 0 here.
		return codingNonCompileCeiling * ev.CorrectnessFraction // == 0; explicit for intent
	}
	formatLint := 0.0
	if ev.GofmtClean {
		formatLint += 0.5
	}
	if ev.VetCheck == ArtifactEvidencePassed {
		formatLint += 0.5
	}
	score := codingCorrectnessWeight*ev.CorrectnessFraction + codingFormatLintWeight*formatLint
	if score > 1 {
		score = 1
	}
	return score
}

// summarizeCodingAxes produces the QUALITATIVE assessment string. It is a
// human-readable rendering of the machine axis results — derived from numbers,
// never an LLM verdict.
func summarizeCodingAxes(asn CodingAssignment, ev CodingArtifactEvidence) string {
	if !ev.ArtifactFound {
		return "no code artifact found in the response"
	}
	if !ev.Compiled {
		return fmt.Sprintf("%s: artifact does NOT compile (compile gate failed) — correctness ungradable", asn.ID)
	}
	fmtLint := "gofmt-clean"
	if !ev.GofmtClean {
		fmtLint = "gofmt-flagged"
	}
	vet := "vet-clean"
	if ev.VetCheck != ArtifactEvidencePassed {
		vet = "vet-flagged"
	}
	base := fmt.Sprintf("%s: compiles; correctness %.0f%% over %d randomized inputs (seed=%d); %s, %s",
		asn.ID, ev.CorrectnessFraction*100, ev.CorrectnessTotal, ev.Seed, fmtLint, vet)
	if ev.CorrectnessFraction < 1 && ev.FirstFailingInput != "" {
		base += fmt.Sprintf("; first failing input %q -> got %q, want %q",
			ev.FirstFailingInput, ev.FirstFailingOutput, ev.FirstFailingExpected)
	}
	return base
}

// CodingAssignmentID exposure on the scoring contract lets a benchmark matrix
// row route its CODING prompt to an execution-grounded assignment. Defined as a
// method-free helper so the contract struct stays a plain value type; see
// exercise.go for the field.
