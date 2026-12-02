package pipeline

import (
	"context"

	"kopos/internal/pipeline/turndiag"
)

// diagSink builds the turndiag.Sink for this pipeline. It is built on each call, so a test
// that sets store or balanceProbe on a Pipeline value sees the change.
func (p *Pipeline) diagSink() turndiag.Sink {
	return turndiag.Sink{Store: p.store, FlushTimeout: persistenceFlushTimeout, BalanceProbe: p.balanceProbe}
}

func (p *Pipeline) storeTurnDiagnostics(ctx context.Context, dr *turndiag.TurnDiagnosticsRecorder) {
	p.diagSink().Flush(ctx, dr)
}

func (p *Pipeline) appendTurnDiagnosticEvent(ctx context.Context, turnID, eventType, status, operatorSummary, userSummary string, details map[string]any) {
	p.diagSink().AppendEvent(ctx, turnID, eventType, status, operatorSummary, userSummary, details)
}
