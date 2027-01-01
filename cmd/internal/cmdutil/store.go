package cmdutil

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// openResolved opens the state database from an already-loaded config — the
// shared core of every read-side store helper. When required, an unset path
// falls back to the default and a missing database is a clean error (never a
// silently-created empty file). When not required, an unset/absent database
// yields (nil, no-op, nil) for read surfaces that render an empty state. The
// returned close func is always safe to call.
func openResolved(cfg core.Config, required bool) (*db.Store, func(), error) {
	noop := func() {}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		if !required {
			return nil, noop, nil
		}
		dbPath = core.DefaultConfig().Database.Path
	}
	if _, err := os.Stat(dbPath); err != nil {
		if required {
			return nil, noop, fmt.Errorf("state database not found at %s: %w", dbPath, err)
		}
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

// OpenStoreFromConfig opens the state store from an ALREADY-loaded config — for
// internal helpers that receive cfg as a parameter and must honor that exact cfg
// rather than re-loading it. required selects error-on-missing (with default-path
// fallback) vs nil-on-absent. The returned close func is always safe to call.
func OpenStoreFromConfig(cfg core.Config, required bool) (*db.Store, func(), error) {
	return openResolved(cfg, required)
}

// OpenStore opens the configured state database for commands that REQUIRE it.
// The path is resolved from config, falling back to the default when unset, and
// a missing database is a clean error rather than a silently-created empty file.
//
// This is the single store-lifecycle chokepoint for cmd/* (CA2): commands no
// longer each reimplement LoadConfig + path-resolution + db.Open + close.
func OpenStore() (*db.Store, func(), error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	return openResolved(cfg, true)
}

// OpenStoreOptional behaves like OpenStore but treats an absent database as a
// non-error: read surfaces that render an empty state get (nil, no-op, nil) when
// no path is configured or the file does not exist. Callers MUST handle a nil store.
func OpenStoreOptional() (*db.Store, func(), error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	return openResolved(cfg, false)
}

// OpenStoreWithConfig is OpenStore for the common CLI case where the command also
// needs the resolved config (it reads config-derived fields AND queries the
// store). Returning the loaded config avoids a second LoadConfig and dedupes the
// store+config opener that several cmd/* packages each reimplemented.
func OpenStoreWithConfig() (*db.Store, core.Config, func(), error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, cfg, func() {}, err
	}
	store, closeStore, err := openResolved(cfg, true)
	return store, cfg, closeStore, err
}

// OpenStoreOptionalWithConfig is OpenStoreOptional plus the resolved config.
func OpenStoreOptionalWithConfig() (*db.Store, core.Config, func(), error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, cfg, func() {}, err
	}
	store, closeStore, err := openResolved(cfg, false)
	return store, cfg, closeStore, err
}

// OpenRuntimeStore opens — CREATING if absent — the state database, ensuring the
// parent directory exists first (except for the :memory: sentinel). It is for
// commands that legitimately bring up or write to a possibly-fresh DB: booting a
// local pipeline runtime (media/tui), or ingesting/migrating data. The caller
// supplies the resolved config (runtime callers also pass it to
// daemon.NewLocalPipelineRuntime). Unlike OpenStore, a missing database is
// created rather than an error. The returned close func is always safe to call.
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

// StoreExecer adapts a *db.Store to core.DBExecer while PRESERVING a true nil interface.
//
// OpenStoreFromConfig/OpenStoreOptional legitimately return a nil *db.Store (no configured path,
// or no database file). Passing that nil pointer straight into an interface-typed parameter
// produces the classic Go typed-nil: a NON-nil interface holding a nil pointer. Every downstream
// `if store != nil` guard -- including the audit-trail write in config_service.go -- then passes,
// and the first method call dereferences the nil receiver and panics.
//
// Callers that hand an optional store to an interface parameter MUST route it through here.
func StoreExecer(store *db.Store) core.DBExecer {
	if store == nil {
		return nil
	}
	return store
}
