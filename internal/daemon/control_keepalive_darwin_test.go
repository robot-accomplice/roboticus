//go:build darwin

package daemon

import (
	"roboticus/internal/testutil"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"roboticus/internal/core"
)

// TestControlStop_BootsOutInstalledLaunchAgent pins the fix for the operator-
// reported "daemon stop returns a new PID each time": the macOS LaunchAgent is
// installed with KeepAlive=true, so a SIGTERM-induced exit is immediately
// relaunched by launchd. When the agent is installed, controlStop must
// `launchctl bootout` (unload the job) — the only thing that actually stops it —
// not signal the PID.
func TestControlStop_BootsOutInstalledLaunchAgent(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	// Install a LaunchAgent plist so launchAgentInstalled() returns true.
	plistPath, err := macOSUserLaunchAgentPath(ServiceConfig().Name)
	if err != nil {
		t.Fatalf("plist path: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Record launchctl invocations instead of shelling out.
	var calls [][]string
	orig := runLaunchctl
	runLaunchctl = func(args ...string) error {
		calls = append(calls, args)
		return nil // bootout "succeeds"
	}
	t.Cleanup(func() { runLaunchctl = orig })

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(home, ".roboticus", "state.db")

	// Record a LIVE pid in the pid file — this is the case the old code got
	// wrong: a running launchd daemon took the SIGTERM-by-PID path and never
	// booted out, so KeepAlive relaunched it. A throwaway sleep stands in for
	// the daemon process.
	dummy := exec.Command("sleep", "30")
	if err := dummy.Start(); err != nil {
		t.Fatalf("spawn dummy: %v", err)
	}
	// Reap the child once it dies, or stopByPID's liveness check keeps seeing a
	// zombie as "alive" and escalates to SIGKILL on a 30s timeout.
	go func() { _ = dummy.Wait() }()
	t.Cleanup(func() { _ = dummy.Process.Kill() })
	pidPath := PIDFilePath(cfg)
	if err := os.MkdirAll(filepath.Dir(pidPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(dummy.Process.Pid)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := controlStop(cfg); err != nil {
		t.Fatalf("controlStop: %v", err)
	}

	bootedOut := false
	for _, c := range calls {
		if len(c) > 0 && c[0] == "bootout" {
			bootedOut = true
		}
	}
	if !bootedOut {
		t.Fatalf("controlStop must launchctl bootout an installed KeepAlive LaunchAgent; calls=%v", calls)
	}
}

// TestLaunchAgentInstalled_FalseWhenAbsent guards the foreground-`serve` path:
// with no plist installed, controlStop must NOT route to bootout (the signal
// path is correct there — no launchd to relaunch).
func TestLaunchAgentInstalled_FalseWhenAbsent(t *testing.T) {
	testutil.SetHome(t, t.TempDir())
	if launchAgentInstalled() {
		t.Fatal("no LaunchAgent plist installed; launchAgentInstalled must be false")
	}
}
