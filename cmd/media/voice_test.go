package media

import (
	"testing"

	"roboticus/internal/voice"
)

func TestClearInheritedPiperDefaultVoiceClearsCloudDefault(t *testing.T) {
	cfg := voice.Config{TTSBackend: voice.BackendPiper, TTSVoice: voice.DefaultTTSVoice}

	clearInheritedPiperDefaultVoice(&cfg, false)

	if cfg.TTSVoice != "" {
		t.Fatalf("TTSVoice = %q, want empty Piper packaged-model voice", cfg.TTSVoice)
	}
}

func TestClearInheritedPiperDefaultVoiceKeepsExplicitVoice(t *testing.T) {
	cfg := voice.Config{TTSBackend: voice.BackendPiper, TTSVoice: voice.DefaultTTSVoice}

	clearInheritedPiperDefaultVoice(&cfg, true)

	if cfg.TTSVoice != voice.DefaultTTSVoice {
		t.Fatalf("TTSVoice = %q, want explicit %q", cfg.TTSVoice, voice.DefaultTTSVoice)
	}
}

func TestClearInheritedPiperDefaultVoiceLeavesCloudBackend(t *testing.T) {
	cfg := voice.Config{TTSBackend: voice.BackendOpenAI, TTSVoice: voice.DefaultTTSVoice}

	clearInheritedPiperDefaultVoice(&cfg, false)

	if cfg.TTSVoice != voice.DefaultTTSVoice {
		t.Fatalf("TTSVoice = %q, want cloud default %q", cfg.TTSVoice, voice.DefaultTTSVoice)
	}
}
