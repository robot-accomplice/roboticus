package security

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// pathGrant is one Landlock rule of a split grant. ListOnly grants listing the directory and
// nothing beneath it; otherwise the entry gets the caller's full access.
type pathGrant struct {
	Path     string
	ListOnly bool
}

// splitAroundProtected turns a grant on root into rules that cover everything beneath root except
// the protected paths. Landlock only allows, and a rule on a directory covers its whole subtree,
// so a protected file cannot be carved out of a grant on its ancestor. Instead each ancestor of a
// protected path gets ListOnly, and every other entry beside it gets the full grant (decision
// 2026-12-01, option A). The cost: an entry created later in a ListOnly directory is unreadable.
//
// Paths must be clean and resolved. A protected path need not exist: its ancestors stay ListOnly,
// so a WAL file created after the split is unreadable too.
func splitAroundProtected(root string, protected []string) ([]pathGrant, error) {
	root = filepath.Clean(root)
	var below []string
	for _, p := range protected {
		p = filepath.Clean(p)
		if p == root || isWithin(root, p) {
			return nil, nil // the root is protected, or inside a protected directory
		}
		if isWithin(p, root) {
			below = append(below, p)
		}
	}
	if len(below) == 0 {
		return []pathGrant{{Path: root}}, nil
	}
	return splitDir(root, below, protected)
}

// splitDir lists dir and grants each entry: protected entries nothing, ancestors of a protected
// path a recursive split, the rest the full grant.
func splitDir(dir string, below, protected []string) ([]pathGrant, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("split grant around protected paths: %w", err)
	}
	plan := []pathGrant{{Path: dir, ListOnly: true}}
	for _, e := range entries {
		child := filepath.Join(dir, e.Name())
		var under []string
		isProtected := false
		for _, p := range below {
			if p == child {
				isProtected = true
			} else if isWithin(p, child) {
				under = append(under, p)
			}
		}
		switch {
		case isProtected:
		case len(under) > 0:
			sub, err := splitDir(child, under, protected)
			if err != nil {
				return nil, err
			}
			plan = append(plan, sub...)
		case e.Type()&os.ModeSymlink != 0 && !symlinkIsSafe(child, protected):
			// A Landlock rule opens its path and so follows the link: a link to the keystore, or to
			// a directory above it, would re-grant the keystore under another name.
		default:
			plan = append(plan, pathGrant{Path: child})
		}
	}
	return plan, nil
}

// symlinkIsSafe reports whether granting link cannot reach a protected path. A dangling link is
// not safe: its target may be created later as, or above, a protected path.
func symlinkIsSafe(link string, protected []string) bool {
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		return false
	}
	for _, p := range protected {
		p = filepath.Clean(p)
		if target == p || isWithin(p, target) || isWithin(target, p) {
			return false
		}
	}
	return true
}

// isWithin reports whether path lies strictly beneath dir. Both must be clean and absolute.
func isWithin(path, dir string) bool {
	if dir == string(filepath.Separator) {
		return path != dir && strings.HasPrefix(path, dir)
	}
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}
