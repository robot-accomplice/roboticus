package productknowledge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	manifest, err := LoadManifest(filepath.Join(root, ManifestRelativePath))
	if err != nil {
		return nil, err
	}
	index, err := BuildIndex(root, manifest)
	if err != nil {
		return nil, err
	}
	return &Service{root: root, index: index}, nil
}

func NewServiceFromCandidates(candidates []string) (*Service, error) {
	root, err := FindRoot(candidates)
	if err != nil {
		return nil, err
	}
	return NewService(root)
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
