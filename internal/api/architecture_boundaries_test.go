// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestArchitecture_PipelineDoesNotDependOnAPI preserves the dependency DAG:
// API may depend on pipeline, but pipeline must never depend on API.
func TestArchitecture_PipelineDoesNotDependOnAPI(t *testing.T) {
	pipelineDir := repoRootPath("internal", "pipeline")
	fset := token.NewFileSet()
	for _, path := range walkGoFiles(t, pipelineDir) {
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, imp := range f.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			if importPath == "kopos/internal/api" ||
				strings.HasPrefix(importPath, "kopos/internal/api/") {
				t.Errorf("%s imports %s — pipeline must not depend on API", path, importPath)
			}
		}
	}
}

// TestArchitecture_DocsStaySynchronizedOnOffPipelineExemptions verifies the
// approved exemption list is identical across both architecture documents.
func TestArchitecture_DocsStaySynchronizedOnOffPipelineExemptions(t *testing.T) {
	architecture := readRepoFile(t, repoRootPath("ARCHITECTURE.md"))
	rules := readRepoFile(t, repoRootPath("architecture_rules.md"))

	requiredMentions := []string{
		"/api/interview/start",
		"/api/interview/turn",
		"/api/interview/finish",
		"AnalyzeSession",
		"AnalyzeTurn",
		// GroundingJudge.Adjudicate was an approved off-pipeline exemption. The
		// judge is deleted and both documents dropped the row with it; the
		// contract under test is that the two lists stay identical, not that any
		// particular exemption survives.
	}

	for _, phrase := range requiredMentions {
		if !strings.Contains(architecture, phrase) {
			t.Fatalf("ARCHITECTURE.md is missing required exemption text %q", phrase)
		}
		if !strings.Contains(rules, phrase) {
			t.Fatalf("architecture_rules.md is missing required exemption text %q", phrase)
		}
	}
}

// TestArchitecture_PipelineHasNoAppStateReferences ensures the pipeline operates
// through capability interfaces and pipeline-scoped types, not concrete API state.
func TestArchitecture_PipelineHasNoAppStateReferences(t *testing.T) {
	pipelineDir := repoRootPath("internal", "pipeline")
	for _, path := range walkGoFiles(t, pipelineDir) {
		src := readRepoFile(t, path)
		if strings.Contains(src, "AppState") {
			t.Errorf("%s mentions AppState — pipeline must not depend on API state", path)
		}
	}
}

// TestArchitecture_ProductSurfacesDoNotUseInternalREST enforces the app
// boundary: Kopos-owned CLI and TUI code must not use /api/** as an
// internal bus. API routes remain for external integration only.
func TestArchitecture_ProductSurfacesDoNotUseInternalREST(t *testing.T) {
	var violations []string
	scanRoots := []string{
		repoRootPath("cmd"),
		repoRootPath("internal", "tui"),
	}
	for _, root := range scanRoots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				name := d.Name()
				if name == "routes" || name == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, "_test.go") {
				return nil
			}
			ext := filepath.Ext(path)
			if ext != ".go" {
				return nil
			}
			src := readRepoFile(t, path)
			if hasProductRESTLoopbackUse(path, src) {
				rel, relErr := filepath.Rel(repoRootPath(), path)
				if relErr != nil {
					return relErr
				}
				violations = append(violations, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("Kopos-owned product surfaces must not call internal /api/** seams: %s", strings.Join(violations, ", "))
	}

	audit := readRepoFile(t, repoRootPath("docs", "testing", "application-api-boundary-audit.md"))
	for _, phrase := range []string{
		"API routes are external integration surfaces only",
		"zero product-owned Web UI, TUI, or CLI internal API callers",
		"non-REST local/control seams",
	} {
		if !strings.Contains(audit, phrase) {
			t.Errorf("application API-boundary audit is missing surface %q", phrase)
		}
	}
}

func hasProductRESTLoopbackUse(_ string, src string) bool {
	if strings.Contains(src, "cmdutil.APIGet(") ||
		strings.Contains(src, "cmdutil.APIPost(") ||
		strings.Contains(src, "cmdutil.APIDelete(") ||
		strings.Contains(src, "cmdutil.APIPut(") ||
		strings.Contains(src, "cmdutil.APIBaseURL(") ||
		strings.Contains(src, "cmdutil.APIPostSlow(") ||
		strings.Contains(src, "tuiAPIPost(") {
		return true
	}
	for _, line := range strings.Split(src, "\n") {
		// Ollama's management API (/api/tags, /api/pull) is an external provider
		// surface used by `models` model discovery and embedder provisioning, not
		// the kopos internal REST bus this guard protects.
		if strings.Contains(line, `"/api/tags"`) || strings.Contains(line, `'/api/tags'`) ||
			strings.Contains(line, `"/api/pull"`) || strings.Contains(line, `'/api/pull'`) {
			continue
		}
		if strings.Contains(line, `"/api/`) || strings.Contains(line, `'/api/`) {
			return true
		}
	}
	return false
}

// TestArchitecture_MDDocumentsOffPipelineExemption keeps any intentional
// exceptions explicit. The interview flow is the approved off-pipeline path.
func TestArchitecture_MDDocumentsOffPipelineExemption(t *testing.T) {
	arch := readRepoFile(t, repoRootPath("ARCHITECTURE.md"))
	if !strings.Contains(arch, "Off-pipeline") || !strings.Contains(arch, "/api/interview") {
		t.Fatal("ARCHITECTURE.md must document the off-pipeline interview exemption")
	}
}

// offPipelineMarker is the greppable source-side counterpart to the
// ARCHITECTURE.md off-pipeline LLM caller registry. Every file that reaches
// llm.Service.Complete directly (outside the guarded inference path) must carry
// it, so a new un-reviewed direct LLM caller fails the build instead of silently
// bypassing the pipeline's guard chain.
const offPipelineMarker = "APPROVED OFF-PIPELINE LLM CALLER"

// TestArchitecture_DirectLLMCallersAreMarked enforces the off-pipeline LLM caller
// registry: any non-test file under internal/ that constructs an llm.Request and
// calls .Complete must either be the guarded agent executor (agent/loop.go) or
// carry offPipelineMarker. This is the fitness test that prevents the code↔doc
// drift the v1.2.0 audit found (an unmarked turn-analysis caller; a stale
// interview "must not use LLM" clause).
func TestArchitecture_DirectLLMCallersAreMarked(t *testing.T) {
	// The guarded inference path the pipeline drives — NOT an exemption.
	guardedExecutors := map[string]bool{
		filepath.Clean(repoRootPath("internal", "agent", "loop.go")): true,
	}
	for _, path := range walkGoFiles(t, repoRootPath("internal")) {
		clean := filepath.Clean(path)
		slash := filepath.ToSlash(clean)
		// internal/llm owns Complete; internal/pipeline IS the guarded path.
		if strings.Contains(slash, "/internal/llm/") || strings.Contains(slash, "/internal/pipeline/") {
			continue
		}
		if guardedExecutors[clean] {
			continue
		}
		src := readRepoFile(t, path)
		if !strings.Contains(src, "llm.Request{") || !strings.Contains(src, ".Complete(") {
			continue
		}
		if !strings.Contains(src, offPipelineMarker) {
			rel, _ := filepath.Rel(repoRootPath(), clean)
			t.Errorf("%s calls llm.Complete directly but is missing the %q marker — "+
				"document it in the ARCHITECTURE.md off-pipeline LLM caller registry or move it behind pipeline.RunPipeline()",
				filepath.ToSlash(rel), offPipelineMarker)
		}
	}
}

// TestArchitecture_PipelineLLMCallersAreMarked is the internal/pipeline half of the
// off-pipeline registry. TestArchitecture_DirectLLMCallersAreMarked skips that package
// wholesale, because it IS the guarded path, so anything inside it that calls
// llm.Complete on its own escapes the registry — which is how the v1.2.0 audit found
// finding A1. The original subject was the grounding judge, a forgive-only, default-on
// caller that cost one model round trip per turn; it is now deleted. The contract
// outlived it and matters more without it: every surviving direct caller in this package
// is off the response path by design, so a NEW unmarked one is a new per-turn round trip
// and must fail here.
func TestArchitecture_PipelineLLMCallersAreMarked(t *testing.T) {
	found := 0
	for _, path := range walkGoFiles(t, repoRootPath("internal", "pipeline")) {
		src := readRepoFile(t, path)
		if !strings.Contains(src, "llm.Request{") || !strings.Contains(src, ".Complete(") {
			continue
		}
		found++
		if !strings.Contains(src, offPipelineMarker) {
			rel, _ := filepath.Rel(repoRootPath(), filepath.Clean(path))
			t.Errorf("%s calls llm.Complete directly inside internal/pipeline but is missing the %q marker — "+
				"a new per-turn model round trip is a defect; document it in the ARCHITECTURE.md off-pipeline "+
				"LLM caller registry or route it through the agent executor",
				filepath.ToSlash(rel), offPipelineMarker)
		}
	}
	if found == 0 {
		t.Fatal("no direct llm.Complete callers found under internal/pipeline — the sweep is matching nothing; update it to match the code")
	}
}
