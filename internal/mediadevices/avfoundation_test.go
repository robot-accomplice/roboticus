package mediadevices

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
)

// TestListDevicesResolvesBundledRuntimeFromConfigDir pins that AVFoundation
// device discovery threads core.ConfigDir() into ResolveFFmpeg, so a box that
// has only the bundled ffmpeg `roboticus upgrade` provisions can still
// enumerate cameras and microphones. PATH is deliberately empty and the
// discoverer's ExecutablePath is unset: the ONLY way ListDevices can resolve an
// ffmpeg is the ConfigDir-based bundled lookup. Drop that wiring (call
// ResolveFFmpeg with "" instead of core.ConfigDir(), or swap the argument
// order) and resolution falls through to the empty PATH and ListDevices errors,
// which is the mutation this test exists to redden.
func TestListDevicesResolvesBundledRuntimeFromConfigDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bundled ffmpeg stand-in requires a POSIX shell")
	}
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	core.SetConfigFilePathOverride(filepath.Join(dir, "roboticus.toml"))
	t.Cleanup(func() { core.SetConfigFilePathOverride("") })
	writeExecutable(t, BundledFFmpegPath(dir))

	if _, err := (AVFoundationDiscoverer{}).ListDevices(context.Background(), Options{}); err != nil {
		t.Fatalf("ListDevices() with a bundled ffmpeg under ConfigDir error = %v, want it resolved via core.ConfigDir()", err)
	}
}

func TestParseAVFoundationDevicesClassifiesInputs(t *testing.T) {
	output := `[AVFoundation indev @ 0x1] AVFoundation video devices:
[AVFoundation indev @ 0x1] [0] MacBook Air Camera
[AVFoundation indev @ 0x1] [1] Capture screen 0
[AVFoundation indev @ 0x1] AVFoundation audio devices:
[AVFoundation indev @ 0x1] [0] USB Microphone
`
	devices := parseAVFoundationDevices(output, Options{PreferredCamera: "0:none", PreferredAudioInput: "none:0"})
	if len(devices) != 3 {
		t.Fatalf("len(devices) = %d, want 3", len(devices))
	}
	assertDevice(t, devices[0], KindVideoInput, "0:none", "MacBook Air Camera", true)
	assertDevice(t, devices[1], KindScreenInput, "1:none", "Capture screen 0", false)
	assertDevice(t, devices[2], KindAudioInput, "none:0", "USB Microphone", true)
}

func assertDevice(t *testing.T, got Device, kind, id, name string, selected bool) {
	t.Helper()
	if got.Kind != kind || got.ID != id || got.Name != name || got.Selected != selected {
		t.Fatalf("device = %+v, want kind=%s id=%s name=%s selected=%v", got, kind, id, name, selected)
	}
	if got.Provider != ProviderFFmpegAVFoundation {
		t.Fatalf("provider = %q, want %q", got.Provider, ProviderFFmpegAVFoundation)
	}
	if got.State != StateAvailable {
		t.Fatalf("state = %q, want %q", got.State, StateAvailable)
	}
}
