package agent

import (
	"context"

	"roboticus/internal/session"
)

// TurnIngestor is the narrow port the loop depends on for post-turn memory
// ingestion. The loop only ever hands a completed turn to memory (one call,
// l.memory.IngestTurn); depending on this single-method interface instead of the
// whole *memory.Manager documents exactly what the loop uses and lets it be
// tested with a fake ingestor (no full memory subsystem required).
//
// *memory.Manager satisfies this interface.
type TurnIngestor interface {
	IngestTurn(ctx context.Context, session *session.Session)
}
