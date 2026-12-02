// Code organization: part of package pipeline, split from
// pipeline_stages_inference.go (~500-line file cap, ~120-line function cap).
package pipeline

import (
	"context"
	"strings"

	"kopos/internal/pipeline/turndiag"
	"kopos/internal/pipeline/turntext"
)

// scaffoldFilter names one class of framework scaffolding a model can echo back
// instead of answering. All classes share one shape (detect, then either blank
// the answer as a non-answer or strip the leaked lines and keep the authored
// prose), and each was previously written out as its own copy of that shape
// inside the inference stage. They are DATA in one table instead: a new
// scaffold class is an entry here, not a fourth hand-copied branch that can
// silently omit the diagnostics half of the pair.
type scaffoldFilter struct {
	// apply reports the cleaned answer and whether the answer was substantially
	// a scaffold reproduction (a non-answer, routed to empty-response recovery).
	apply func(session *Session, answer string) (cleaned string, isDump bool)
	// Diagnostic identity for the two outcomes. Event names are load-bearing:
	// RCA queries and the soak leak-monitor select on them, so they must stay
	// stable across this table.
	dumpEvent    string
	dumpSummary  string
	dumpDetail   string
	stripEvent   string
	stripSummary string
	stripDetail  string
}

// scaffoldFilters runs in order; each sees the previous filter's output. The
// provenance filter goes first because it matches against the ACTUAL scaffold
// injected this turn (RCA CC-2) and so catches a reshaped or repositioned echo
// wherever it appears; the two rendered-form filters below it are the secondary
// pass that still catches a paraphrase.
var scaffoldFilters = []scaffoldFilter{
	{
		apply: func(session *Session, answer string) (string, bool) {
			return stripScaffoldByProvenance(answer, scaffoldProvenanceStrings(session))
		},
		dumpEvent:   "memory_scaffold_dump_rejected",
		dumpSummary: "framework scaffold echo rejected as a non-answer (provenance match)",
		dumpDetail:  "The final assistant content reproduced the framework scaffold injected this turn (memory/executive context echoed as the reply, matched by provenance rather than by a rendered prefix); it was treated as a non-answer so the standard empty-response recovery applies.",

		stripEvent:   "memory_scaffold_prefix_stripped",
		stripSummary: "leaked framework scaffold stripped from the answer (provenance match)",
		stripDetail:  "A genuine answer carried leaked framework-scaffold lines (matched against the scaffold injected this turn); the scaffold lines were removed and the authored answer preserved (answer fidelity).",
	},
	{
		// Framework memory scaffolding (the "[Memory Index ...]" handle and the
		// raw recalled-record lines it lists) is CONTEXT for the model, never the
		// answer. Strip a leaked leading block (preserving any genuine answer
		// authored after it); blank a raw recalled-record dump so the
		// empty-response recovery treats it as the non-answer it is rather than
		// delivering internal turn metadata as the reply.
		apply: func(_ *Session, answer string) (string, bool) {
			return turntext.SanitizeFrameworkMemoryScaffold(answer)
		},
		dumpEvent:   "memory_scaffold_dump_rejected",
		dumpSummary: "raw recalled-record dump rejected as a non-answer",
		dumpDetail:  "The final assistant content was substantially a raw memory-index / recalled-record dump (framework context echoed as the reply); it was treated as a non-answer so the standard empty-response recovery applies instead of delivering the dump.",

		stripEvent:   "memory_scaffold_prefix_stripped",
		stripSummary: "leaked memory-index scaffold prefix stripped from the answer",
		stripDetail:  "A genuine answer carried a leaked '[Memory Index ...]' framework scaffold prefix; the scaffold block was removed and the authored answer preserved (answer fidelity).",
	},
	{
		// The TOTOF continuation artifact (the TASK / AUTHORITATIVE OBSERVED
		// RESULTS / FINALIZATION INSTRUCTION turn scaffold) is also context, never
		// the answer. A weak model echoes it instead of synthesizing.
		apply: func(_ *Session, answer string) (string, bool) {
			return sanitizeContinuationArtifactScaffold(answer)
		},
		dumpEvent:   "totof_scaffold_dump_rejected",
		dumpSummary: "TOTOF continuation-artifact echo rejected as a non-answer",
		dumpDetail:  "The final assistant content was a full echo of the framework's TOTOF turn scaffold (TASK / AUTHORITATIVE OBSERVED RESULTS / FINALIZATION INSTRUCTION) rather than a synthesized answer; it was treated as a non-answer so the observation-recovery below delivers a clean reply instead of the scaffold.",

		stripEvent:   "totof_scaffold_prefix_stripped",
		stripSummary: "leaked TOTOF scaffold header stripped from the answer",
		stripDetail:  "A genuine answer carried a leaked TOTOF section header (e.g. 'FINALIZATION INSTRUCTION'); the header line was removed and the authored answer preserved (answer fidelity).",
	},
}

// stripLeakedScaffolds runs every scaffold filter over the model's final content
// and records the matching diagnostic for each hit. A dump blanks the answer so
// the caller's empty-response recovery owns it; a strip preserves the authored
// answer with the leaked lines removed.
func (p *Pipeline) stripLeakedScaffolds(ctx context.Context, session *Session, result string, dr *turndiag.TurnDiagnosticsRecorder) string {
	for _, f := range scaffoldFilters {
		cleaned, isDump := f.apply(session, result)
		switch {
		case isDump:
			p.recordScaffoldDiagnostic(ctx, dr, f.dumpEvent, f.dumpSummary, f.dumpDetail,
				map[string]any{"original_head": diagSnippet(result, 200), "original_len": len(result)})
			result = ""
		case cleaned != result:
			p.recordScaffoldDiagnostic(ctx, dr, f.stripEvent, f.stripSummary, f.stripDetail,
				map[string]any{"stripped_len": len(result) - len(cleaned)})
			result = cleaned
		}
	}
	return result
}

func (p *Pipeline) recordScaffoldDiagnostic(ctx context.Context, dr *turndiag.TurnDiagnosticsRecorder, event, summary, detail string, meta map[string]any) {
	if dr == nil {
		return
	}
	dr.RecordEvent(event, "warning", summary, detail, meta)
	p.storeTurnDiagnostics(ctx, dr)
}

// recoverEmptyFinalResponse handles a turn that ended with no authored prose:
// it prefers the authoritative observed tool output over an empty assistant
// message, and fails the turn loudly when there is nothing to deliver.
func (p *Pipeline) recoverEmptyFinalResponse(ctx context.Context, session *Session, result string, dr *turndiag.TurnDiagnosticsRecorder) (string, bool) {
	if strings.TrimSpace(result) != "" {
		return result, true
	}
	if observed := synthesizePipelineResultFromToolObservations(session); observed != "" {
		result = observed
		if dr != nil {
			dr.RecordEvent("response_synthesized_from_observation", "warning",
				"blank final response replaced with observed tool evidence",
				"The model produced no final prose after tool-backed execution, so the pipeline preserved the authoritative observed tool output instead of storing an empty assistant message.",
				map[string]any{"content_len": len(result)},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
	}
	if strings.TrimSpace(result) == "" {
		// An AUTONOMOUS turn has nobody to ask and nobody to read the error. Returning false here
		// raises ErrGuardExhausted at the scheduler, which is the behaviour GuardContext.Autonomous
		// was introduced to prevent and never did, because nothing read the field. A scheduled task
		// that honestly could not do the work should complete ONCE with a truthful account of that,
		// assembled from what actually ran. The event below still records the failure at error
		// severity, so this substitutes an honest answer for an empty one: it does not turn a
		// failed run green.
		if session != nil && session.Autonomous() {
			if denial := honestAutonomousDenial(session); denial != "" {
				if dr != nil {
					dr.RecordEvent("autonomous_turn_denied_honestly", "error",
						"autonomous turn ended with no answer and reported the failure instead of exhausting the guard",
						"The scheduled task could not produce a usable result, so the run completed with a factual account of what it attempted rather than being retried until the guard gave up.",
						map[string]any{
							"failure_class": "empty_standard_finalization",
							"denial_len":    len(denial),
						},
					)
					p.storeTurnDiagnostics(ctx, dr)
				}
				// The framework composed this account of the run, not the model, so it carries the
				// same marker as every other framework-authored answer: a scheduled task's honest
				// denial must not be graded as model output either.
				session.MarkAnswerFrameworkAuthored()
				return denial, true
			}
		}
		if dr != nil {
			dr.RecordEvent("turn_failed", "error",
				"standard inference produced empty assistant content",
				"The model and guard loop ended without a usable answer or authoritative tool observation.",
				map[string]any{"failure_class": "empty_standard_finalization"},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		return "", false
	}
	return result, true
}
