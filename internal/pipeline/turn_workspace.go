package pipeline

import (
	"fmt"
	"path/filepath"
	"strings"
)

// resolveTurnWorkspace returns the workspace one turn acts in: the override when it is set,
// else the pipeline's configured root.
//
// The override exists so a caller can give one turn a directory that no other turn writes to
// (the benchmark gives each scored row and each warm-up its own; see Input.Workspace). It can
// only NARROW the sandbox: it must be an absolute path at or under the configured root. An
// override outside the root would move every relative tool path, the direct stages and the
// model's stated workspace to a place the operator never configured, so it is refused, as is
// any override when no root is configured.
//
// The check is lexical and case-sensitive. That is stricter than pathWithin, which folds case,
// on purpose: on a case-sensitive volume a case-folded match could accept a different directory.
func resolveTurnWorkspace(root, override string) (string, error) {
	if strings.TrimSpace(override) == "" {
		return root, nil
	}
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("turn workspace %q refused: no workspace root is configured to hold it", override)
	}
	if !filepath.IsAbs(override) {
		return "", fmt.Errorf("turn workspace %q refused: it must be an absolute path", override)
	}
	cleanRoot := filepath.Clean(root)
	cleanOverride := filepath.Clean(override)
	rel, err := filepath.Rel(cleanRoot, cleanOverride)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("turn workspace %q refused: it is outside the workspace root %q", override, root)
	}
	return cleanOverride, nil
}
