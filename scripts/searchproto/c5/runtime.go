package main

import (
	"github.com/ncruces/go-sqlite3"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

// The sqlite-vec WebAssembly build uses atomic instructions; wazero runs them only when the
// threads feature is on. Memory is capped as the ncruces driver does by default (4 GiB).
func init() {
	sqlite3.RuntimeConfig = wazero.NewRuntimeConfig().
		WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesThreads).
		WithMemoryLimitPages(65536)
}
