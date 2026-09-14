package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ci-genuine-run.sh is the single source of the "heavy jobs genuinely ran" rule
// shared by the main-push tree-reuse gate (.github/workflows/ci.yml) and the
// release preflight candidate builder (.github/workflows/release.yml). A ci.yml
// run can conclude success while SKIPPING its heavy matrix (the promotion and
// tree-reuse guards), and a workflow whose jobs are all skipped/successful still
// records conclusion=success. Reusing such a run as CI evidence would cite a run
// that TESTED NOTHING — a false green. This script reads a `gh run view --json
// jobs` payload on stdin and exits 0 IFF every required heavy job is present
// with conclusion=success; it exits non-zero (fail-safe: run the full matrix)
// on any skipped/failed/missing heavy job or malformed input.
func runCIGenuineRun(t *testing.T, stdin string) (genuine bool) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	script := filepath.Join(dir, "ci-genuine-run.sh")
	cmd := exec.Command("bash", script)
	cmd.Stdin = strings.NewReader(stdin)
	return cmd.Run() == nil
}

// allHeavyJobs is the canonical set of heavy job names. Tests build payloads
// from this so a drift in the script's required set is caught.
var allHeavyJobs = []string{
	"Lint",
	"Test (ubuntu-latest, db)",
	"Test (ubuntu-latest, rest-1)",
	"Test (ubuntu-latest, rest-2)",
	"Test (macos-latest)",
	"Test (windows-latest)",
	"Integration (Smoke)",
	"Fuzz Crash Gate",
	"Soak + Extended Fuzz",
	"Architecture",
	"Build",
	"Security (govulncheck)",
}

// jobsJSON builds a `gh run view --json jobs` payload where every job in
// allHeavyJobs gets the given conclusion, except names in overrides which get
// their override conclusion. An empty conclusion drops the job entirely.
func jobsJSON(t *testing.T, base string, overrides map[string]string) string {
	t.Helper()
	var entries []string
	for _, name := range allHeavyJobs {
		concl := base
		if o, ok := overrides[name]; ok {
			concl = o
		}
		if concl == "" {
			continue // job absent from the run
		}
		entries = append(entries, `{"name":"`+name+`","conclusion":"`+concl+`"}`)
	}
	return `{"jobs":[` + strings.Join(entries, ",") + `]}`
}

func TestCIGenuineRun_AllHeavyJobsSucceededIsGenuine(t *testing.T) {
	payload := jobsJSON(t, "success", nil)
	if !runCIGenuineRun(t, payload) {
		t.Fatal("expected a run with all heavy jobs successful to be genuine")
	}
}

// The defining false-green case this whole change exists to prevent: a tree-reuse
// (or promotion) main-push run that records conclusion=success but SKIPPED its
// heavy matrix must NOT be treated as genuine evidence.
func TestCIGenuineRun_SkippedMatrixIsNotGenuine(t *testing.T) {
	skipAll := map[string]string{}
	for _, name := range allHeavyJobs {
		skipAll[name] = "skipped"
	}
	payload := jobsJSON(t, "skipped", skipAll)
	if runCIGenuineRun(t, payload) {
		t.Fatal("a run whose heavy matrix was skipped must not be genuine evidence")
	}
}

// A single skipped heavy job is enough to disqualify the run — partial coverage
// is not genuine coverage.
func TestCIGenuineRun_AnySkippedHeavyJobIsNotGenuine(t *testing.T) {
	payload := jobsJSON(t, "success", map[string]string{"Build": "skipped"})
	if runCIGenuineRun(t, payload) {
		t.Fatal("a run with any skipped heavy job must not be genuine evidence")
	}
}

func TestCIGenuineRun_FailedHeavyJobIsNotGenuine(t *testing.T) {
	payload := jobsJSON(t, "success", map[string]string{"Test (windows-latest)": "failure"})
	if runCIGenuineRun(t, payload) {
		t.Fatal("a run with a failed heavy job must not be genuine evidence")
	}
}

// A missing heavy job (e.g. the workflow predates a job, or the matrix leg never
// scheduled) must fail safe to not-genuine.
func TestCIGenuineRun_MissingHeavyJobIsNotGenuine(t *testing.T) {
	payload := jobsJSON(t, "success", map[string]string{"Architecture": ""})
	if runCIGenuineRun(t, payload) {
		t.Fatal("a run missing a heavy job must not be genuine evidence")
	}
}

func TestCIGenuineRun_EmptyOrMalformedInputIsNotGenuine(t *testing.T) {
	for _, in := range []string{"", "not json", `{"jobs":[]}`, `{}`} {
		if runCIGenuineRun(t, in) {
			t.Fatalf("malformed/empty input %q must not be genuine evidence", in)
		}
	}
}
