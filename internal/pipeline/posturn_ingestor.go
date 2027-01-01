package pipeline

import (
	"context"

	"roboticus/internal/pipeline/posturn"
)

// postTurn builds the posturn.Ingestor for this pipeline. It is built on each call, so a test
// that sets store, bgWorker or errBus on a Pipeline value sees the change. Ingest reads the
// struct in a background closure, so a field set after the call starts is not seen.
func (p *Pipeline) postTurn() posturn.Ingestor {
	return posturn.Ingestor{
		Store:            p.store,
		Worker:           p.bgWorker,
		ErrBus:           p.errBus,
		Embeddings:       p.embeddingClient(),
		Diag:             p.diagSink(),
		ExecutiveContext: p.buildExecutiveContext,
		Checkpoint:       p.maybeCheckpoint,
	}
}

// PostTurnIngest runs the post-turn memory writers in the background worker.
func (p *Pipeline) PostTurnIngest(ctx context.Context, session *Session, turnID, assistantContent string) {
	p.postTurn().Ingest(ctx, session, turnID, assistantContent)
}
