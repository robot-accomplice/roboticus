// Code organization: this file is part of package updatecmd, split from
// update_all_test.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/mediadevices"
)

// The bundled ffmpeg asset name must match what release.yml publishes, or the installer
// fetches nothing and A/V capture stays on whatever ffmpeg the operator happens to have.
// It shares the bundledSidecarRuntime naming with whisper, speech, and the embedder.
func TestFFmpegRuntimeAssetNameUsesCurrentPlatform(t *testing.T) {
	name := bundledSidecarAssetName(ffmpegSidecarRuntime.assetPrefix, "v1.7.0")
	if !strings.HasPrefix(name, "roboticus-ffmpeg-1.7.0-") {
		t.Fatalf("ffmpeg runtime asset name = %q, want versioned roboticus-ffmpeg artifact", name)
	}
	if !strings.Contains(name, runtime.GOOS+"-"+runtime.GOARCH) {
		t.Fatalf("ffmpeg runtime asset name = %q, missing current platform %s/%s", name, runtime.GOOS, runtime.GOARCH)
	}
	wantExt := ".tar.gz"
	if runtime.GOOS == "windows" {
		wantExt = ".zip"
	}
	if !strings.HasSuffix(name, wantExt) {
		t.Fatalf("ffmpeg runtime asset = %q, want suffix %q", name, wantExt)
	}
}

// The install root the upgrade writes to must be exactly where mediadevices.ResolveFFmpeg
// looks for the bundled binary. They are declared in different packages (updatecmd and
// mediadevices), so nothing but this assertion stops an installer that lands ffmpeg where
// the resolver never looks - a clean-looking upgrade whose bundled ffmpeg is never used.
func TestFFmpegRuntimeInstallRootMatchesResolver(t *testing.T) {
	root := t.TempDir()
	installed := filepath.Join(root, ffmpegSidecarRuntime.subdir, "bin", ffmpegSidecarRuntime.serverName)
	if runtime.GOOS == "windows" {
		installed += ".exe"
	}
	if resolved := mediadevices.BundledFFmpegPath(root); installed != resolved {
		t.Fatalf("upgrade installs ffmpeg at %q but the resolver looks at %q", installed, resolved)
	}
}
