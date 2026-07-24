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

// isolateBundledFFmpegDir points core.ConfigDir at an empty temp dir for the duration of a
// test, so the bundled-ffmpeg lookup mediadevices.ResolveFFmpeg now performs is deterministic
// and never resolves against the operator's real ~/.roboticus/ffmpeg. Without it, a box that
// had run `roboticus upgrade` would carry a bundled ffmpeg into these unit tests and the
// absence assertions would flake.
func isolateBundledFFmpegDir(t *testing.T) {
	t.Helper()
	core.SetConfigFilePathOverride(filepath.Join(t.TempDir(), "roboticus.toml"))
	t.Cleanup(func() { core.SetConfigFilePathOverride("") })
}

// WHY: this is the finding the task exists for. A missing ffmpeg must name the install command,
// not stop at the bare "not found on PATH" dead end.
func TestCheckFFmpegCapture_ReportsAnActionableInstallCommandWhenFFmpegIsAbsent(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	isolateBundledFFmpegDir(t)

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

// WHY: bundling is now the turnkey path, so a missing ffmpeg must point the operator at
// `roboticus upgrade` (fetch the bundled runtime) BEFORE the brew/manual fallback. This pins
// the ordering at the mechanic layer so the finding leads with the turnkey remedy, not the
// manual one.
func TestCheckFFmpegCapture_PointsAtRoboticusUpgradeBeforeManualInstall(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	isolateBundledFFmpegDir(t)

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
	upgradeAt := strings.Index(remediation, "roboticus upgrade")
	if upgradeAt < 0 {
		t.Fatalf("remediation = %q, want it to name `roboticus upgrade` (the bundled runtime is the turnkey path)", remediation)
	}
	manual := "install"
	if runtime.GOOS == "darwin" {
		manual = "brew install ffmpeg"
	}
	manualAt := strings.Index(remediation, manual)
	if manualAt < 0 || upgradeAt >= manualAt {
		t.Fatalf("remediation = %q, want `roboticus upgrade` to appear BEFORE the %q fallback", remediation, manual)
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
	isolateBundledFFmpegDir(t)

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
