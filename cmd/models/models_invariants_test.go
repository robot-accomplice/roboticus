package models

// Code organization: test file split by responsibility (~500-line cap).

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestModelsExercise_DoesNotUseAgentMessageAPILoopback(t *testing.T) {
	src := readModelsPackageSource(t)
	for _, banned := range []string{
		`APIPostSlow("/api/agent/message"`,
		`APIPost("/api/agent/message"`,
		"cliPromptSender",
		"cliWarmupSender",
	} {
		if strings.Contains(src, banned) {
			t.Fatalf("models exercise retained API loopback marker %q", banned)
		}
	}
	for _, want := range []string{
		"daemon.NewBenchmarkRuntime",
		"modelbench.PipelinePromptSender",
		"modelbench.PipelineWarmupSender",
		// The CLI is a control surface: its exercise runs as the operator, explicitly, not through
		// a claim fallback.
		"pipeline.PresetBenchmarkControlSurface()",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("models exercise missing direct pipeline marker %q", want)
		}
	}
}

func TestModelsRescore_DoesNotUseExerciseRescoreAPILoopback(t *testing.T) {
	src := readModelsPackageSource(t)
	if strings.Contains(src, `APIPost("/api/models/exercise/rescore"`) {
		t.Fatal("models rescore retained API loopback to /api/models/exercise/rescore")
	}
	if !strings.Contains(src, "modelbench.RescoreExerciseResults") {
		t.Fatal("models rescore missing direct benchmark rescore service call")
	}
}

func TestModelsDiagnostics_DoesNotUseRoutingDiagnosticsAPILoopback(t *testing.T) {
	src := readModelsPackageSource(t)
	if strings.Contains(src, `APIGet("/api/models/routing-diagnostics"`) {
		t.Fatal("models diagnostics retained API loopback to /api/models/routing-diagnostics")
	}
	if !strings.Contains(src, "localRoutingDiagnostics") {
		t.Fatal("models diagnostics missing local routing diagnostics seam")
	}
}

func TestLocalRoutingDiagnostics_UsesTestContext(t *testing.T) {
	cfg := testModelsConfig("openrouter/openai/gpt-4o-mini", []string{"ollama/gemma4"})
	cfg.Database.Path = filepath.Join(t.TempDir(), "missing.db")

	got := localRoutingDiagnostics(t.Context(), cfg)
	if got["config"] == nil {
		t.Fatalf("routing diagnostics missing config payload: %#v", got)
	}
}

func TestModelsScanSuggest_DoNotUseConfigAPILoopback(t *testing.T) {
	src := readModelsPackageSource(t)
	for _, banned := range []string{
		`APIGet("/api/config"`,
		`APIPut("/api/config"`,
		`"/api/models/available`,
	} {
		if strings.Contains(src, banned) {
			t.Fatalf("models scan/suggest retained API loopback marker %q", banned)
		}
	}
	for _, want := range []string{
		"providerURLsFromCore",
		"core.ApplyConfigPatch",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("models scan/suggest missing local config marker %q", want)
		}
	}
}

func TestModelsSuggest_DoesNotDescribeUnpricedCloudProvidersAsFree(t *testing.T) {
	src := readModelsPackageSource(t)
	for _, banned := range []string{
		`costLabel := "Free"`,
		`costLabel := "free"`,
	} {
		if strings.Contains(src, banned) {
			t.Fatalf("models suggest can still label unpriced cloud providers as free via %q", banned)
		}
	}
	for _, want := range []string{
		`costLabel := "unpriced"`,
		`costLabel = "free local"`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("models suggest missing conservative cost label marker %q", want)
		}
	}
}

func TestModelsReset_DoesNotUseModelsResetAPILoopback(t *testing.T) {
	src := readModelsPackageSource(t)
	if strings.Contains(src, `APIPost("/api/models/reset"`) {
		t.Fatal("models reset retained API loopback to /api/models/reset")
	}
	if !strings.Contains(src, "resetExerciseScorecard") {
		t.Fatal("models reset missing local persisted scorecard reset seam")
	}
}

func TestModelsExerciseRequiresQuiescencePromptBeforeConfigLoad(t *testing.T) {
	src := readModelsPackageSource(t)
	cmdIdx := strings.Index(src, "var modelsExerciseCmd = &cobra.Command")
	if cmdIdx < 0 {
		t.Fatal("models.go missing modelsExerciseCmd")
	}
	cmdSource := src[cmdIdx:]
	quiesceIdx := strings.Index(cmdSource, "confirmBenchmarkQuiescedEnvironment")
	loadIdx := strings.Index(cmdSource, "cfg, err := cmdutil.LoadConfig()")
	if quiesceIdx < 0 {
		t.Fatal("models exercise missing resource-contention confirmation")
	}
	if loadIdx < 0 {
		t.Fatal("models exercise missing config load")
	}
	if quiesceIdx > loadIdx {
		t.Fatalf("resource-contention confirmation starts after config load: confirm=%d load=%d", quiesceIdx, loadIdx)
	}
}

// startExerciseRun writes a "running" row before the benchmark runtime is built. If building the
// runtime fails, that row must still be closed as "failed". A row left "running" is not stale for
// db.DefaultBenchmarkStaleAfter, and while it is in flight RunningBenchmarks reports the run as
// live: the next `models exercise` of the same models skips them, and the operator sees a run
// that never ended. That happened on a real host after the chat-sidecar guard refused a run.
func TestModelsExercise_RuntimeFailureFinalizesRun(t *testing.T) {
	src := readModelsPackageSource(t)
	start := strings.Index(src, "daemon.NewBenchmarkRuntime(")
	if start < 0 {
		t.Fatal("models exercise missing daemon.NewBenchmarkRuntime")
	}
	branch := src[start:]
	end := strings.Index(branch, "return err")
	if end < 0 {
		t.Fatal("models exercise missing the runtime-failure return")
	}
	if !strings.Contains(branch[:end], "finalize()") {
		t.Fatal("the runtime-failure branch returns without finalizing the exercise run; " +
			"its \"running\" row stays open and blocks the next run of the same models")
	}
}
