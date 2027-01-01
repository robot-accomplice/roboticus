// Code organization: this file is part of package daemon, split from
// whisper_sidecar_test.go by responsibility to honor the ~500-line file cap.

package daemon

import (
	"context"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// TestWhisperSidecar_VoiceDisabledStaysDown pins the gate the daemon and the mechanic
// have to agree on. Every voice surface returns early on [voice].enabled: readiness,
// LocalBackendProblems and the mechanic's speech-backend domain all report NOTHING while
// it is false. A daemon that provisioned a model, spawned whisper-server and bound two
// loopback ports underneath that silence would be running work no surface admits exists,
// so it must refuse and record why - the same treatment an incomplete pin gets.
func TestWhisperSidecar_VoiceDisabledStaysDown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in whisper-server is a /bin/sh script")
	}
	dir := t.TempDir()
	cfg := whisperTestConfig(t, dir, true)
	writePinnedWhisperModel(t, cfg)
	// Everything else is in place - binary, model, complete pin - so the ONLY reason the
	// sidecar must stay down is the voice gate.
	attestPort := freePort(t)
	t.Setenv(llm.EnvWhisperSidecarPort, strconv.Itoa(attestPort))
	t.Setenv(llm.EnvWhisperUpstreamPort, strconv.Itoa(freePort(t)))
	fakeWhisperServer(t, whisperSidecarBinaryPath(cfg), filepath.Join(dir, "argv"), freePort(t))
	cfg.Voice.Enabled = false

	d := &Daemon{cfg: cfg}
	d.startWhisperSidecar(context.Background())
	if got := d.WhisperSidecarState(); got != whisperSidecarStateUnprovisioned {
		t.Fatalf("WhisperSidecarState = %q, want %q: an enabled sidecar under disabled voice must say why it is down",
			got, whisperSidecarStateUnprovisioned)
	}
	if _, err := ctxGet(t.Context(), llm.SidecarBaseURL(attestPort)+"/health"); err == nil {
		t.Fatal("the whisper endpoint must not be bound while [voice].enabled is false")
	}
	waitWithTimeout(t, &d.wg)
}

// TestWhisperSidecar_OrderlyShutdownClearsTheState pins the symmetry between the two
// teardown paths. The endpoint-loss path clears the supervisor handle; an orderly
// shutdown left it set, so WhisperSidecarState kept reporting the supervisor's own
// "stopped" - a state that reads as "there is a sidecar, and it is stopped" on a daemon
// that has finished tearing it down. Both paths must describe the same end state.
func TestWhisperSidecar_OrderlyShutdownClearsTheState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in whisper-server is a /bin/sh script")
	}
	dir := t.TempDir()
	cfg := whisperTestConfig(t, dir, true)
	writePinnedWhisperModel(t, cfg)

	attestPort, upstreamPort := freePort(t), freePort(t)
	t.Setenv(llm.EnvWhisperSidecarPort, strconv.Itoa(attestPort))
	t.Setenv(llm.EnvWhisperUpstreamPort, strconv.Itoa(upstreamPort))
	fakeWhisperServer(t, whisperSidecarBinaryPath(cfg), filepath.Join(dir, "argv"), upstreamPort)

	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemon{cfg: cfg}
	d.startWhisperSidecar(ctx)
	pollUntil(t, 10*time.Second, "the whisper sidecar to come up", func() bool {
		return d.WhisperSidecarState() == "healthy"
	})

	cancel()
	waitWithTimeout(t, &d.wg)
	if got := d.WhisperSidecarState(); got != "" {
		t.Fatalf("WhisperSidecarState after an orderly shutdown = %q, want empty like the endpoint-loss path leaves it", got)
	}
}
