package productknowledge_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime caller unavailable")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
}
