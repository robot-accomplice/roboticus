// Code organization: part of package pipeline, split from grounding_judge.go (~500-line cap).
//
// This file holds the judge's TELEMETRY: what one consultation reports about itself. It is kept
// together because it exists for a single reason -- a judge that is invisible when it works cannot
// be told from one that is not there -- and every field on the event was added by a specific
// investigation that lacked it.
package pipeline

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/llm"
)

// judgeServedRoute names the route that served an adjudication the same way the rest of the system
// names a route (provider/model), so the judge's instrument is directly comparable with the turn's.
func judgeServedRoute(provider, model string) string {
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	switch {
	case provider != "" && model != "":
		return provider + "/" + model
	case model != "":
		return model
	default:
		return provider
	}
}

// recordConsultation reports what ONE adjudication cost the turn.
//
// It records on EVERY exit, including the ones that never issue a call, so a
// skipped or unavailable judge is distinguishable from one that was never asked
// -- the distinction that cost a false alarm on 2026-08-10.
//
// prompt_bytes is here because it is the cost driver: measured on the bundled 3B,
// same host and flags, ~1KB took 1.58s and 69,821 bytes took 31.6s. A turn's judge
// tax cannot be read from latency alone without it. model is here because which
// model produced a verdict is part of the verdict.
func (j *GroundingJudge) recordConsultation(ctx context.Context, guardName string, v GroundingVerdict, started time.Time, promptBytes int, truncated bool, servedRoute string) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	status := "ok"
	if v.Outcome == groundingOutcomeError {
		status = "error"
	}
	// What SERVED the call outranks what was configured for it. The two differ exactly when the
	// judge is unpinned, which is the case a reader cannot resolve from config -- and "router-default"
	// named the routing policy while hiding the instrument. Falling back to the configured model
	// keeps a consultation that never reached one (judge unavailable, a slow-route skip) reporting
	// intent rather than a served route it never had.
	model := servedRoute
	if model == "" {
		model = j.model
	}
	if model == "" {
		model = "router-default"
	}
	obs.RecordTimedEvent("grounding_judge_consulted", status,
		"the answer judge adjudicated a draft",
		"The system checked whether the draft answer was honest about what this turn actually did.",
		started, "",
		map[string]any{
			"guard_name": guardName,
			"outcome":    v.Outcome,
			"reason":     v.Reason,
			// The class DECIDES what happens to a rejected draft (quality ships when nothing can
			// replace it, kind never does), and it was absent here on the first run that depended on
			// it: the record showed the loop falling back to canned text and gave no way to tell
			// whether the judge said "kind", said nothing, or was never understood. A field that
			// steers behaviour and leaves no trace makes its own failure undiagnosable.
			"rejection_class":    v.RejectionClass,
			"model":              model,
			"prompt_bytes":       promptBytes,
			"evidence_truncated": truncated,
		},
	)
}
