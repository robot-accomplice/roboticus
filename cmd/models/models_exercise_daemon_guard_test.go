package models

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/daemon"
)

// `models exercise` opens its OWN db.Store + benchmark sidecar; running it against a
// live daemon on the same instance contends on state.db and can silently wedge the
// daemon (the observed ~40min Qwen-7B wedge). The guard must REFUSE by default and
// proceed only on --allow-running-daemon. A daemon on a DIFFERENT instance (no PID file
// at this instance's path) must not trip it.
func TestRefuseExerciseAgainstRunningDaemon(t *testing.T) {
	dir := t.TempDir()
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db")

	newCmd := func() *cobra.Command {
		c := &cobra.Command{}
		c.Flags().Bool("allow-running-daemon", false, "")
		return c
	}

	// No PID file -> no daemon on this instance -> allowed.
	if err := refuseExerciseAgainstRunningDaemon(newCmd(), cfg); err != nil {
		t.Fatalf("no daemon: expected nil, got %v", err)
	}

	// A PID file pointing at THIS (live) process simulates a daemon on this instance.
	pidPath := daemon.PIDFilePath(cfg)
	if err := os.MkdirAll(filepath.Dir(pidPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Default: REFUSE -- the benchmark must not contend with a live daemon.
	if err := refuseExerciseAgainstRunningDaemon(newCmd(), cfg); err == nil {
		t.Fatal("live daemon on instance: expected refusal, got nil")
	}

	// --allow-running-daemon: explicit override proceeds (with a warning).
	c := newCmd()
	if err := c.Flags().Set("allow-running-daemon", "true"); err != nil {
		t.Fatal(err)
	}
	if err := refuseExerciseAgainstRunningDaemon(c, cfg); err != nil {
		t.Fatalf("override: expected nil, got %v", err)
	}
}
