package llm

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"roboticus/internal/core"
)

// ggufPartStaleAfter bounds how old an abandoned *.gguf.part download file must
// be before OrphanedGGUFs includes it for cleanup. Fresh .part files are skipped
// so an in-progress download is never deleted.
const ggufPartStaleAfter = 30 * time.Minute

// ggufShardRe matches llama.cpp multipart GGUF filenames such as
// "model-q4_k_m-00001-of-00003.gguf".
var ggufShardRe = regexp.MustCompile(`^(.*)-(\d{5})-of-(\d{5})\.gguf$`)

// GGUFFileInfo describes a provisioned model-weight file on disk.
type GGUFFileInfo struct {
	Path      string
	Name      string
	SizeBytes int64
}

// referencedGGUFFiles returns the GGUF filenames that are in active use and must
// never be garbage-collected: the bundled embedder, plus the local chat host
// model (and all sibling shards when the pinned file is a split/multipart GGUF)
// when the bundled chat host is enabled.
func referencedGGUFFiles(cfg *core.Config) map[string]struct{} {
	ref := map[string]struct{}{
		BundledNomicGGUF.File: {},
	}
	if cfg != nil && cfg.Models.LocalChatHost.Enable {
		if f := strings.TrimSpace(cfg.Models.LocalChatHost.GGUF.File); f != "" {
			ref[f] = struct{}{}
			for _, shard := range multipartSiblingShards(f) {
				ref[shard] = struct{}{}
			}
		}
	}
	return ref
}

// multipartSiblingShards expands a split GGUF filename (e.g. foo-00001-of-00003.gguf)
// into all shard filenames (00001..00003) so GC never deletes sibling shards of an
// active pinned multipart model (KOP-58).
func multipartSiblingShards(name string) []string {
	m := ggufShardRe.FindStringSubmatch(name)
	if len(m) != 4 {
		return nil
	}
	total, err := strconv.Atoi(m[3])
	if err != nil || total <= 1 || total > 999 {
		return nil
	}
	prefix := m[1]
	shards := make([]string, 0, total)
	for i := 1; i <= total; i++ {
		shards = append(shards, fmt.Sprintf("%s-%05d-of-%05d.gguf", prefix, i, total))
	}
	return shards
}

// BrokenGGUF describes a *.gguf entry that is present by NAME in the embedder
// directory but does not resolve to real model bytes, in practice a dangling
// symlink left behind when the weights it pointed at were deleted (a link across
// instance trees is the observed case, so a cleanup on one side breaks the other).
type BrokenGGUF struct {
	Path string
	Name string
	// Target is what the link points at, so a report can name what went missing
	// rather than just declaring the entry bad. Empty when the entry is not a link.
	Target string
	// Referenced marks an entry the config PINS (active embedder or enabled chat
	// host). A referenced broken entry must be reported, never reclaimed: deleting
	// it frees nothing and restores nothing, and re-provisioning is the real repair.
	Referenced bool
	// SizeBytes is the ENTRY's own size, for a symlink that is the length of its
	// target path, never the size of the model it names.
	SizeBytes int64
}

// resolvesToWeights reports whether a *.gguf entry resolves to a real regular
// file. os.Stat follows symlinks, so a dangling link fails here while an intact
// one passes, sharing large weights by symlink stays legitimate.
//
// This deliberately checks RESOLUTION only, never file contents. Content
// integrity is already owned by ProvisionGGUF, which verifies the pinned sha256
// and re-downloads on mismatch; a second, weaker content check here would
// duplicate that guarantee in a place that cannot repair it.
func resolvesToWeights(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// OrphanedGGUFs lists *.gguf files in the instance embedder directory that are
// NOT referenced by the active embedder or chat host — the safe-to-reclaim set.
// It NEVER returns a referenced (pinned/active) weight, so a caller deleting the
// result can never remove a model that is in use. A removed orphan is
// re-downloaded automatically by ProvisionGGUF if its model is re-enabled.
//
// Entries that do not resolve to real weights are EXCLUDED and belong to
// BrokenGGUFs instead. They are not orphaned weights: they hold nothing. Filing
// them here put them behind the consent gate that protects multi-gigabyte
// weights, so routine cleanup could never touch a 55-byte dangling pointer and
// two of them sat unreclaimed on a dev instance indefinitely.
func OrphanedGGUFs(cfg *core.Config) ([]GGUFFileInfo, error) {
	// A non-primary instance using a read-only shared GGUF cache must never
	// propose deleting weights owned by the primary or other instances (KOP-173).
	if GGUFCacheReadOnly(cfg) {
		return nil, nil
	}
	dir, entries, err := ggufEntries(cfg)
	if err != nil {
		return nil, err
	}
	referenced := referencedGGUFFiles(cfg)
	var orphans []GGUFFileInfo
	for _, e := range entries {
		if _, ok := referenced[e.Name()]; ok {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if !resolvesToWeights(path) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		orphans = append(orphans, GGUFFileInfo{
			Path:      path,
			Name:      e.Name(),
			SizeBytes: info.Size(),
		})
	}
	// Also include stale *.gguf.part files left behind by failed or aborted downloads (KOP-58).
	if dir != "" {
		if all, readErr := os.ReadDir(dir); readErr == nil {
			cutoff := time.Now().Add(-ggufPartStaleAfter)
			for _, e := range all {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".gguf.part") {
					continue
				}
				path := filepath.Join(dir, e.Name())
				info, statErr := os.Stat(path)
				if statErr != nil || !info.Mode().IsRegular() {
					continue
				}
				if info.ModTime().After(cutoff) {
					continue // active or recently-touched download
				}
				orphans = append(orphans, GGUFFileInfo{
					Path:      path,
					Name:      e.Name(),
					SizeBytes: info.Size(),
				})
			}
		}
	}
	return orphans, nil
}

// BrokenGGUFs lists every *.gguf entry in the instance embedder directory that
// does not resolve to real model bytes, referenced or not.
//
// The referenced ones are the reason this looks at pinned weights at all:
// referencedGGUFFiles shields them from GC by NAME, which is correct but means
// nothing ever examines whether the pinned weight is actually there. Without this,
// a broken pinned weight is invisible to every reclaim path.
func BrokenGGUFs(cfg *core.Config) ([]BrokenGGUF, error) {
	dir, entries, err := ggufEntries(cfg)
	if err != nil {
		return nil, err
	}
	referenced := referencedGGUFFiles(cfg)
	var broken []BrokenGGUF
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if resolvesToWeights(path) {
			continue
		}
		b := BrokenGGUF{Path: path, Name: e.Name()}
		if _, ok := referenced[e.Name()]; ok {
			b.Referenced = true
		}
		if target, err := os.Readlink(path); err == nil {
			b.Target = target
		}
		// lstat: the entry's OWN size. Stat would fail here by definition.
		if info, err := e.Info(); err == nil {
			b.SizeBytes = info.Size()
		}
		broken = append(broken, b)
	}
	return broken, nil
}

// ggufEntries reads the instance embedder directory and returns its *.gguf
// entries. A missing directory is not an error: an instance that has never
// provisioned a weight simply has nothing to scan.
func ggufEntries(cfg *core.Config) (string, []os.DirEntry, error) {
	// REFUSE to enumerate deletion candidates for an instance the config did not
	// name. Both callers exist to produce a list of files to remove, and
	// InstanceDir falls back to the operator's live ~/.roboticus when a config has
	// no database path. That combination deleted 9 GB of production weights from a
	// unit test that passed an empty &Config{}: under an empty config nothing is
	// referenced, so every real weight read as an orphan. Returning nothing is the
	// only safe answer to "which instance's weights should I delete?" when the
	// answer is a guess.
	var dir string
	if cfg != nil && strings.TrimSpace(cfg.Models.GGUFCacheDir) != "" {
		dir = GGUFCacheDir(cfg)
	} else {
		instanceDir, explicit := core.InstanceDirExplicit(cfg)
		if !explicit {
			return "", nil, nil
		}
		dir = filepath.Join(instanceDir, embedderDirName)
	}
	all, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return dir, nil, nil
		}
		return dir, nil, fmt.Errorf("read embedder dir: %w", err)
	}
	var out []os.DirEntry
	for _, e := range all {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".gguf") {
			continue
		}
		out = append(out, e)
	}
	return dir, out, nil
}
