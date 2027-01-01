// Code organization: part of package pluginstate, split from registry.go (~500-line cap).
package pluginstate

import (
	"context"
	"os"
	"path/filepath"

	"roboticus/internal/pkgfetch"
)

// fetchPluginSource downloads and extracts a plugin source archive and returns the
// directory containing its manifest. The download/extract/zip-bomb/path-traversal
// guards live in the shared pkgfetch package (also used by app install).
func fetchPluginSource(ctx context.Context, sourceURL, sourceSubdir string) (string, func(), error) {
	return pkgfetch.FetchAndExtract(ctx, sourceURL, sourceSubdir, pluginManifestFiles)
}

// hasPluginManifest reports whether dir contains a plugin manifest file.
func hasPluginManifest(dir string) bool {
	for _, name := range pluginManifestFiles {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}
