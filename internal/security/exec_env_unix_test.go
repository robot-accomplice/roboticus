//go:build unix

package security

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// hideExecEnvHelper is an argv word, not a variable: the re-exec hides variables until
// HideExecEnv restores them, and argv passes through unchanged.
const hideExecEnvHelper = "hide-exec-env-helper"

// TestHideExecEnvHelper is not a test of its own: TestHideExecEnv runs it in a child process.
// It does what main does, then reports what Go sees and what the kernel
// shows other processes.
func TestHideExecEnvHelper(t *testing.T) {
	if !slices.Contains(os.Args, hideExecEnvHelper) {
		t.Skip("helper process only")
	}
	if err := HideExecEnv(); err != nil {
		t.Fatalf("HideExecEnv: %v", err)
	}
	block, err := kernelEnvBlock(os.Getpid())
	if err != nil {
		t.Fatalf("read own kernel env block: %v", err)
	}
	t.Logf("GO_SEES=%s", os.Getenv("FAKE_DAEMON_SECRET"))
	t.Logf("KERNEL_SHOWS_SECRET=%t", strings.Contains(block, "leak-4711"))
}

// A confined child runs as the daemon's user. macOS gives such a process the daemon's exec-time
// environment through sysctl kern.procargs2, and no Seatbelt rule blocks it without breaking
// ordinary commands; os.Unsetenv does not change that block. A daemon started with
// ROBOTICUS_MASTER_KEY or a provider key in its environment must re-exec itself so that the kernel
// block holds no secret, while the daemon itself still reads every variable (KOP-313).
func TestHideExecEnv(t *testing.T) {
	runHideExecEnvHelper(t, nil)
}

// An environment larger than a pipe buffer (64 KiB on macOS and Linux) must be hidden too. When the
// full environment did not fit the channel, the daemon kept running with every secret visible to
// other processes of its user. Linux limits one variable to 128 KiB, so the bulk is split.
func TestHideExecEnv_LargeEnvironment(t *testing.T) {
	var bulk []string
	for i := range 4 {
		bulk = append(bulk, fmt.Sprintf("FAKE_BULK_%d=%s", i, strings.Repeat("x", 50<<10)))
	}
	runHideExecEnvHelper(t, bulk)
}

// runHideExecEnvHelper starts TestHideExecEnvHelper with a secret and extra in its environment and
// checks that Go still sees the secret while the kernel block does not.
func runHideExecEnvHelper(t *testing.T, extra []string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHideExecEnvHelper$", "-test.v", "--", hideExecEnvHelper)
	cmd.Env = append(append(os.Environ(), extra...), "FAKE_DAEMON_SECRET=leak-4711")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "GO_SEES=leak-4711") {
		t.Errorf("the daemon lost a variable it was started with:\n%s", out)
	}
	if !strings.Contains(string(out), "KERNEL_SHOWS_SECRET=false") {
		t.Errorf("the kernel still shows the secret to other processes:\n%s", out)
	}
}
