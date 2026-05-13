package productknowledge_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/productknowledge"
)

func TestManifestValidatesSourceBackedKnowledgeGate(t *testing.T) {
	root := repoRoot(t)
	manifest, err := productknowledge.LoadManifest(filepath.Join(root, "docs/product-knowledge/manifest.json"))
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	if err := productknowledge.ValidateManifest(root, manifest); err != nil {
		t.Fatalf("validate manifest: %v", err)
	}
}

func TestManifestDoesNotStoreDerivedDocumentationContent(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "docs/product-knowledge/manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	forbidden := map[string]bool{
		"body":               true,
		"commandDescription": true,
		"content":            true,
		"docContent":         true,
		"excerpt":            true,
		"markdown":           true,
		"snippet":            true,
		"text":               true,
	}
	var walk func(path string, value any)
	walk = func(path string, value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, nested := range typed {
				if forbidden[key] {
					t.Fatalf("manifest stores derivable documentation field %q at %s", key, path)
				}
				walk(path+"."+key, nested)
			}
		case []any:
			for _, nested := range typed {
				walk(path+"[]", nested)
			}
		}
	}
	walk("$", raw)
}

func TestIndexReturnsSourceBackedRoboticusKnowledge(t *testing.T) {
	root := repoRoot(t)
	manifest, err := productknowledge.LoadManifest(filepath.Join(root, "docs/product-knowledge/manifest.json"))
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	index, err := productknowledge.BuildIndex(root, manifest)
	if err != nil {
		t.Fatalf("build index: %v", err)
	}

	summary := index.SummaryFor("How do I configure Roboticus mail with Proton Bridge?", 3)
	if summary == "" {
		t.Fatal("expected product knowledge summary")
	}
	for _, want := range []string{
		"Source-backed Roboticus product knowledge",
		"docs/wiki/Mail-And-Proton-Bridge.md",
		"runtime evidence",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}
}

func TestIndexDoesNotHijackGenericQuestions(t *testing.T) {
	root := repoRoot(t)
	manifest, err := productknowledge.LoadManifest(filepath.Join(root, "docs/product-knowledge/manifest.json"))
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	index, err := productknowledge.BuildIndex(root, manifest)
	if err != nil {
		t.Fatalf("build index: %v", err)
	}

	if got := index.SummaryFor("How do I configure mail with Proton Bridge?", 3); got != "" {
		t.Fatalf("generic mail question should not be hijacked:\n%s", got)
	}
}

func TestServiceFindsRootFromChildDirectory(t *testing.T) {
	root := repoRoot(t)
	child := filepath.Join(root, "docs", "testing")

	svc, err := productknowledge.NewServiceFromCandidates([]string{child})
	if err != nil {
		t.Fatalf("NewServiceFromCandidates: %v", err)
	}
	if svc.Root() != root {
		t.Fatalf("service root = %q, want %q", svc.Root(), root)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime caller unavailable")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
}
