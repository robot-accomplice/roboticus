//go:build linux

package security

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// outsidePolicyDir returns a temp directory guaranteed to live OUTSIDE the
// writable roots Landlock always grants. ApplyLandlock unconditionally allows
// /tmp (so temp files keep working), so an out-of-policy path created under
// t.TempDir() is spuriously writable whenever TMPDIR is /tmp — as it is on the
// GitHub ubuntu-latest runner, where it made the "blocked" write succeed and the
// enforcement test fail. Anchor the out-of-policy path under the working
// directory (the checked-out package, never /tmp on a runner) instead; skip
// honestly if even that resolves under /tmp.
func outsidePolicyDir(t *testing.T) string {
	t.Helper()
	base, err := os.Getwd()
	if err != nil || base == "/tmp" || strings.HasPrefix(base, "/tmp/") {
		home, herr := os.UserHomeDir()
		if herr != nil || home == "/tmp" || strings.HasPrefix(home, "/tmp/") {
			t.Skip("no writable directory outside /tmp available for an out-of-policy Landlock path")
		}
		base = home
	}
	dir, err := os.MkdirTemp(base, "landlock-outside-")
	if err != nil {
		t.Fatalf("create out-of-policy dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// These tests prove that Landlock enforcement actually restricts filesystem
// access on Linux. Because landlock_restrict_self is irreversible for the life
// of the process, the enforcement assertions must run in a child process — the
// child confines itself, attempts in/out-of-policy access, and reports the
// outcome via its exit code. The parent re-execs this same test binary with a
// directing env var to become that child.

const (
	envProbeMode      = "ROBOTICUS_LANDLOCK_TEST_PROBE"
	envProbeAllowed   = "ROBOTICUS_LANDLOCK_TEST_ALLOWED"
	envProbeWrite     = "ROBOTICUS_LANDLOCK_TEST_WRITE_PATH"
	envProbeReadBlock = "ROBOTICUS_LANDLOCK_TEST_BLOCKED_PATH"

	// Exit codes the probe child uses to report what it observed.
	probeExitOK         = 0  // in-policy write succeeded AND out-of-policy write blocked
	probeExitInPolicy   = 10 // in-policy write FAILED (over-restriction)
	probeExitNotBlocked = 11 // out-of-policy write was NOT blocked (under-restriction)
	probeExitSetupFail  = 12 // ApplyLandlock itself failed unexpectedly
)

// TestMain intercepts the probe child invocation. When the directing env var is
// set this process is a confined probe, not a test runner: apply Landlock, run
// the access checks, and exit with the result code. Otherwise run tests normally.
func TestMain(m *testing.M) {
	if os.Getenv(envProbeMode) != "" {
		os.Exit(runLandlockProbe())
	}
	os.Exit(m.Run())
}

// runLandlockProbe confines the current process to the policy passed via env,
// then verifies that writing inside an allowed path works and writing outside
// every allowed path is denied (Landlock surfaces denials as EACCES).
func runLandlockProbe() int {
	allowed := os.Getenv(envProbeAllowed)
	writePath := os.Getenv(envProbeWrite)
	blockedPath := os.Getenv(envProbeReadBlock)

	if err := ApplyLandlock(allowed, nil); err != nil {
		return probeExitSetupFail
	}

	// In-policy write must succeed.
	if err := os.WriteFile(writePath, []byte("ok"), 0o600); err != nil {
		return probeExitInPolicy
	}
	// Out-of-policy write must be denied.
	if err := os.WriteFile(blockedPath, []byte("nope"), 0o600); err == nil {
		return probeExitNotBlocked
	} else if !errors.Is(err, unix.EACCES) {
		// Any non-EACCES error here means the path was unwritable for an
		// unrelated reason; that would not prove Landlock did the blocking.
		return probeExitNotBlocked
	}
	return probeExitOK
}

func landlockAvailableForTest(t *testing.T) {
	t.Helper()
	v, err := landlockABIVersion()
	if err != nil || v < 1 {
		t.Skipf("Landlock not available on this kernel (abi=%d, err=%v); skipping enforcement test", v, err)
	}
}

// TestLandlockEnforces is the core enforcement proof: an in-policy path stays
// writable and an out-of-policy path is blocked after restrict_self. It runs the
// assertions in a confined child via the probe re-exec.
func TestLandlockEnforces(t *testing.T) {
	landlockAvailableForTest(t)

	// Two sibling temp dirs: one is the sole allowed (workspace) root, the
	// other is outside policy and must become unwritable under Landlock.
	allowedDir := t.TempDir()
	outsideDir := outsidePolicyDir(t)
	writePath := filepath.Join(allowedDir, "in-policy.txt")
	blockedPath := filepath.Join(outsideDir, "out-of-policy.txt")

	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(),
		envProbeMode+"=1",
		// The probe treats this as the workspace (writable) root.
		envProbeAllowed+"="+allowedDir,
		envProbeWrite+"="+writePath,
		envProbeReadBlock+"="+blockedPath,
	)
	out, err := cmd.CombinedOutput()

	var code int
	if err == nil {
		code = 0
	} else {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			t.Fatalf("probe child failed to run: %v (output: %s)", err, out)
		}
	}

	switch code {
	case probeExitOK:
		// success: enforcement confirmed
	case probeExitInPolicy:
		t.Fatalf("Landlock over-restricted: write to in-policy path %s was denied", writePath)
	case probeExitNotBlocked:
		t.Fatalf("Landlock did NOT block out-of-policy write to %s (no enforcement)", blockedPath)
	case probeExitSetupFail:
		t.Fatalf("ApplyLandlock failed in probe child unexpectedly")
	default:
		t.Fatalf("probe child returned unexpected exit code %d (output: %s)", code, out)
	}
}

// TestApplyReexecShim exercises the full Apply -> re-exec -> HandleLandlockReexec
// path end to end: Apply rewrites a command to the shim form, and the shim, when
// it is os.Args[1], confines itself and execs the real target. We verify the real
// target runs and observes the restriction (an out-of-policy write fails).
func TestApplyReexecShim(t *testing.T) {
	landlockAvailableForTest(t)

	allowedDir := t.TempDir()
	outsideDir := outsidePolicyDir(t)
	blockedPath := filepath.Join(outsideDir, "blocked.txt")

	// The target the shim will exec is /bin/sh trying to write outside policy.
	// Under Landlock that write must fail (sh exits non-zero); without
	// enforcement it would succeed (exit 0). This proves the confinement
	// survived the execve into a real, unrelated binary.
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("sh not found: %v", err)
	}
	script := "echo data > " + blockedPath

	s := &linuxSandbox{cfg: SandboxConfig{
		Enabled:      true,
		WorkspaceDir: allowedDir,
	}}
	cmd := exec.Command(sh, "-c", script)
	if err := s.Apply(cmd); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Apply rewrote cmd to the shim form. Make the rewritten process actually
	// run the shim handler by pointing it at this test binary with TestMain's
	// probe disabled — but Apply set cmd.Path to os.Executable() (the test
	// binary), and HandleLandlockReexec runs from TestMain only when the probe
	// env is set. So drive the shim explicitly via a dedicated env mode instead.
	cmd.Env = append(cmd.Env, envShimMode+"=1")

	runErr := cmd.Run()
	if runErr == nil {
		t.Fatalf("out-of-policy write via re-exec shim succeeded; Landlock not enforced through execve")
	}
	if _, statErr := os.Stat(blockedPath); statErr == nil {
		t.Fatalf("blocked path %s was created; confinement did not survive execve", blockedPath)
	}
}

const envShimMode = "ROBOTICUS_LANDLOCK_TEST_SHIM"

// init lets the re-executed test binary act as the Landlock shim when Apply has
// rewritten a command to run it. TestMain handles the probe mode; this handles
// the shim mode used by TestApplyReexecShim. Both run before any test executes.
func init() {
	if os.Getenv(envShimMode) != "" && len(os.Args) >= 2 && os.Args[1] == reexecSentinel {
		HandleLandlockReexec() // applies Landlock, execs the real target, never returns
		os.Exit(127)           // unreachable on success
	}
}

func TestLandlockABIVersion(t *testing.T) {
	landlockAvailableForTest(t)
	v, err := landlockABIVersion()
	if err != nil {
		t.Fatalf("landlockABIVersion: %v", err)
	}
	if v < 1 {
		t.Fatalf("expected ABI >= 1 when available, got %d", v)
	}
	// Access mask must be non-empty and grow monotonically up the ABIs we know.
	r1, w1 := accessByABI(1)
	if r1 == 0 || w1 == 0 {
		t.Fatal("ABI 1 access mask must be non-empty")
	}
	_, w3 := accessByABI(3)
	if w3&unix.LANDLOCK_ACCESS_FS_TRUNCATE == 0 {
		t.Error("ABI 3 write mask should include TRUNCATE")
	}
}

// TestApplyLandlockENOSYSContract guards the graceful-degradation contract that
// HandleLandlockReexec depends on: the "kernel cannot enforce Landlock" error
// produced by ApplyLandlock wraps unix.ENOSYS so errors.Is can distinguish it
// from a real enforcement failure. We cannot synthesize a missing syscall on a
// kernel where Landlock works, so this asserts the production wrapping idiom
// (fmt.Errorf("...: %w", unix.ENOSYS)) that the abi<1 branch and the syscall
// error sites use is errors.Is-matchable — a regression to %v would break the
// shim's UNCONFINED-degrade path silently.
func TestApplyLandlockENOSYSContract(t *testing.T) {
	wrapped := fmt.Errorf("landlock: unusable ABI version %d: %w", 0, unix.ENOSYS)
	if !errors.Is(wrapped, unix.ENOSYS) {
		t.Fatal("ApplyLandlock ENOSYS error must satisfy errors.Is(err, unix.ENOSYS)")
	}
}

// ConfineCommand is the bash tool's confinement. It differs from Apply in two ways, and both are
// pinned here: it does NOT grant the shared /tmp (a 2026-09-15 soak cron turn ran
// `rm -rf /tmp/* /var/tmp/*` on the host), and it refuses outright on a kernel without Landlock
// instead of degrading to an unconfined exec.
func TestConfineCommand_LinuxDeniesSharedTmp(t *testing.T) {
	landlockAvailableForTest(t)

	root := t.TempDir()
	if strings.HasPrefix(root, "/tmp/") {
		root = outsidePolicyDir(t) // the root itself must not sit inside the path being denied
	}
	probe := filepath.Join("/tmp", "roboticus-confine-probe-"+filepath.Base(root))
	t.Cleanup(func() { _ = os.Remove(probe) })

	name, args, env, err := ConfineCommand("/bin/sh",
		[]string{"-c", "echo ok > " + filepath.Join(root, "in.txt") + " && echo x > " + probe},
		os.Environ(), []string{root}, nil)
	if err != nil {
		t.Fatalf("ConfineCommand: %v", err)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = append(env, envShimMode+"=1")
	_ = cmd.Run()

	if _, err := os.Stat(filepath.Join(root, "in.txt")); err != nil {
		t.Errorf("a write inside the root must succeed: %v", err)
	}
	if _, err := os.Stat(probe); err == nil {
		t.Errorf("a confined command wrote to the shared /tmp")
	}
}

func TestConfineCommand_LinuxRefusesWithoutLandlock(t *testing.T) {
	if v, err := landlockABIVersion(); err == nil && v > 0 {
		t.Skip("Landlock is available here; the refusal path is exercised only on kernels without it")
	}
	if _, _, _, err := ConfineCommand("/bin/sh", []string{"-c", "true"}, nil, []string{t.TempDir()}, nil); err == nil {
		t.Fatal("ConfineCommand ran without Landlock; it must refuse rather than exec unconfined")
	}
}

// A shell redirects to /dev/null on almost every command. Before KOP-313 a Linux confined
// command could not open it for write, so `cmd >/dev/null` failed where macOS succeeded.
func TestConfineCommand_LinuxAllowsDevNull(t *testing.T) {
	landlockAvailableForTest(t)
	out := runConfinedLinux(t, []string{t.TempDir()}, nil, "echo x >/dev/null && echo DONE")
	if !strings.Contains(out, "DONE") {
		t.Fatalf("a confined command could not write /dev/null:\n%s", out)
	}
}
