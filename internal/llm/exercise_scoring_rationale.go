// Code organization: part of package llm, split from exercise_scoring.go (~500-line cap).
//
// The rationale is the scorer's own account of a grade: which dimensions cost the
// row, what they cost, and what the tool ledger recorded. It lives beside the
// scorer rather than in the renderer so the reasons are computed from the same
// weights the score is, and are recorded with the result rather than reconstructed
// for display.

package llm

import (
	"fmt"
	"sort"
)

// Dimension weights for the LEGACY scoring path, the one used by prompts that declare no
// contract. The rationale reads the same constants the score is computed from, so a reweighting
// cannot leave the stated reasons describing the old rubric.
// contractFullMarks is the score at or above which a contract row lost nothing worth stating.
const contractFullMarks = 0.999

const (
	legacyLengthWeight    = 0.4
	legacyRelevanceWeight = 0.3
	legacyStructureWeight = 0.3
)

// Contract term weights. Every term a contract DECLARES adds its weight to both what a response
// can earn and what it could have earned, so the rubric normalizes to 1.0 whatever subset of terms
// a prompt happens to declare. Naming them keeps the two accumulators reading from one source: a
// weight changed in the earn path but not the maximum silently reintroduces a ceiling.
const (
	contractBaseScore              = 0.4
	contractHintsWeight            = 0.3
	contractDirectFormWeight       = 0.15
	contractTerseFactWeight        = 0.05
	contractTerseFactChars         = 32
	contractConversationalWeight   = 0.1
	contractWarmthWeight           = 0.05
	contractToolWeight             = 0.2
	contractNoToolWeight           = 0.1
	contractSpuriousToolPenalty    = 0.25
	contractConcisionWeight        = 0.15
	contractPartialConcisionWeight = 0.05
	contractVerbosityPenalty       = 0.1
)

// materialDeduction is how much of the final score a dimension must cost before
// it is worth naming. Thresholding on POINTS LOST rather than on the raw
// dimension score is what keeps one rule honest across both scoring paths: the
// same 0.85 structure score is a real deduction where structure carries 30% and
// rounding error where it carries 15%.
const materialDeduction = 0.05

type scoredDimension struct {
	label  string
	weight float64
	score  float64
}

// weakDimensions names only the dimensions that materially cost the row, ordered
// by cost so the one worth arguing with reads first. Reporting every dimension
// unconditionally buried the one that mattered in the ones that did not.
//
// The cost is POINTS LOST off the final score, not the raw dimension score: a bare
// 0.20 beside "off-intent response" reads as the deduction while being the
// dimension's mark out of 1, a different and smaller quantity than the 0.24 it
// actually cost. It is carried only when the row ends up with more than one
// reason, which is what priorReasons is for: alone, a cost says nothing the row's
// own score does not already say, and it spends words to do it.
func weakDimensions(priorReasons int, dims ...scoredDimension) []string {
	material := make([]scoredDimension, 0, len(dims))
	for _, d := range dims {
		if d.cost() >= materialDeduction {
			material = append(material, d)
		}
	}
	sort.SliceStable(material, func(i, j int) bool {
		return material[i].cost() > material[j].cost()
	})
	withCost := priorReasons+len(material) > 1
	weak := make([]string, 0, len(material))
	for _, d := range material {
		if withCost {
			weak = append(weak, fmt.Sprintf("%s (-%.2f)", d.label, d.cost()))
		} else {
			weak = append(weak, d.label)
		}
	}
	return weak
}

func (d scoredDimension) cost() float64 { return d.weight * (1 - d.score) }

// toolLedgerFinding states what the tool_calls ledger recorded for a turn that
// earned no tool credit. ToolAttempted separates the two cases that matter and
// that the reader would otherwise have to tell apart from the response text: a
// model that never invoked a tool, and one whose invocation the run did record.
func toolLedgerFinding(ev ResponseEvidence) string {
	if ev.ToolAttempted {
		return "tool ran (ledger) but answer not grounded in its result"
	}
	return "no tool call recorded (ledger)"
}

// capScore applies a ceiling to a score AND records why, returning the capped value.
//
// THE DEFECT THIS CLOSES: every cap was a bare minFloat, and several of them return from the
// scorer immediately, so the cap itself never reached the rationale. A row would show its contract
// deductions and stop, while the number beside them had been forced down by something else
// entirely. A real row read "tool credited on phrasing, ledger silent" next to 0.49, and nothing
// said the 0.49 came from the confabulation guard rather than from the deductions listed.
//
// A cap is the single most important thing to state about a row that has one: it is not a deduction
// among others, it is a ceiling that overrode the rest of the grade. Reporting only what was
// itemized attributes the score to the wrong cause.
//
// Silent when the cap does not bite, so a ceiling above the score adds no noise.
func capScore(score, ceiling float64, reasons *[]string, why string) float64 {
	if score <= ceiling {
		return score
	}
	if reasons != nil {
		*reasons = append(*reasons, why)
	}
	return ceiling
}
