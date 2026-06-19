package cmdutil

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// OpenStore opens the configured state database for commands that REQUIRE it.
// The path is resolved from config, falling back to the default when unset, and
// a missing database is a clean error rather than a silently-created empty file.
// The returned close func is always safe to call (a no-op on error).
//
// This is the single store-lifecycle chokepoint for cmd/* (CA2): commands no
// longer each reimplement LoadConfig + path-resolution + db.Open + close.
func OpenStore() (*db.Store, func(), error) {
	noop := func() {}
	cfg, err := LoadConfig()
	if err != nil {
		return nil, noop, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		dbPath = core.DefaultConfig().Database.Path
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil, noop, fmt.Errorf("state database not found at %s: %w", dbPath, err)
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return nil, noop, fmt.Errorf("open database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

// OpenRuntimeStore opens — CREATING if absent — the state database for commands
// that boot a local pipeline runtime, ensuring the parent directory exists
// first (except for the :memory: sentinel). The caller supplies the resolved
// config (it typically also passes cfg to daemon.NewLocalPipelineRuntime).
// Unlike OpenStore, a missing database is created rather than an error, because
// these commands legitimately bring up a fresh runtime. The returned close func
// is always safe to call.
func OpenRuntimeStore(cfg *core.Config) (*db.Store, func(), error) {
	noop := func() {}
	if cfg == nil {
		return nil, noop, fmt.Errorf("open runtime database: nil config")
	}
	if cfg.Database.Path != ":memory:" {
		if err := EnsureParentDir(cfg.Database.Path); err != nil {
			return nil, noop, fmt.Errorf("prepare runtime database path: %w", err)
		}
	}
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		return nil, noop, fmt.Errorf("open runtime database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

// OpenStoreOptional behaves like OpenStore but treats an absent database as a
// non-error: read surfaces that render an empty state get (nil, no-op, nil) when
// no path is configured or the file does not exist. Other stat/open failures are
// still surfaced. Callers MUST handle a nil store.
func OpenStoreOptional() (*db.Store, func(), error) {
	noop := func() {}
	cfg, err := LoadConfig()
	if err != nil {
		return nil, noop, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		return nil, noop, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, noop, nil
		}
		return nil, noop, fmt.Errorf("read state database: %w", err)
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return nil, noop, fmt.Errorf("open state database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}
