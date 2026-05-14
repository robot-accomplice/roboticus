package mediadevices

import "testing"

func TestParseImageSnapDevices(t *testing.T) {
	output := `Video Devices:
=> MacBook Air Camera
=> USB Camera
`
	devices := parseImageSnapDevices(output, Options{PreferredCamera: "USB Camera"})
	if len(devices) != 2 {
		t.Fatalf("len(devices) = %d, want 2", len(devices))
	}
	if devices[0].Provider != ProviderImageSnap || devices[0].ID != "MacBook Air Camera" || devices[0].Selected {
		t.Fatalf("first device = %+v", devices[0])
	}
	if devices[1].Provider != ProviderImageSnap || devices[1].ID != "USB Camera" || !devices[1].Selected {
		t.Fatalf("second device = %+v", devices[1])
	}
}
