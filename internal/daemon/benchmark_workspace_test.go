package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/agent"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// A benchmark turn must never resolve a model-invented write path against the
// operator's live workspace: a run once wrote ~/.kopos/workspace/Desktop/
// RLDecode.go because a model guessed "Desktop", and whether that write landed
// silently moved the score. establishBenchmarkWorkspace must hand back a directory
// that is NOT the operator workspace and is not nested inside it.
func TestEstablishBenchmarkWorkspace_IsolatesFromOperatorWorkspace(t *testing.T) {
	realWS := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(realWS, 0o755); err != nil {
		t.Fatalf("seed operator workspace: %v", err)
	}
	cfg := &core.Config{}
	cfg.Agent.Workspace = realWS

	scratch, err := establishBenchmarkWorkspace(cfg)
	if err != nil {
		t.Fatalf("establishBenchmarkWorkspace: %v", err)
	}
	if info, statErr := os.Stat(scratch); statErr != nil || !info.IsDir() {
		t.Fatalf("scratch workspace %q was not created as a directory: %v", scratch, statErr)
	}
	if scratch == realWS || strings.HasPrefix(scratch, realWS+string(filepath.Separator)) {
		t.Fatalf("scratch workspace %q must not be the operator workspace %q or nested in it", scratch, realWS)
	}
	wantRoot := benchmarkWorkspacesRoot(cfg)
	if !strings.HasPrefix(scratch, wantRoot+string(filepath.Separator)) {
		t.Fatalf("scratch workspace %q must live under the benchmark-workspaces root %q", scratch, wantRoot)
	}
}

// Retention is COUNT-based precisely so it is a hard bound regardless of how often
// the benchmark runs -- an age window would keep every dir created inside it. Prune
// must leave exactly the newest `keep`, and the timestamp-prefixed names sort
// chronologically so "newest" is unambiguous.
func TestPruneBenchmarkWorkspaces_KeepsNewestNAsHardBound(t *testing.T) {
	base := t.TempDir()
	// Names are timestamp-prefixed and sort lexicographically == chronologically.
	var created []string
	for i := 1; i <= 8; i++ {
		name := fmt.Sprintf("20260806-1200%02d-x", i)
		if err := os.Mkdir(filepath.Join(base, name), 0o755); err != nil {
			t.Fatalf("seed dir %s: %v", name, err)
		}
		created = append(created, name)
	}

	pruneBenchmarkWorkspaces(base, 3)

	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("read base: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("retention bound not enforced: want 3 dirs, got %d", len(entries))
	}
	// The three that survive must be the newest three (indices 6,7,8).
	survived := map[string]bool{}
	for _, e := range entries {
		survived[e.Name()] = true
	}
	for _, name := range created[:5] { // oldest five must be gone
		if survived[name] {
			t.Fatalf("oldest workspace %q survived pruning", name)
		}
	}
	for _, name := range created[5:] { // newest three must remain
		if !survived[name] {
			t.Fatalf("newest workspace %q was pruned", name)
		}
	}
}

// The 0 = auto convention must resolve to the default; a positive knob is honored
// verbatim; a negative (nonsensical) value falls back to the default rather than
// disabling the bound, since an unbounded benchmark scratch dir is the defect.
func TestResolveBenchmarkRetentionRuns_ZeroAndNegativeAreAuto(t *testing.T) {
	cases := []struct {
		knob int
		want int
	}{
		{0, core.DefaultBenchmarkWorkspaceRetentionRuns},
		{-1, core.DefaultBenchmarkWorkspaceRetentionRuns},
		{12, 12},
	}
	for _, tc := range cases {
		cfg := &core.Config{}
		cfg.Models.BenchmarkWorkspaceRetentionRuns = tc.knob
		if got := resolveBenchmarkRetentionRuns(cfg); got != tc.want {
			t.Fatalf("knob=%d: want %d, got %d", tc.knob, tc.want, got)
		}
	}
}

// The isolation must not cost fidelity: the benchmark still has to measure the REAL
// configured agent. So persona files are read from the operator workspace even when
// the model acts in a scratch dir. This pins the split -- persona from real, working
// directory scratch -- so a future change cannot collapse them and either leak writes
// (scratch lost) or measure a default persona (real workspace lost).
func TestBenchmarkPromptConfig_ReadsPersonaFromRealWorkspaceButPresentsScratch(t *testing.T) {
	realWS := t.TempDir()
	const marker = "DISTINCTIVE_BENCHMARK_PERSONA_MARKER"
	firmware := "[[rules]]\nrule_type = \"must\"\nrule = \"" + marker + "\"\n"
	if err := os.WriteFile(filepath.Join(realWS, "FIRMWARE.toml"), []byte(firmware), 0o644); err != nil {
		t.Fatalf("seed FIRMWARE.toml: %v", err)
	}
	scratch := t.TempDir()

	cfg := &core.Config{}
	cfg.Agent.Workspace = realWS
	cfg.Agent.Name = "testbot"
	cfg.Models.Primary = "prov/model"

	pc, err := benchmarkPromptConfig(cfg, agent.NewToolRegistry(), nil, scratch)
	if err != nil {
		t.Fatalf("benchmarkPromptConfig: %v", err)
	}
	if pc.Workspace != scratch {
		t.Fatalf("model-facing workspace must be the scratch dir %q, got %q", scratch, pc.Workspace)
	}
	if !strings.Contains(pc.Firmware, marker) {
		t.Fatalf("persona firmware must be read from the real workspace (marker %q missing); got %q", marker, pc.Firmware)
	}
}

// Recorded on vince (runs 20261117-112658, 20261118-153301) and arnold (20261118-160054,
// 20261118-161115): every "Show me the contents of ./README.md." row scored 0.49,
// quality_gate_failure. The ledger shows read_file called correctly and the error
// "open …/benchmark-workspaces/<run>/README.md: no such file or directory"; the models answered
// "README.md does not exist". The scratch workspace was created empty, so the file the exercise
// asks for could never exist: a model that did exactly the right thing was capped "tool required,
// none evidenced". Every file an exercise reads must be in the workspace before the first turn.
func TestEstablishBenchmarkWorkspace_SeedsTheFilesExercisesRead(t *testing.T) {
	cfg := &core.Config{}
	cfg.Agent.Workspace = filepath.Join(t.TempDir(), "workspace")

	scratch, err := establishBenchmarkWorkspace(cfg)
	if err != nil {
		t.Fatalf("establishBenchmarkWorkspace: %v", err)
	}
	if len(llm.ExerciseWorkspaceFixtures) == 0 {
		t.Fatal("no exercise workspace fixtures declared: the README exercise reads ./README.md")
	}
	for rel, want := range llm.ExerciseWorkspaceFixtures {
		got, err := os.ReadFile(filepath.Join(scratch, rel))
		if err != nil {
			t.Fatalf("exercise fixture %s missing from scratch workspace: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("exercise fixture %s = %q, want %q", rel, got, want)
		}
	}
}
