// Package jsonshape describes the wire shape of a JSON value. Read-model
// tests use it to pin the keys and value kinds that the API and the
// dashboard read, so a typed refactor cannot silently change the wire.
package jsonshape

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Paths marshals v and returns one "path:kind" entry per value in the JSON
// tree, sorted and without duplicates. Object keys join with ".", array
// elements share the "[]" segment, and kind is object, array, string,
// number, bool or null. Two values with the same Paths have the same keys,
// the same nesting and the same null-versus-empty choices.
func Paths(v any) ([]string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	walk("$", tree, seen)
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func walk(path string, v any, seen map[string]bool) {
	switch t := v.(type) {
	case map[string]any:
		seen[path+":object"] = true
		for k, child := range t {
			walk(path+"."+k, child, seen)
		}
	case []any:
		seen[path+":array"] = true
		for _, child := range t {
			walk(path+"[]", child, seen)
		}
	case string:
		seen[path+":string"] = true
	case float64:
		seen[path+":number"] = true
	case bool:
		seen[path+":bool"] = true
	case nil:
		seen[path+":null"] = true
	}
}

// UpdateEnv names the environment variable that rewrites golden files. Set
// it only to capture the shape of the code as it is now, then review the
// diff: a changed golden file is a changed API contract.
const UpdateEnv = "JSONSHAPE_UPDATE"

// Golden compares Paths(v) with testdata/wire/<name>.txt, one path per line.
// With UpdateEnv=1 it writes the file instead.
func Golden(t testing.TB, name string, v any) {
	t.Helper()
	got, err := Paths(v)
	if err != nil {
		t.Fatalf("%s: marshal: %v", name, err)
	}
	file := filepath.Join("testdata", "wire", name+".txt")
	if os.Getenv(UpdateEnv) == "1" {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%s: read golden (capture it with %s=1): %v", name, UpdateEnv, err)
	}
	gotSet := map[string]bool{}
	for _, p := range got {
		gotSet[p] = true
	}
	wantSet := map[string]bool{}
	for _, p := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		wantSet[p] = true
		if !gotSet[p] {
			t.Errorf("%s: wire shape lost %s — API clients and the dashboard read it", name, p)
		}
	}
	for _, p := range got {
		if !wantSet[p] {
			t.Errorf("%s: wire shape gained %s — an unreviewed API change", name, p)
		}
	}
}
