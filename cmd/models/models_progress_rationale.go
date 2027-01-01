// Code organization: part of package models, split from models_progress.go (~500-line cap).
//
// The RATIONALE column: what a benchmark row says about WHY it scored what it did. Kept apart
// from the row/column layout it prints into, because this decides what an operator is told about
// a grade while the rest of models_progress.go decides where the text lands.

package models

import (
	"strings"

	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
)

func formatExerciseFailureDetail(o llm.PromptOutcome) string {
	switch o.OutcomeClass {
	case llm.ExerciseOutcomeProviderTimeout:
		if o.PromptTimeoutMs > 0 {
			return "timeout after " + formatDurationMs(o.PromptTimeoutMs)
		}
		return "model call exceeded configured per-call timeout"
	case llm.ExerciseOutcomeProviderUnreachable:
		if summary := strings.TrimSpace(formatModelStateSummary(o.ModelStateEnd)); summary != "" {
			return summary
		}
		return "provider reachability failed"
	case llm.ExerciseOutcomeCreditExhausted:
		if o.Err != nil {
			return formatExercisePreview(o.Err.Error(), 160)
		}
		return "provider quota or credit exhausted"
	case llm.ExerciseOutcomeProviderSelection:
		if summary := strings.TrimSpace(formatModelStateSummary(o.ModelStateEnd)); summary != "" {
			return "no eligible measured target before provider call" + summary
		}
		return "no eligible measured target before provider call; check model policy or provider configuration"
	case llm.ExerciseOutcomeInvalidRequest,
		llm.ExerciseOutcomeProviderServerError,
		llm.ExerciseOutcomeModelUnavailable,
		llm.ExerciseOutcomeRunnerFailure,
		llm.ExerciseOutcomeTransportError:
		if o.Err != nil {
			return formatExercisePreview(compactBenchmarkError(o.Err.Error()), 260)
		}
	}
	if o.Err != nil {
		return formatExercisePreview(compactBenchmarkError(o.Err.Error()), 120)
	}
	return ""
}

// formatExerciseFailureReason answers the question a failed row actually raises:
// why did this fail? It prefers the grader's own account over the model's prose.
//
// The column used to show the first ~80 characters of the response, which is
// unreadable at that width and answers nothing. Meanwhile the grader had already
// written down exactly why: "no code artifact found in the response" sat in the
// stored evidence for every CODING row while the terminal showed a truncated
// sentence fragment. That is the difference between an operator seeing "the model
// wrote no fenced block" and squinting at prose trying to infer it.
//
// Order matters: the coding benchmark's machine-derived summary is the most
// specific account available, then the rubric's per-expectation reasons, and only
// if the grader recorded nothing at all does the response preview stand in.
// formatExerciseRationale renders WHY a row scored below full marks. A clean A
// needs no explanation, so it gets none: the column exists to point at the rows
// worth arguing with, and a rationale beside every A is noise that hides them.
// An A- keeps its rationale, since the minus IS a deduction and the reason for it
// is exactly what the column is for.
func formatExerciseRationale(o llm.PromptOutcome) string {
	// A ledger fault outranks the top-grade suppression: it does not explain a deduction, it says
	// the grade rests on evidence that could not be read, and that is exactly the row an operator
	// must not take at face value.
	// A framework fault outranks the suppression for the same reason a ledger fault does, and more
	// sharply: it does not say the grade rests on unreadable evidence, it says the framework
	// refused this row's tool call, so the number may not be about the model at all. Suppressing
	// that on a high score is how a framework fault reaches a stored baseline unremarked.
	if o.LedgerFault == "" && o.FrameworkFault == "" &&
		modelbench.QualitativeGradeFromFraction(o.Quality) == modelbench.QualitativeGradeA {
		return ""
	}
	// Stated ahead of the artifact summary: an artifact graded under a refused tool call is
	// evidence about the framework before it is evidence about the code.
	if o.FrameworkFault != "" {
		return o.FrameworkFault
	}
	if o.ArtifactEvidence != nil && strings.TrimSpace(o.ArtifactEvidence.QualitativeSummary) != "" {
		return o.ArtifactEvidence.QualitativeSummary
	}
	if len(o.GradingReasons) > 0 {
		return strings.Join(o.GradingReasons, "; ")
	}
	// A row that failed BEFORE grading was never scored, so there is no rationale to
	// report and saying "no grading rationale recorded" blames the grader for a row it
	// never saw. Name what actually happened instead.
	if o.OutcomeClass != "" && o.OutcomeClass != llm.ExerciseOutcomeCleanPass &&
		o.OutcomeClass != llm.ExerciseOutcomeSlowPass {
		return "not graded: " + formatOutcomeClass(o.OutcomeClass)
	}
	// Scored, below top marks, and silent. This is a defect in the scorer rather than a
	// property of the response, and naming it is the point: silence about the grading is
	// itself the finding, and printing the response here is what hid it before.
	return "no grading rationale recorded"
}
