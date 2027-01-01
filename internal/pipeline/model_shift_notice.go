package pipeline

import (
	"context"

	"roboticus/internal/db"
	"roboticus/internal/pipeline/modelshift"
)

// annotateModelShiftNotice puts the model-switch notice of this turn on the outcome. The detection
// is in pipeline/modelshift; it reads the model_selection_events ledger through the store.
func (p *Pipeline) annotateModelShiftNotice(ctx context.Context, outcome *Outcome, sessionID, turnID string) {
	if p == nil || p.store == nil || outcome == nil {
		return
	}
	n, ok := modelshift.Detect(ctx, db.NewModelSelectionRepository(p.store), outcome.Model, sessionID, turnID)
	if !ok {
		return
	}
	outcome.ModelShiftFrom = n.From
	outcome.ModelShiftTo = n.To
	if n.Degraded {
		outcome.ModelShiftDegraded = true
	}
	outcome.ModelShiftWarning = n.Warning
}
