package mediadevices

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ResolveFFmpeg is the single shared resolver for locating the ffmpeg
// executable used across the mediadevices and voice packages. Its precedence,
// highest first, is:
//
//   - configured: an operator override, stat-checked and returned as-is. An
//     operator who points at their own ffmpeg still wins - bundling never
//     seizes control.
//   - the bundled runtime binary under runtimeDir (BundledFFmpegPath), the
//     turnkey source `roboticus upgrade` provisions.
//   - PATH.
//   - the actionable install error, which now leads with the bundled-runtime
//     upgrade before the brew/manual fallback.
//
// runtimeDir is the running instance's ConfigDir (empty disables the bundled
// lookup, which is the natural no-op when a caller has no instance dir). This
// is intentionally exported so other packages (for example internal/voice) do
// not carry their own private copy.
func ResolveFFmpeg(configured, runtimeDir string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("configured ffmpeg executable %q unavailable: %w", configured, err)
		}
		return configured, nil
	}
	if strings.TrimSpace(runtimeDir) != "" {
		bundled := BundledFFmpegPath(runtimeDir)
		if _, err := os.Stat(bundled); err == nil {
			return bundled, nil
		}
	}
	path, err := exec.LookPath(ffmpegBinary)
	if err != nil {
		return "", fmt.Errorf("ffmpeg executable not found on PATH; %s", ffmpegInstallHint())
	}
	return path, nil
}

// ffmpegInstallHint names the actionable ways forward when ffmpeg cannot be
// resolved, leading with the bundled runtime (the turnkey path since Piece C)
// before the brew/manual fallback so a missing ffmpeg is never a dead end.
func ffmpegInstallHint() string {
	if runtime.GOOS == "darwin" {
		return "run `roboticus upgrade` to fetch the bundled ffmpeg, or install it with: brew install ffmpeg"
	}
	return "run `roboticus upgrade` to fetch the bundled ffmpeg, or install ffmpeg and ensure it is on PATH"
}
