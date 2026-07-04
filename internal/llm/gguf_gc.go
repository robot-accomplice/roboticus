package llm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/core"
)

// GGUFFileInfo describes a provisioned model-weight file on disk.
type GGUFFileInfo struct {
	Path      string
	Name      string
	SizeBytes int64
}

// referencedGGUFFiles returns the GGUF filenames that are in active use and must
// never be garbage-collected: the bundled embedder, plus the local chat host
// model when the bundled chat host is enabled.
func referencedGGUFFiles(cfg *core.Config) map[string]struct{} {
	ref := map[string]struct{}{
		BundledNomicGGUF.File: {},
	}
	if cfg != nil && cfg.Models.LocalChatHost.Enable {
		if f := strings.TrimSpace(cfg.Models.LocalChatHost.GGUF.File); f != "" {
			ref[f] = struct{}{}
		}
	}
	return ref
}

// OrphanedGGUFs lists *.gguf files in the instance embedder directory that are
// NOT referenced by the active embedder or chat host — the safe-to-reclaim set.
// It NEVER returns a referenced (pinned/active) weight, so a caller deleting the
// result can never remove a model that is in use. A removed orphan is
// re-downloaded automatically by ProvisionGGUF if its model is re-enabled.
func OrphanedGGUFs(cfg *core.Config) ([]GGUFFileInfo, error) {
	dir := filepath.Join(core.InstanceDir(cfg), embedderDirName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read embedder dir: %w", err)
	}
	referenced := referencedGGUFFiles(cfg)
	var orphans []GGUFFileInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".gguf") {
			continue
		}
		if _, ok := referenced[e.Name()]; ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		orphans = append(orphans, GGUFFileInfo{
			Path:      filepath.Join(dir, e.Name()),
			Name:      e.Name(),
			SizeBytes: info.Size(),
		})
	}
	return orphans, nil
}
