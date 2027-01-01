package daemon

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/db/vecstore"
)

// openVectorIndex opens the memory vector index (internal/db/vecstore) in the instance directory,
// for the retriever's vector leg. It returns nil when the index cannot open: a build without cgo,
// or another process holding the file. The vector leg then reads the row store, which returns the
// same rows, slower; the warning and the retrieval trace say which path ran.
func openVectorIndex(ctx context.Context, cfg *core.Config, store *db.Store) *vecstore.Index {
	path := filepath.Join(core.InstanceDir(cfg), vecstore.FileName)
	ix, err := vecstore.Open(ctx, path, store, cfg.Database.Path)
	if err != nil {
		ev := log.Warn()
		if errors.Is(err, vecstore.ErrUnavailable) {
			ev = log.Info()
		}
		ev.Err(err).Str("path", path).Msg("memory vector index not open; the vector leg reads the row store")
		return nil
	}
	if ix.Recovered != nil {
		log.Warn().Err(ix.Recovered).Str("path", path).Msg("memory vector index could not open; deleted and rebuilt from the row store")
	}
	log.Info().Str("path", path).Msg("memory vector index open")
	return ix
}

// LocalVectorIndex opens the vector index for a process that runs without the daemon (the recall
// evaluation). close releases it; both are no-ops when it did not open.
func LocalVectorIndex(ctx context.Context, cfg *core.Config, store *db.Store) (*vecstore.Index, func()) {
	ix := openVectorIndex(ctx, cfg, store)
	if ix == nil {
		return nil, func() {}
	}
	return ix, func() { _ = ix.Close() }
}
