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

func TestIndexDoesNotTreatAgentGreetingAsProductQuestion(t *testing.T) {
	root := repoRoot(t)
	manifest, err := productknowledge.LoadManifest(filepath.Join(root, "docs/product-knowledge/manifest.json"))
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	index, err := productknowledge.BuildIndex(root, manifest)
	if err != nil {
		t.Fatalf("build index: %v", err)
	}

	for _, prompt := range []string{
		"Hello Duncan, how are you?",
		"Good morning Duncan, how's it going?",
		"Duncan, are you there?",
	} {
		if got := index.SummaryFor(prompt, 3); got != "" {
			t.Fatalf("agent greeting should not invoke product knowledge for %q:\n%s", prompt, got)
		}
	}
}

func TestSourceSummarySearchesWhenToolExplicitlyInvoked(t *testing.T) {
	root := repoRoot(t)
	manifest, err := productknowledge.LoadManifest(filepath.Join(root, "docs/product-knowledge/manifest.json"))
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	index, err := productknowledge.BuildIndex(root, manifest)
	if err != nil {
		t.Fatalf("build index: %v", err)
	}

	summary := index.SourceSummaryFor("configure mail with Proton Bridge", 3)
	if !strings.Contains(summary, "docs/wiki/Mail-And-Proton-Bridge.md") {
		t.Fatalf("tool-mediated source search should cite mail source:\n%s", summary)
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

func TestServiceLoadsInstalledRootFromEnvironment(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "docs/product-knowledge/manifest.json", `{
		"schema_version": "1",
		"release": "test",
		"authority": "source_backed",
		"rules": ["do_not_store_derivable_content", "cli_inventory_derives_from_help"],
		"sources": [{
			"id": "agency",
			"path": "docs/wiki/Agency-And-Autonomy.md",
			"audience": "operator",
			"surfaces": ["web_ui"],
			"categories": ["agency", "autonomy"]
		}],
		"derivations": [{
			"id": "cli-help",
			"kind": "cli_help",
			"command": ["roboticus", "--help"],
			"categories": ["cli"]
		}],
		"required_categories": ["agency", "autonomy", "cli"]
	}`)
	writeFile(t, root, "docs/wiki/Agency-And-Autonomy.md", "# Agency and Autonomy\n\nRoboticus agency controls proactive work discovery. Autonomy controls confirmation behavior.\n")
	t.Setenv("ROBOTICUS_PRODUCT_KNOWLEDGE_ROOT", root)

	svc, err := productknowledge.NewServiceFromCandidates(productknowledge.CandidateRoots(filepath.Join(t.TempDir(), "product-knowledge")))
	if err != nil {
		t.Fatalf("NewServiceFromCandidates: %v", err)
	}
	if svc.Root() != root {
		t.Fatalf("service root = %q, want env root %q", svc.Root(), root)
	}
	summary := svc.SummaryFor("How does Roboticus agency differ from autonomy?", 3)
	if !strings.Contains(summary, "docs/wiki/Agency-And-Autonomy.md") {
		t.Fatalf("summary did not use installed source root:\n%s", summary)
	}
}

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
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
