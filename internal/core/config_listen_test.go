package core

import "testing"

// A bare [listen] enabled = true, with every other listen field unset, must
// resolve to coherent, working defaults. This is the turnkey constraint made
// executable: an operator who writes only enabled = true gets a usable loop.
func TestListenConfig_TurnkeyDefaults(t *testing.T) {
	c := ListenConfig{Enabled: true}

	if c.EffectiveWakePhrase() == "" {
		t.Fatal("a shipped wake phrase must be resolved when none is configured")
	}
	if c.EffectiveSampleRate() <= 0 {
		t.Fatalf("sample rate must default to a positive value: got %d", c.EffectiveSampleRate())
	}
	if c.EffectiveChannels() <= 0 {
		t.Fatalf("channels must default to a positive value: got %d", c.EffectiveChannels())
	}
	if c.EffectiveEnergyFloor() <= 0 {
		t.Fatalf("VAD energy floor must default to a positive value: got %d", c.EffectiveEnergyFloor())
	}
	if c.EffectiveMinZeroCrossings() <= 0 {
		t.Fatalf("VAD min zero-crossings must default to a positive value: got %d", c.EffectiveMinZeroCrossings())
	}
	if c.EffectiveHangoverFrames() <= 0 {
		t.Fatalf("VAD hangover frames must default to a positive value: got %d", c.EffectiveHangoverFrames())
	}
	if c.EffectiveRetryBackoff() <= 0 {
		t.Fatalf("retry backoff must default to a positive duration: got %v", c.EffectiveRetryBackoff())
	}
	// The device is auto-selected: an empty device id means the capture provider
	// picks its own default input, which is the turnkey behavior.
	if c.DeviceID != "" {
		t.Fatalf("an unconfigured device must stay empty (provider auto-select): got %q", c.DeviceID)
	}
}

func TestDefaultConfig_ListenDefaultsCoherent(t *testing.T) {
	listen := DefaultConfig().Listen
	if listen.Enabled {
		t.Fatal("listen must be off by default")
	}
	if listen.EffectiveWakePhrase() == "" {
		t.Fatal("the default config must carry a shipped wake phrase for display")
	}
}

// An explicit value always wins over the default.
func TestListenConfig_ExplicitOverrides(t *testing.T) {
	c := ListenConfig{Enabled: true, WakePhrase: "computer", SampleRate: 8000}
	if c.EffectiveWakePhrase() != "computer" {
		t.Fatalf("explicit wake phrase must win: got %q", c.EffectiveWakePhrase())
	}
	if c.EffectiveSampleRate() != 8000 {
		t.Fatalf("explicit sample rate must win: got %d", c.EffectiveSampleRate())
	}
}
