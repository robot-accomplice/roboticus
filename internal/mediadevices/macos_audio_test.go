package mediadevices

import "testing"

func TestParseMacOSAudioDevicesOutputs(t *testing.T) {
	output := []byte(`{
  "SPAudioDataType": [{
    "_items": [
      {"_name":"Display Output","coreaudio_device_output":2,"coreaudio_output_source":"spaudio_default"},
      {"_name":"USB Mic","coreaudio_device_input":1},
      {"_name":"MacBook Air Speakers","coreaudio_device_output":2,"coreaudio_default_audio_output_device":"spaudio_yes"}
    ]
  }]
}`)
	devices, err := parseMacOSAudioDevices(output, Options{})
	if err != nil {
		t.Fatalf("parseMacOSAudioDevices: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("len(devices) = %d, want 2", len(devices))
	}
	if devices[0].Kind != KindAudioOutput || devices[0].ID != "display-output" || devices[0].Selected {
		t.Fatalf("first output = %+v", devices[0])
	}
	if devices[1].ID != "macbook-air-speakers" || !devices[1].Selected {
		t.Fatalf("default output = %+v", devices[1])
	}
}

func TestParseMacOSAudioDevicesPreferredOutputOverridesSystemDefault(t *testing.T) {
	output := []byte(`{
  "SPAudioDataType": [{
    "_items": [
      {"_name":"Display Output","coreaudio_device_output":2},
      {"_name":"MacBook Air Speakers","coreaudio_device_output":2,"coreaudio_default_audio_output_device":"spaudio_yes"}
    ]
  }]
}`)
	devices, err := parseMacOSAudioDevices(output, Options{PreferredAudioOutput: "display-output"})
	if err != nil {
		t.Fatalf("parseMacOSAudioDevices: %v", err)
	}
	if !devices[0].Selected || devices[1].Selected {
		t.Fatalf("selection = %+v", devices)
	}
}
