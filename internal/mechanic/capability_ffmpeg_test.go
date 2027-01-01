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
	// Named the way the PLATFORM names an executable: exec.LookPath resolves a bare name through
	// PATHEXT on Windows, so a file called plain "ffmpeg" is not executable there and the runtime
	// resolver this check is supposed to MATCH would correctly report it missing. The mismatch was
	// in the fixture, not in either resolver.
	fake := "ffmpeg"
	if runtime.GOOS == "windows" {
		fake += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, fake), []byte("#!/bin/sh\n"), 0o755); err != nil {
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

// WHY: this is the false positive the fix removes. A configured cfg.Voice.FFmpegPath pointing at
// a real executable must resolve here exactly as it does at capture time
// (internal/voice/ffmpeg_avfoundation.go, internal/audiocapture/ffmpeg_avfoundation.go both call
// mediadevices.ResolveFFmpeg(cfg.ExecutablePath) with this same configured value). Before the fix
// this check ignored the configured path and asked ResolveFFmpeg("") -- PATH only -- so it
// reported a healthy, non-PATH ffmpeg installation as missing.
func TestCheckFFmpegCapture_ReportsNothingWhenConfiguredFFmpegPathResolves(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	dir := t.TempDir()
	configuredFFmpeg := filepath.Join(dir, "ffmpeg-custom")
	if err := os.WriteFile(configuredFFmpeg, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg executable: %v", err)
	}

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = true
	cfg.Voice.FFmpegPath = configuredFFmpeg
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkFFmpegCapture(&report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("cfg.Voice.FFmpegPath = %q points at a real executable and is not on PATH, want no finding; got %+v", configuredFFmpeg, report.Proposed)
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

// WHY (KOP-144 (#381)): a CAMERA-ONLY box must be checked against the CAMERA's configured ffmpeg.
//
// This check read voice.ConfigFromCore(cfg).FFmpegPath for both capabilities. With voice disabled
// that value is empty, so a camera-only instance was asked against PATH only and reported ffmpeg
// missing while the configured camera binary resolved perfectly well at capture time. The two are
// separate settings and can name different binaries, so one cannot stand in for the other.
func TestCheckFFmpegCapture_CameraOnlyUsesTheCameraConfiguredPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	configuredFFmpeg := filepath.Join(t.TempDir(), "ffmpeg-camera")
	if err := os.WriteFile(configuredFFmpeg, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg executable: %v", err)
	}

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = false
	cfg.Camera.Enabled = true
	cfg.Camera.FFmpegPath = configuredFFmpeg
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkFFmpegCapture(&report, &analysis)

	if len(report.Proposed) != 0 {
		t.Fatalf("cfg.Camera.FFmpegPath = %q points at a real executable and is not on PATH, want no finding; got %+v",
			configuredFFmpeg, report.Proposed)
	}
	if !analysis.FFmpegChecked {
		t.Errorf("FFmpegChecked = false, want true")
	}
}

// The other direction, so the fix cannot be "stop reporting": a camera-only box whose configured
// ffmpeg does NOT exist must still be told, and the finding must name the capability that is broken
// rather than blaming both.
func TestCheckFFmpegCapture_CameraOnlyStillReportsAnUnusableFFmpeg(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	cfg := core.DefaultConfig()
	cfg.Voice.Enabled = false
	cfg.Camera.Enabled = true
	cfg.Camera.FFmpegPath = filepath.Join(t.TempDir(), "does-not-exist")
	d := capabilityDomain{cfg: &cfg}
	var report DomainReport
	var analysis CapabilityAnalysis
	d.checkFFmpegCapture(&report, &analysis)

	if len(report.Proposed) != 1 {
		t.Fatalf("want exactly one finding for the one broken capability, got %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Summary, "camera") {
		t.Errorf("the finding does not name camera as the affected capability: %q", report.Proposed[0].Summary)
	}
	if strings.Contains(report.Proposed[0].Summary, "voice") {
		t.Errorf("the finding blames voice, which is disabled on this box: %q", report.Proposed[0].Summary)
	}
}
