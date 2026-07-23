// Code organization: this file is part of package updatecmd, split from
// update_all_test.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The whisper sidecar's asset name has the same job as the embedder's and one extra
// consequence: an enabled sidecar is THE transcriber with no fallback, so a name that
// does not match what release.yml publishes leaves whisper-server unprovisioned and
// speech-to-text off entirely rather than merely degraded.
func TestWhisperRuntimeAssetNameUsesCurrentPlatform(t *testing.T) {
	name := bundledSidecarAssetName(whisperSidecarRuntime.assetPrefix, "v1.2.0")
	if !strings.HasPrefix(name, "roboticus-whisper-1.2.0-") {
		t.Fatalf("whisper runtime asset name = %q, want versioned whisper artifact", name)
	}
	if !strings.Contains(name, runtime.GOOS+"-"+runtime.GOARCH) {
		t.Fatalf("whisper runtime asset name = %q, missing current platform %s/%s", name, runtime.GOOS, runtime.GOARCH)
	}
	wantExt := ".tar.gz"
	if runtime.GOOS == "windows" {
		wantExt = ".zip"
	}
	if !strings.HasSuffix(name, wantExt) {
		t.Fatalf("whisper runtime asset = %q, want suffix %q", name, wantExt)
	}
}

// The install root the upgrade writes to must be the directory the daemon launches
// whisper-server from. They are declared in different packages (updatecmd and core),
// so nothing but this assertion stops an installer that lands the binary somewhere the
// daemon never looks - which reports as a clean upgrade and an unprovisioned sidecar.
func TestWhisperRuntimeInstallRootMatchesDaemonLayout(t *testing.T) {
	root := t.TempDir()
	installed := filepath.Join(root, whisperSidecarRuntime.subdir, "bin", whisperSidecarRuntime.serverName)
	if runtime.GOOS == "windows" {
		installed += ".exe"
	}
	if launched := core.WhisperSidecarBinaryPath(root); installed != launched {
		t.Fatalf("upgrade installs whisper-server at %q but the daemon launches %q", installed, launched)
	}
}
