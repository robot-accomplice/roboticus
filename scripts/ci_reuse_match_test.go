package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ci-reuse-match.sh is the single source of the CI-reuse decision used by both
// the release preflight and the main-push CI gate: reuse a prior green CI run's
// evidence IFF that run's commit git-tree is byte-identical to the candidate's
// tree. Exact tree equality is the only safe key — a develop->main merge commit
// (or a doc-only delta already on develop) has a new commit SHA but the same
// tree, so SHA-keyed reuse re-runs the full race for no gain, while tree-keyed
// reuse correctly reuses it. A real code change yields a different tree, so the
// matrix still runs. The script reads "tree<TAB>url" candidate lines on stdin
// and prints the first url whose tree matches the target tree (arg 1); it exits
// non-zero with no output when nothing matches.
func runCIReuseMatch(t *testing.T, targetTree, stdin string) (stdout string, matched bool) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	script := filepath.Join(dir, "ci-reuse-match.sh")
	cmd := exec.Command("bash", script, targetTree)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err == nil
}

func TestCIReuseMatch_ReusesOnExactTreeMatch(t *testing.T) {
	stdin := strings.Join([]string{
		"aaa111\thttps://example.test/run/1",
		"bbb222\thttps://example.test/run/2",
	}, "\n")
	url, matched := runCIReuseMatch(t, "bbb222", stdin)
	if !matched {
		t.Fatal("expected a tree match, got none")
	}
	if url != "https://example.test/run/2" {
		t.Fatalf("matched wrong run url %q", url)
	}
}

func TestCIReuseMatch_ReturnsFirstMatchingCandidate(t *testing.T) {
	stdin := strings.Join([]string{
		"deadbeef\thttps://example.test/run/older",
		"deadbeef\thttps://example.test/run/newer",
	}, "\n")
	url, matched := runCIReuseMatch(t, "deadbeef", stdin)
	if !matched || url != "https://example.test/run/older" {
		t.Fatalf("expected first matching candidate, got matched=%v url=%q", matched, url)
	}
}

func TestCIReuseMatch_NoMatchWhenTreeDiffers(t *testing.T) {
	stdin := strings.Join([]string{
		"aaa111\thttps://example.test/run/1",
		"bbb222\thttps://example.test/run/2",
	}, "\n")
	url, matched := runCIReuseMatch(t, "ccc333", stdin)
	if matched {
		t.Fatalf("expected no reuse when no tree matches, got url %q", url)
	}
	if url != "" {
		t.Fatalf("expected empty output on no match, got %q", url)
	}
}

func TestCIReuseMatch_NoMatchOnEmptyCandidateList(t *testing.T) {
	if url, matched := runCIReuseMatch(t, "aaa111", ""); matched || url != "" {
		t.Fatalf("expected no reuse on empty candidate list, got matched=%v url=%q", matched, url)
	}
}

// A blank target tree must never match — an unresolved tree must not be allowed
// to coincidentally reuse a candidate with an empty field and skip the matrix.
func TestCIReuseMatch_BlankTargetNeverMatches(t *testing.T) {
	stdin := "\thttps://example.test/run/blank\nbbb222\thttps://example.test/run/2"
	if url, matched := runCIReuseMatch(t, "", stdin); matched || url != "" {
		t.Fatalf("blank target tree must not match, got matched=%v url=%q", matched, url)
	}
}
