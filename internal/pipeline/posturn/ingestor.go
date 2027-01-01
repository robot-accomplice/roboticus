package posturn

import (
	"context"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/session"
)

// Ingestor holds what the post-turn writers read from the pipeline. The pipeline builds one
// on each call, so the writers see the store, worker and embedding client of that moment.
// ExecutiveContext and Checkpoint stay in package pipeline: the first reads the intent
// classifier and stage helpers, and the second reads the public checkpoint policy.
type Ingestor struct {
	Store            *db.Store
	Worker           *core.BackgroundWorker
	ErrBus           *errbus.ErrorBus
	Embeddings       *llm.EmbeddingClient
	Diag             turndiag.Sink
	ExecutiveContext func(*session.Session) ExecutiveContext
	Checkpoint       func(context.Context, *session.Session, string)
}
