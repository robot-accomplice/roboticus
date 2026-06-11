package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBranchCleanupReportDeletesOnlyContainedBranchesWithAllowedPrefix(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "user.name", "Test User")
	writeFile(t, filepath.Join(repo, "README.md"), "initial\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "initial")

	runGit(t, repo, "branch", "develop")
	runGit(t, repo, "branch", "c/v1.1.0-program")
	runGit(t, repo, "branch", "c/v1.1.0-merged")
	runGit(t, repo, "branch", "feat/merged-outside-prefix")
	runGit(t, repo, "branch", "release/v1.0.0")
	runGit(t, repo, "switch", "-c", "c/v1.1.0-unique")
	writeFile(t, filepath.Join(repo, "unique.txt"), "unique\n")
	runGit(t, repo, "add", "unique.txt")
	runGit(t, repo, "commit", "-m", "unique")
	runGit(t, repo, "switch", "c/v1.1.0-program")

	script := filepath.Join(projectRoot(t), "scripts", "branch-cleanup-report.sh")
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is required to exercise branch-cleanup-report.sh")
	}
	if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(bash), `windows\system32\bash.exe`) {
		t.Skip("WSL bash cannot execute Windows working-directory paths for this script test")
	}
	out := runCmd(t, repo, bash, script, "--delete-local")

	requireContains(t, out, "| `c/v1.1.0-merged` | deleted | tip contained in `main` | `git branch -d c/v1.1.0-merged` |")
	requireContains(t, out, "| `feat/merged-outside-prefix` | retained | tip contained in `main`, but outside delete prefixes | none |")
	requireContains(t, out, "| `c/v1.1.0-unique` | retained | unique tip or base unavailable | none |")
	requireContains(t, out, "| `release/v1.0.0` | retained | protected branch | none |")
	requireContains(t, out, "| `c/v1.1.0-program` | retained | protected branch | none |")

	if branchExists(t, repo, "c/v1.1.0-merged") {
		t.Fatal("contained v1.1.0 branch still exists after delete-local")
	}
	for _, branch := range []string{"feat/merged-outside-prefix", "c/v1.1.0-unique", "release/v1.0.0", "c/v1.1.0-program"} {
		if !branchExists(t, repo, branch) {
			t.Fatalf("branch %q should have been retained", branch)
		}
	}
}

func projectRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("resolve project root: %v", err)
	}
	return root
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return runCmd(t, dir, "git", args...)
}

func runCmd(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s failed: %v\n%s", name, strings.Join(args, " "), err, string(out))
	}
	return string(out)
}

func branchExists(t *testing.T, dir, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", branch+"^{commit}")
	cmd.Dir = dir
	return cmd.Run() == nil
}

func requireContains(t *testing.T, text, needle string) {
	t.Helper()
	if !strings.Contains(text, needle) {
		t.Fatalf("output missing %q\n%s", needle, text)
	}
}
