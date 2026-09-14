package mediadevices

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ResolveFFmpeg is the single shared resolver for locating the ffmpeg
// executable used across the mediadevices and voice packages. When
// configured is non-empty it is stat-checked and returned as-is; otherwise
// ffmpeg is looked up on PATH. This is intentionally exported so other
// packages (for example internal/voice) do not carry their own private copy.
func ResolveFFmpeg(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("configured ffmpeg executable %q unavailable: %w", configured, err)
		}
		return configured, nil
	}
	path, err := exec.LookPath(ffmpegBinary)
	if err != nil {
		return "", fmt.Errorf("ffmpeg executable not found on PATH; %s", ffmpegInstallHint())
	}
	return path, nil
}

// ffmpegInstallHint names a single suggested install command so a missing
// ffmpeg is an actionable error instead of a dead end.
func ffmpegInstallHint() string {
	if runtime.GOOS == "darwin" {
		return "install it with: brew install ffmpeg"
	}
	return "install ffmpeg and ensure it is on PATH"
}
