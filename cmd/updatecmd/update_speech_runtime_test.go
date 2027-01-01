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

// The macOS Speech helper's asset name must match what the release.yml Mac runner publishes, or
// the installer fetches nothing and on-device transcription stays unprovisioned. It shares the
// bundledSidecarRuntime naming with whisper and the embedder.
func TestSpeechRuntimeAssetNameUsesCurrentPlatform(t *testing.T) {
	name := bundledSidecarAssetName(speechSidecarRuntime.assetPrefix, "v1.7.0")
	if !strings.HasPrefix(name, "roboticus-speech-1.7.0-") {
		t.Fatalf("speech runtime asset name = %q, want versioned roboticus-speech artifact", name)
	}
	if !strings.Contains(name, runtime.GOOS+"-"+runtime.GOARCH) {
		t.Fatalf("speech runtime asset name = %q, missing current platform %s/%s", name, runtime.GOOS, runtime.GOARCH)
	}
}

// The install root the upgrade writes to must be the path internal/voice resolves the helper from.
// They are declared in different packages (updatecmd and core, which voice also uses), so nothing
// but this assertion stops an installer that lands the helper where the backend never looks - a
// clean-looking upgrade with an unusable macos_speech backend.
func TestSpeechRuntimeInstallRootMatchesResolver(t *testing.T) {
	root := t.TempDir()
	installed := filepath.Join(root, speechSidecarRuntime.subdir, "bin", speechSidecarRuntime.serverName)
	if resolved := core.SpeechHelperBinaryPath(root); installed != resolved {
		t.Fatalf("upgrade installs the Speech helper at %q but the resolver looks at %q", installed, resolved)
	}
}
