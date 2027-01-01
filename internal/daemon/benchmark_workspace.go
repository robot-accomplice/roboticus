package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// benchmarkWorkspacesDirName is the directory, sibling to the operator's real
// workspace under the same instance data dir, that holds the per-run scratch
// workspaces `models exercise` writes into. Keeping it inside the instance tree
// means the mechanic's disk domain and the instance's own disk accounting can see
// it, unlike a stray os.TempDir path (see core.CaptureTempPrefix for the same
// reasoning applied to media capture).
const benchmarkWorkspacesDirName = "benchmark-workspaces"

// establishBenchmarkWorkspace creates a fresh, isolated scratch workspace for one
// `models exercise` invocation and prunes older ones down to the retention bound.
//
// The benchmark must never resolve a model-invented write path against the
// operator's live workspace: a run once wrote ~/.roboticus/workspace/Desktop/
// RLDecode.go because a model guessed "Desktop", and worse, whether that write
// succeeded silently moved the score. Redirecting the pipeline's workspace to a
// throwaway directory removes both the pollution and the filesystem variance from
// the measurement. The directory is retained (not deleted on Close) so a failed
// run's artifacts remain for triage; retention keeps the count bounded.
//
// The returned directory is the RUN root. No turn acts in it directly: each turn gets
// its own directory inside it from newBenchmarkTurnWorkspace, and the run root bounds
// the tool sandbox for all of them.
func establishBenchmarkWorkspace(cfg *core.Config) (string, error) {
	base := benchmarkWorkspacesRoot(cfg)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", fmt.Errorf("benchmark runtime: create scratch workspace root %q: %w", base, err)
	}
	// A UTC timestamp prefix makes the directory name sort chronologically, which is
	// what pruneBenchmarkWorkspaces relies on, and says at a glance when the run ran.
	// MkdirTemp's random suffix guarantees uniqueness when two runs start in the same
	// second.
	ts := time.Now().UTC().Format("20060102-150405")
	dir, err := os.MkdirTemp(base, ts+"-")
	if err != nil {
		return "", fmt.Errorf("benchmark runtime: create scratch workspace in %q: %w", base, err)
	}
	pruneBenchmarkWorkspaces(base, resolveBenchmarkRetentionRuns(cfg))
	// Record the path: a failed run's artifacts are only useful for triage if the
	// operator can find where they landed (Rule 14). The exercise command diverts
	// logging to the run's log file, so this line is where the scratch dir is recovered.
	log.Info().Str("dir", dir).Msg("benchmark runtime: model tool writes isolated to a scratch workspace")
	return dir, nil
}

// NewTurnWorkspace creates the workspace for one benchmark turn inside the run's scratch
// root (newBenchmarkTurnWorkspace). Pass it to the prompt and warm-up senders so that no
// scored row sees a file another row wrote. A runtime that acts in the operator's real
// workspace returns "" so its turns keep that workspace. Safe for concurrent use: cloud
// models exercise in parallel.
func (r *BenchmarkRuntime) NewTurnWorkspace() (string, error) {
	if r == nil || r.turnWorkspaceRoot == "" {
		return "", nil
	}
	return newBenchmarkTurnWorkspace(r.turnWorkspaceRoot, r.turnSeq.Add(1))
}

// newBenchmarkTurnWorkspace creates the workspace ONE benchmark turn (a scored row or a
// warm-up) acts in: a new directory inside the run root, seeded with the exercise fixtures.
//
// One workspace per run let a file one row wrote decide the grade of a later row: on
// 2026-12-03 a report written by TOOL_USE row 10 was read and repeated by row 12, which was then
// graded on text it never produced. Emptying a shared directory between rows would not do,
// because cloud models exercise in parallel through one pipeline. Earlier turns' directories are
// kept for triage; seq (the turn's order in the run) leads the name so they sort in run order.
func newBenchmarkTurnWorkspace(runRoot string, seq int64) (string, error) {
	dir, err := os.MkdirTemp(runRoot, fmt.Sprintf("turn-%04d-", seq))
	if err != nil {
		return "", fmt.Errorf("benchmark runtime: create turn workspace in %q: %w", runRoot, err)
	}
	// Seed the files the exercise prompts read. An empty workspace graded every model that
	// called read_file correctly as a tool failure (llm.ExerciseWorkspaceFixtures).
	for rel, content := range llm.ExerciseWorkspaceFixtures {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
			return "", fmt.Errorf("benchmark runtime: seed exercise fixture %q: %w", rel, err)
		}
	}
	return dir, nil
}

// benchmarkWorkspacesRoot is the scratch-workspaces directory for this instance,
// derived from the configured workspace so a non-default workspace location still
// keeps the scratch dirs beside it inside the same instance tree.
func benchmarkWorkspacesRoot(cfg *core.Config) string {
	return filepath.Join(filepath.Dir(cfg.Agent.Workspace), benchmarkWorkspacesDirName)
}

// resolveBenchmarkRetentionRuns resolves the retention bound, applying the 0 = auto
// convention used across the config.
func resolveBenchmarkRetentionRuns(cfg *core.Config) int {
	if n := cfg.Models.BenchmarkWorkspaceRetentionRuns; n > 0 {
		return n
	}
	return core.DefaultBenchmarkWorkspaceRetentionRuns
}

// pruneBenchmarkWorkspaces removes all but the `keep` most-recent scratch
// workspaces under base. Pruning happens on the CLI path (on each run) rather than
// via the daemon's mechanic because `models exercise` is a standalone command: if
// reclamation depended on a running daemon, the directories would grow without
// bound on a host that only ever runs benchmarks. A prune failure is logged, not
// fatal -- it must never abort a measurement -- because the next run reattempts it.
func pruneBenchmarkWorkspaces(base string, keep int) {
	if keep < 1 {
		keep = 1
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		log.Warn().Err(err).Str("dir", base).Msg("benchmark runtime: cannot list scratch workspaces to prune")
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names) // timestamp-prefixed => chronological; oldest first
	for _, name := range names[:len(names)-keep] {
		p := filepath.Join(base, name)
		if err := os.RemoveAll(p); err != nil {
			log.Warn().Err(err).Str("dir", p).Msg("benchmark runtime: failed to prune old scratch workspace")
		}
	}
}
