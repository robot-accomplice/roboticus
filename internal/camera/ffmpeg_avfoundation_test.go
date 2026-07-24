package camera

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

// These tests pin that the camera ffmpeg AVFoundation provider resolves its
// executable through the shared mediadevices.ResolveFFmpeg resolver instead
// of carrying its own private copy. A missing ffmpeg used to be a bare dead
// end ("ffmpeg executable not found on PATH") with no way forward for the
// operator; the shared resolver names an install command instead. The
// camera-specific FailureUnavailable classification must still be present
// on the returned error so existing callers that switch on it are unaffected.
func TestNewFFmpegAVFoundationProviderAbsentFromPATHNamesInstallCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := NewFFmpegAVFoundationProvider(FFmpegAVFoundationConfig{})
	if err == nil {
		t.Fatalf("NewFFmpegAVFoundationProvider() error = nil, want an actionable error")
	}

	msg := err.Error()
	if strings.Contains(msg, "not found on PATH") && !strings.Contains(msg, "install") {
		t.Fatalf("error = %q is the bare dead-end message this task removes; it must name an install command", msg)
	}
	if runtime.GOOS == "darwin" {
		if !strings.Contains(msg, "brew install ffmpeg") {
			t.Fatalf("error = %q, want it to name %q on darwin", msg, "brew install ffmpeg")
		}
	} else if !strings.Contains(msg, "install ffmpeg") {
		t.Fatalf("error = %q, want it to suggest installing ffmpeg", msg)
	}

	var camErr *Error
	if !errors.As(err, &camErr) {
		t.Fatalf("error = %v, want it classified as a camera *Error", err)
	}
	if camErr.Class != FailureUnavailable {
		t.Fatalf("error class = %q, want %q", camErr.Class, FailureUnavailable)
	}
}
