package models

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"roboticus/internal/core"
	"roboticus/internal/daemon"
)

// `models exercise` shares state.db with a daemon on the same instance. Batched result
// writes make that concurrency safe (no wedge), so the guard WARNS rather than refuses --
// but it must still surface a live SAME-instance daemon so the operator can quiesce for a
// clean baseline, and must stay silent when no daemon is present (per-instance PID file;
// a daemon on a different instance must not trip it).
func TestWarnIfDaemonRunningOnInstance(t *testing.T) {
	dir := t.TempDir()
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db")

	capture := func() (*cobra.Command, *bytes.Buffer) {
		c := &cobra.Command{}
		buf := &bytes.Buffer{}
		c.SetErr(buf)
		return c, buf
	}

	// No PID file -> no daemon on this instance -> silent.
	c, buf := capture()
	warnIfDaemonRunningOnInstance(c, cfg)
	if buf.Len() != 0 {
		t.Fatalf("no daemon: expected no warning, got %q", buf.String())
	}

	// A PID file pointing at THIS (live) process simulates a daemon on this instance.
	pidPath := daemon.PIDFilePath(cfg)
	if err := os.MkdirAll(filepath.Dir(pidPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Live daemon -> WARN naming the PID (and still proceed: the function returns nothing).
	c, buf = capture()
	warnIfDaemonRunningOnInstance(c, cfg)
	out := buf.String()
	if !strings.Contains(out, "daemon") || !strings.Contains(out, strconv.Itoa(os.Getpid())) {
		t.Fatalf("live daemon: expected a warning naming the PID, got %q", out)
	}
}
