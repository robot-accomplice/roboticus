// Code organization: part of package tools, split from builtins.go (~500-line cap).

package tools

import (
	"errors"
	"fmt"
	"os"
	pathmatch "path"
	"path/filepath"
	"sort"
	"strings"
)

var errGlobLimitReached = errors.New("glob result limit reached")

const maxRecursiveGlobVisitedEntries = 5000

func globFilesWithPattern(fs FileSystem, root, pattern string, limit int) ([]string, bool, error) {
	return globFilesWithPatternBounded(fs, root, pattern, limit, maxRecursiveGlobVisitedEntries)
}

func globFilesWithPatternBounded(fs FileSystem, root, pattern string, limit, maxVisited int) ([]string, bool, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, false, fmt.Errorf("pattern is required")
	}
	if !strings.Contains(pattern, "**") {
		matches, err := fs.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, false, err
		}
		sort.Strings(matches)
		return matches, false, nil
	}

	root = filepath.Clean(root)
	var matches []string
	bounded := false
	visited := 0
	err := fs.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		visited++
		if maxVisited > 0 && visited > maxVisited {
			bounded = true
			return errGlobLimitReached
		}
		if info == nil {
			return nil
		}
		if info.IsDir() {
			// Skip the whole subtree rather than paying its readdir. Never prune the root
			// itself: a caller who points the glob AT node_modules asked for it explicitly,
			// and returning nothing there would be a silent wrong answer.
			if path != root && PruneGeneratedDir(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		ok, err := recursiveGlobMatch(pattern, rel)
		if err != nil {
			return err
		}
		if ok {
			matches = append(matches, path)
			if limit > 0 && len(matches) >= limit {
				bounded = true
				return errGlobLimitReached
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errGlobLimitReached) {
		return nil, false, err
	}
	sort.Strings(matches)
	return matches, bounded, nil
}

func recursiveGlobMatch(pattern, relPath string) (bool, error) {
	patternParts := cleanGlobSegments(pattern)
	pathParts := cleanGlobSegments(relPath)
	return matchGlobSegments(patternParts, pathParts)
}

func cleanGlobSegments(value string) []string {
	value = filepath.ToSlash(filepath.Clean(strings.TrimSpace(value)))
	value = strings.TrimPrefix(value, "./")
	value = strings.Trim(value, "/")
	if value == "" || value == "." {
		return nil
	}
	return strings.Split(value, "/")
}

func matchGlobSegments(patternParts, pathParts []string) (bool, error) {
	if len(patternParts) == 0 {
		return len(pathParts) == 0, nil
	}
	if patternParts[0] == "**" {
		if len(patternParts) == 1 {
			return true, nil
		}
		for i := 0; i <= len(pathParts); i++ {
			ok, err := matchGlobSegments(patternParts[1:], pathParts[i:])
			if err != nil || ok {
				return ok, err
			}
		}
		return false, nil
	}
	if len(pathParts) == 0 {
		return false, nil
	}
	ok, err := pathmatch.Match(patternParts[0], pathParts[0])
	if err != nil || !ok {
		return ok, err
	}
	return matchGlobSegments(patternParts[1:], pathParts[1:])
}
