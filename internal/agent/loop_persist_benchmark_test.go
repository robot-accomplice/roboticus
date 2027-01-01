package agent

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/session"
)

type recordingTurnIngestor struct {
	calls int
}

func (r *recordingTurnIngestor) IngestTurn(_ context.Context, _ *session.Session) {
	r.calls++
}

// Regression for #325: Loop.persist must not call IngestTurn when memory
// ingestion is disabled for the turn (PostTurnIngest = false in benchmark turns),
// whether signalled via LoopConfig.DisableMemoryIngest or context.
func TestLoopPersist_RespectsDisableMemoryIngest(t *testing.T) {
	sess := NewSession("bench-1", "default", "system")
	sess.AddUserMessage("Write a file.")

	t.Run("config flag suppresses persist ingest", func(t *testing.T) {
		ing := &recordingTurnIngestor{}
		cfg := DefaultLoopConfig()
		cfg.DisableMemoryIngest = true
		loop := NewLoop(cfg, LoopDeps{Memory: ing})

		loop.persist(context.Background(), sess)
		if ing.calls != 0 {
			t.Fatalf("expected 0 IngestTurn calls when DisableMemoryIngest=true, got %d", ing.calls)
		}
	})

	t.Run("context flag suppresses persist ingest", func(t *testing.T) {
		ing := &recordingTurnIngestor{}
		loop := NewLoop(DefaultLoopConfig(), LoopDeps{Memory: ing})

		loop.persist(core.WithMemoryIngestDisabled(context.Background()), sess)
		if ing.calls != 0 {
			t.Fatalf("expected 0 IngestTurn calls when context disables ingest, got %d", ing.calls)
		}
	})

	t.Run("normal turn still ingests", func(t *testing.T) {
		ing := &recordingTurnIngestor{}
		loop := NewLoop(DefaultLoopConfig(), LoopDeps{Memory: ing})

		loop.persist(context.Background(), sess)
		if ing.calls != 1 {
			t.Fatalf("expected 1 IngestTurn call on normal turn, got %d", ing.calls)
		}
	})
}
