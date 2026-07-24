package updatecmd

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// runtimeRefreshError is the fail-loud gate for runtime (embedder/voice)
// provisioning. The contract it pins: a present-but-broken artifact (downloaded,
// then failed verify/extract — the dylib-symlink incident) must fail loud so a
// degraded agent never reports a clean upgrade; an absent/transient asset stays a
// non-fatal warning so a routine upgrade isn't bricked by a registry outage.

func TestRuntimeRefreshError_NilWhenBothSucceed(t *testing.T) {
	if err := runtimeRefreshError(nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("want nil when both runtimes provisioned, got %v", err)
	}
}

func TestRuntimeRefreshError_LoudOnBrokenEmbedderArtifact(t *testing.T) {
	// Mirrors the production failure: a present, checksum-valid archive that the
	// extractor could not unpack (the dylib symlink it rejected).
	cause := errors.New(`unsupported voice runtime archive entry "./bin/libggml-cpu.0.dylib"`)
	embErr := fmt.Errorf("extract roboticus-embedder: %w", brokenRuntimeArtifact(cause))

	err := runtimeRefreshError(nil, embErr, nil, nil, nil)
	if err == nil {
		t.Fatal("a present-but-broken embedder artifact must fail loud, not be swallowed")
	}
	if !errors.Is(err, cause) {
		t.Fatalf("must wrap the underlying cause for diagnosis, got %v", err)
	}
	if !strings.Contains(err.Error(), "embedder") {
		t.Fatalf("message must name the embedder runtime, got %q", err)
	}
}

func TestRuntimeRefreshError_QuietOnAbsentAsset(t *testing.T) {
	// An asset simply not published for this platform/release is the resilient
	// default-mode case: warn, don't fail the whole upgrade.
	absent := fmt.Errorf(`release v9 missing required asset %q`, "roboticus-embedder-9-darwin-arm64.tar.gz")
	if err := runtimeRefreshError(nil, absent, nil, nil, nil); err != nil {
		t.Fatalf("an absent/transient asset must NOT fail the upgrade, got %v", err)
	}
}

// TestRuntimeRefreshError_LoudOnBrokenFFmpegArtifact pins that a present-but-broken bundled
// ffmpeg fails the upgrade loud, exactly like the other runtimes. A corrupt ffmpeg that was
// downloaded and then failed to install must never report as a clean upgrade.
func TestRuntimeRefreshError_LoudOnBrokenFFmpegArtifact(t *testing.T) {
	cause := errors.New("ffmpeg archive truncated")
	ffErr := fmt.Errorf("extract roboticus-ffmpeg: %w", brokenRuntimeArtifact(cause))

	err := runtimeRefreshError(nil, nil, nil, nil, ffErr)
	if err == nil {
		t.Fatal("a present-but-broken ffmpeg artifact must fail loud, not be swallowed")
	}
	if !errors.Is(err, cause) {
		t.Fatalf("must wrap the underlying cause for diagnosis, got %v", err)
	}
	if !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("message must name the ffmpeg runtime, got %q", err)
	}
}

func TestRuntimeRefreshError_WrapsBothBroken(t *testing.T) {
	vErr := fmt.Errorf("extract voice: %w", brokenRuntimeArtifact(errors.New("voice boom")))
	embErr := fmt.Errorf("extract embedder: %w", brokenRuntimeArtifact(errors.New("embedder boom")))
	err := runtimeRefreshError(vErr, embErr, nil, nil, nil)
	if err == nil {
		t.Fatal("want non-nil when both runtimes are broken")
	}
	if !strings.Contains(err.Error(), "voice") || !strings.Contains(err.Error(), "embedder") {
		t.Fatalf("message must name both failed runtimes, got %q", err)
	}
}
