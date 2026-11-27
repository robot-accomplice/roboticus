package archfitness

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// architextDataDir holds the machine-readable architecture record. AGENTS.md
// makes it the architecture source of truth, so a path in it that names
// nothing sends every reader, human or agent, to code that is not there.
const architextDataDir = "docs/architext/data"

// architextPathKey is the schema field that holds repo-relative source paths.
// Other string fields (evidence, href, decisionSource) hold commit lines,
// /tmp soak logs and other historical references that are not expected to
// exist in the tree, so they are out of scope here.
const architextPathKey = "sourcePaths"

// collectSourcePaths walks a decoded JSON value and returns every string
// listed under a sourcePaths key, at any depth.
func collectSourcePaths(v any) []string {
	var out []string
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if k == architextPathKey {
				if list, ok := child.([]any); ok {
					for _, item := range list {
						if s, ok := item.(string); ok {
							out = append(out, s)
						}
					}
				}
				continue
			}
			out = append(out, collectSourcePaths(child)...)
		}
	case []any:
		for _, child := range t {
			out = append(out, collectSourcePaths(child)...)
		}
	}
	return out
}

// missingPaths returns each path that does not exist under root. A glob or
// any other pattern counts as missing: the record must name concrete files or
// directories so this check, and a reader, can follow them.
func missingPaths(root string, paths []string) []string {
	var missing []string
	for _, p := range paths {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	return missing
}

// TestArchitextSourcePathsExist fails when an Architext sourcePaths entry
// names a file or directory that does not exist. KOP-443 found 17 of 321
// such paths: files deleted or split by later work (the verifier, the
// daemon_adapters.go split) and packages that never existed under the
// recorded name (internal/observability, internal/keystore, web/).
func TestArchitextSourcePathsExist(t *testing.T) {
	root := repoRoot()
	dataDir := filepath.Join(root, filepath.FromSlash(architextDataDir))

	total := 0
	var problems []string
	err := filepath.WalkDir(dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		paths := collectSourcePaths(doc)
		total += len(paths)
		rel, _ := filepath.Rel(root, path)
		for _, p := range missingPaths(root, paths) {
			problems = append(problems, rel+": "+p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", architextDataDir, err)
	}

	// A zero count means the walk or the key name broke, not that the record
	// is clean. Without this the test would pass with nothing checked.
	if total == 0 {
		t.Fatalf("found no %q entries under %s; the check is not reading the record", architextPathKey, architextDataDir)
	}
	if len(problems) > 0 {
		t.Errorf("%d of %d Architext source paths do not exist. Fix each to the current path from the code, or remove it:\n  %s",
			len(problems), total, strings.Join(problems, "\n  "))
	}
}

// TestArchitextSourcePathsCheckCanFail proves the collector and the existence
// check catch a bad path on a synthetic record. If either half stopped
// working, the real test above would pass on any record.
func TestArchitextSourcePathsCheckCanFail(t *testing.T) {
	var doc any
	record := `{"nodes":[
		{"id":"real","sourcePaths":["internal/archfitness/","go.mod"]},
		{"id":"gone","nested":{"sourcePaths":["internal/observability/","internal/api/ws_topic_*.go"]}},
		{"id":"prose","evidence":["internal/does/not/matter.go"]}
	]}`
	if err := json.Unmarshal([]byte(record), &doc); err != nil {
		t.Fatal(err)
	}

	paths := collectSourcePaths(doc)
	if len(paths) != 4 {
		t.Fatalf("collected %d paths, want 4 (nested sourcePaths found, other keys ignored): %v", len(paths), paths)
	}

	got := missingPaths(repoRoot(), paths)
	want := []string{"internal/api/ws_topic_*.go", "internal/observability/"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("missing = %v, want %v", got, want)
	}
}
