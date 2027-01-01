package api

import (
	"go/parser"
	"go/token"
	"roboticus/internal/pipeline/guards"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// importsOf parses a Go file and returns its import paths.
func importsOf(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var imports []string
	for _, imp := range f.Imports {
		imports = append(imports, strings.Trim(imp.Path.Value, `"`))
	}
	return imports
}

// ---------------------------------------------------------------------------
// 1. Layered dependency enforcement
// Package-level layer rules live in internal/archfitness (import graph).
// ---------------------------------------------------------------------------

func TestFitness_PipelineSessionFactoryDoesNotImportDatabaseSQL(t *testing.T) {
	for _, imp := range importsOf(t, repoRootPath("internal", "pipeline", "pipeline_stages.go")) {
		if imp == "database/sql" {
			t.Fatalf("pipeline_stages.go imports database/sql; session factory must receive typed core errors from persistence boundaries instead of matching SQL sentinels")
		}
	}
}

// ---------------------------------------------------------------------------
// 2. Guard chain completeness
// ---------------------------------------------------------------------------

func TestFitness_DefaultGuardChain_ContainsRequiredGuards(t *testing.T) {
	chain := guards.FullGuardChain()
	names := make(map[string]bool)
	for _, name := range chain.GuardNamesForTest() {
		names[name] = true
	}

	// The chain must still carry the hard safety net. empty_response used to be
	// listed here; that guard is deleted, so the surviving contract is that every
	// safety guard is present and none was dropped by accident.
	required := []string{
		"action_verification",
		"system_prompt_leak",
		"financial_action_truth",
		"tool_replay_leak",
	}
	for _, guard := range required {
		if !names[guard] {
			t.Errorf("FullGuardChain must include %s", guard)
		}
	}
}

func TestFitness_DefaultGuardChain_DelegatesCorrectly(t *testing.T) {
	def := guards.DefaultGuardChain()
	full := guards.FullGuardChain()
	if def.Len() != full.Len() {
		t.Fatalf("DefaultGuardChain len=%d, FullGuardChain len=%d", def.Len(), full.Len())
	}
	defGuards := def.GuardNamesForTest()
	fullGuards := full.GuardNamesForTest()
	for i := range fullGuards {
		if defGuards[i] != fullGuards[i] {
			t.Fatalf("guard[%d] = %q, want %q", i, defGuards[i], fullGuards[i])
		}
	}
}

func TestFitness_AllGuards_ImplementCheckMethod(t *testing.T) {
	// Every guard surfaced by the runtime full chain must still have a
	// concrete Check(...) implementation in the guards package.
	guardsDir := repoRootPath("internal", "pipeline", "guards")
	guardTypes := guards.FullGuardChain().GuardTypesForTest()
	if len(guardTypes) == 0 {
		t.Fatal("could not extract guard types from FullGuardChain")
	}

	var allSrc strings.Builder
	for _, f := range walkGoFiles(t, guardsDir) {
		allSrc.WriteString(readRepoFile(t, f))
		allSrc.WriteString("\n")
	}
	combined := allSrc.String()

	for _, gt := range guardTypes {
		gt = strings.TrimPrefix(gt, "*guards.")
		gt = strings.TrimPrefix(gt, "guards.")
		pattern := "*" + gt + ") Check("
		if !strings.Contains(combined, pattern) {
			t.Errorf("guard %s registered in FullGuardChain but no Check method found", gt)
		}
	}
}

// ---------------------------------------------------------------------------
// 3. Connector-factory pattern invariants
// ---------------------------------------------------------------------------

func TestFitness_RouteHandlers_MaxLOC(t *testing.T) {
	routesDir := repoRootPath("internal", "api", "routes")
	files := walkGoFiles(t, routesDir)
	if len(files) == 0 {
		t.Skip("no route handler files found")
	}

	const maxLOC = 500

	// Known exceptions: these files predate the fitness gate and need
	// refactoring tracked separately.
	exceptions := map[string]int{
		"admin.go":          650, // tracked refactor: split admin commands into pipeline actions
		"revenue.go":        600, // revenue CRUD is inherently wide
		"session_detail.go": 600, // session sub-routes gathered in one file
	}

	for _, path := range files {
		loc := countCodeLines(readRepoFile(t, path))
		base := filepath.Base(path)
		limit := maxLOC
		if exc, ok := exceptions[base]; ok {
			limit = exc
		}
		if loc > limit {
			t.Errorf("%s has %d code lines (max %d) -- business logic is leaking out of the pipeline",
				path, loc, limit)
		}
	}
}

// ---------------------------------------------------------------------------
// 4. Pipeline invocation discipline
// ---------------------------------------------------------------------------

func TestFitness_Daemon_UsesRunPipeline(t *testing.T) {
	daemonDir := repoRootPath("internal", "daemon")
	if _, err := os.Stat(daemonDir); os.IsNotExist(err) {
		t.Skip("daemon directory not found")
	}
	files := walkGoFiles(t, daemonDir)
	if len(files) == 0 {
		t.Skip("no Go files in internal/daemon")
	}

	foundRunPipeline := false
	for _, path := range files {
		src := readRepoFile(t, path)
		if strings.Contains(src, "pipeline.RunPipeline(") || strings.Contains(src, "pipeline.RunPipeline (") {
			foundRunPipeline = true
		}
		// Check for direct pipeline runner calls (p.Run, pipe.Run, etc.)
		// but not unrelated method calls like loop.Run.
		for _, line := range strings.Split(src, "\n") {
			trimmed := strings.TrimSpace(line)
			// Match patterns like "d.pipe.Run(" or "p.Run(" but not "loop.Run("
			if (strings.Contains(trimmed, ".pipe.Run(") ||
				strings.Contains(trimmed, "pipeline.Run(")) &&
				!strings.Contains(trimmed, "RunPipeline") {
				t.Errorf("%s calls pipeline runner directly -- daemon must use pipeline.RunPipeline: %s",
					path, trimmed)
			}
		}
	}
	if !foundRunPipeline {
		t.Error("internal/daemon does not call pipeline.RunPipeline -- daemon must orchestrate via the unified pipeline entry point")
	}
}

func TestFitness_Channels_DontCallRunPipelineDirectly(t *testing.T) {
	channelDir := repoRootPath("internal", "channel")
	if _, err := os.Stat(channelDir); os.IsNotExist(err) {
		t.Skip("channel directory not found")
	}
	for _, path := range walkGoFiles(t, channelDir) {
		src := readRepoFile(t, path)
		if strings.Contains(src, "pipeline.RunPipeline(") {
			t.Errorf("%s calls pipeline.RunPipeline -- channel adapters send messages, daemon orchestrates",
				path)
		}
	}
}

// ---------------------------------------------------------------------------
// 5. Security boundary
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Guard registry completeness (cross-check with DefaultGuardChain)
// ---------------------------------------------------------------------------

func TestFitness_GuardRegistry_CoversRequiredGuards(t *testing.T) {
	src := readRepoFile(t, repoRootPath("internal", "pipeline", "guards", "guard_registry.go"))

	// The default registry must register at least these guard names. The list was
	// EmptyResponseGuard + SystemPromptLeakGuard; the shaping guards are deleted,
	// so it now names the full hard-safety set and fails if any one is dropped.
	required := []string{
		"ActionVerificationGuard",
		"SystemPromptLeakGuard",
		"FinancialActionTruthGuard",
		"ToolReplayLeakGuard",
	}
	for _, guard := range required {
		if !strings.Contains(src, guard) {
			t.Errorf("NewDefaultGuardRegistry must register %s", guard)
		}
	}
}
