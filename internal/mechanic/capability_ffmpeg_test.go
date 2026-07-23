package mechanic

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// ffmpeg underlies BOTH the voice and camera capture paths, and it is an external prerequisite
// this framework never bundles. Its absence used to be a dead end at the moment of capture
// ("ffmpeg executable not found on PATH"); mediadevices.ResolveFFmpeg now classifies that into an
// actionable install command, and this check is what carries that classification into a mechanic
// finding instead of re-deriving the hint.

// WHY: this is the finding the task exists for. A missing ffmpeg must name the install command,
// not stop at the bare "not found on PATH" dead end.
func TestCheckFFmpegCapture_ReportsAnActionableInstallCommandWhenFFmpegIsAbsent(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkFFmpegCapture(&report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("want one finding for the missing ffmpeg, got %+v", report.Proposed)
	}
	remediation := report.Proposed[0].Remediation
	if strings.Contains(remediation, "not found on PATH") && !strings.Contains(remediation, "install") {
		t.Fatalf("remediation = %q is the bare dead-end message this task removes; it must name an install command", remediation)
	}
	if runtime.GOOS == "darwin" {
		if !strings.Contains(remediation, "brew install ffmpeg") {
			t.Fatalf("remediation = %q, want it to name %q on darwin", remediation, "brew install ffmpeg")
		}
	} else if !strings.Contains(remediation, "install ffmpeg") {
		t.Fatalf("remediation = %q, want it to suggest installing ffmpeg", remediation)
	}
	if !analysis.FFmpegChecked {
		t.Errorf("FFmpegChecked = false, want true: the check ran and found a problem")
	}
}

// WHY: a box with a resolvable ffmpeg must produce no finding, matching the runtime's own
// resolver so the two can never disagree.
func TestCheckFFmpegCapture_ReportsNothingWhenFFmpegResolves(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg executable: %v", err)
	}
	t.Setenv("PATH", dir)

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkFFmpegCapture(&report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("ffmpeg resolves on this PATH, want no finding; got %+v", report.Proposed)
	}
	if !analysis.FFmpegChecked {
		t.Errorf("FFmpegChecked = false, want true: the check ran even when it found nothing wrong")
	}
}

// WHY (standard 3): ffmpeg backs voice AND camera capture. With neither capability configured,
// its absence affects nothing on this instance, so the check must decline rather than report a
// problem nobody has.
func TestCheckFFmpegCapture_DeclinesWhenNeitherVoiceNorCameraIsEnabled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = false
	cfg.Camera.Enabled = false
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkFFmpegCapture(&report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("neither capability is enabled, want no finding; got %+v", report.Proposed)
	}
	if analysis.FFmpegChecked {
		t.Errorf("FFmpegChecked = true, want false: the check declined because nothing configured needs ffmpeg")
	}
}

// WHY: camera also depends on ffmpeg capture, so it alone must trigger the check even with voice
// disabled.
func TestCheckFFmpegCapture_ChecksWhenOnlyCameraIsEnabled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = false
	cfg.Camera.Enabled = true
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkFFmpegCapture(&report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("camera is enabled and ffmpeg is absent, want one finding; got %+v", report.Proposed)
	}
	if !analysis.FFmpegChecked {
		t.Errorf("FFmpegChecked = false, want true")
	}
}
