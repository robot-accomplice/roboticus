package mediadevices

import "testing"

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
