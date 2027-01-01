package productknowledge

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
)

const ManifestRelativePath = "docs/product-knowledge/manifest.json"

type Service struct {
	root  string
	index *Index
}

func NewService(root string) (*Service, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("product knowledge root is required")
	}
	return newServiceFromFS(os.DirFS(root), root)
}

func newServiceFromFS(fsys fs.FS, rootLabel string) (*Service, error) {
	manifest, err := LoadManifestFS(fsys)
	if err != nil {
		return nil, err
	}
	index, err := BuildIndexFS(fsys, manifest, rootLabel)
	if err != nil {
		return nil, err
	}
	return &Service{root: rootLabel, index: index}, nil
}

// NewServiceFromCandidates resolves the pack from a filesystem candidate root (a fetched pack
// wins for freshness when it is at least as new as the embedded pack) and, failing that, falls
// back to the EMBEDDED pack compiled into the binary. The embedded fallback guarantees a fresh,
// air-gapped install is never blind to its own function/config/operations (KOP-92 (#325)
// offline-first) -- absence of a fetched pack is normal, not an error.
func NewServiceFromCandidates(candidates []string) (*Service, error) {
	envRoot := strings.TrimSpace(os.Getenv("ROBOTICUS_PRODUCT_KNOWLEDGE_ROOT"))
	if envRoot != "" {
		if abs, err := filepath.Abs(envRoot); err == nil {
			envRoot = abs
		}
	}
	if root, err := FindRoot(candidates); err == nil {
		onDiskManifest, merr := LoadManifestFS(os.DirFS(root))
		if merr == nil && (envRoot == "" || root != envRoot) {
			if embeddedManifest, eerr := LoadManifestFS(EmbeddedPackFS()); eerr == nil && isOnDiskPackStale(onDiskManifest, embeddedManifest) {
				log.Warn().
					Str("root", root).
					Str("disk_pack_version", onDiskManifest.PackVersion).
					Str("disk_release", onDiskManifest.Release).
					Str("embedded_pack_version", embeddedManifest.PackVersion).
					Str("embedded_release", embeddedManifest.Release).
					Msg("on-disk product-knowledge pack is older than the embedded pack; using the embedded pack")
				return newServiceFromFS(EmbeddedPackFS(), "embedded")
			}
		}
		svc, serr := NewService(root)
		if serr == nil {
			return svc, nil
		}
		// A fetched pack EXISTS on disk but failed to load (corrupt/truncated/tampered manifest
		// or a missing source doc). Do NOT mask that as success behind the embedded floor -- surface
		// it (no-silent-failures) so the operator learns their fetched pack is broken, then fall back
		// so the agent is not left blind.
		log.Warn().Err(serr).Str("root", root).Msg("fetched product-knowledge pack found but failed to load; falling back to the embedded pack")
	}
	return newServiceFromFS(EmbeddedPackFS(), "embedded")
}

// isOnDiskPackStale returns true when an auto-discovered on-disk pack is strictly older than
// the compiled-in embedded pack. Comparing pack_version first (then release semver when either
// pack_version is absent) prevents a leftover pre-upgrade ~/.roboticus/product-knowledge directory
// from silently shadowing a newer binary's embedded self-knowledge.
func isOnDiskPackStale(onDisk, embedded Manifest) bool {
	if onDisk.PackVersion != "" && embedded.PackVersion != "" {
		if cmp, ok := compareVersionTuple(onDisk.PackVersion, embedded.PackVersion); ok {
			return cmp < 0
		}
	}
	if onDisk.Release != "" && embedded.Release != "" {
		if cmp, ok := compareVersionTuple(onDisk.Release, embedded.Release); ok {
			return cmp < 0
		}
	}
	return false
}

func compareVersionTuple(a, b string) (int, bool) {
	pa, oka := parseVersionTuple(a)
	pb, okb := parseVersionTuple(b)
	if !oka || !okb {
		return 0, false
	}
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1, true
		}
		if va > vb {
			return 1, true
		}
	}
	return 0, true
}

func parseVersionTuple(raw string) ([]int, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, len(out) > 0
}

func (s *Service) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

func (s *Service) SummaryFor(query string, limit int) string {
	if s == nil || s.index == nil {
		return ""
	}
	return s.index.SummaryFor(query, limit)
}

func (s *Service) SourceSummaryFor(query string, limit int) string {
	if s == nil || s.index == nil {
		return ""
	}
	return s.index.SourceSummaryFor(query, limit)
}

func FindRoot(candidates []string) (string, error) {
	seen := map[string]bool{}
	for _, candidate := range candidates {
		for _, root := range candidateAndParents(candidate) {
			if seen[root] {
				continue
			}
			seen[root] = true
			if _, err := os.Stat(filepath.Join(root, ManifestRelativePath)); err == nil {
				return root, nil
			}
		}
	}
	return "", errors.New("product knowledge manifest not found")
}

func CandidateRoots(installedRoot string) []string {
	var roots []string
	if envRoot := strings.TrimSpace(os.Getenv("ROBOTICUS_PRODUCT_KNOWLEDGE_ROOT")); envRoot != "" {
		roots = append(roots, envRoot)
	}
	if installedRoot != "" {
		roots = append(roots, installedRoot)
	}
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
	}
	if exe, err := os.Executable(); err == nil {
		roots = append(roots, filepath.Dir(exe))
	}
	return roots
}

func candidateAndParents(candidate string) []string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return nil
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		abs = candidate
	}
	var roots []string
	for {
		roots = append(roots, abs)
		parent := filepath.Dir(abs)
		if parent == abs {
			return roots
		}
		abs = parent
	}
}
