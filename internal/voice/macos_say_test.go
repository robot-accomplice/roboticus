package voice

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultConfig_ClearsOpenAIDefaultVoiceForMacOSSay(t *testing.T) {
	cfg := DefaultConfig(Config{
		TTSBackend: BackendAliasDarwinSay,
		TTSVoice:   DefaultTTSVoice,
	})
	if cfg.TTSBackend != BackendMacOSSay {
		t.Fatalf("TTSBackend = %q, want %q", cfg.TTSBackend, BackendMacOSSay)
	}
	if cfg.TTSVoice != "" {
		t.Fatalf("TTSVoice = %q, want empty (OpenAI default %q must not be passed to macOS say)", cfg.TTSVoice, DefaultTTSVoice)
	}

	explicit := DefaultConfig(Config{
		TTSBackend: BackendMacOSSay,
		TTSVoice:   "Daniel",
	})
	if explicit.TTSVoice != "Daniel" {
		t.Fatalf("explicit macOS voice must be preserved, got %q", explicit.TTSVoice)
	}
}

func TestMacOSSaySynthesizer_RejectsHeaderOnlyAIFF(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub requires unix")
	}
	stubDir := t.TempDir()
	stubPath := filepath.Join(stubDir, "fake-say")
	// Emulate a sandboxed/broken `say` binary that exits 0 but writes only a 4096-byte FORM header.
	script := "#!/bin/sh\nout=\"\"\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = \"-o\" ]; then out=\"$2\"; shift 2; continue; fi\n  shift\ndone\nprintf 'FORM' > \"$out\"\ndd if=/dev/zero bs=4092 count=1 >> \"$out\" 2>/dev/null\n"
	if err := os.WriteFile(stubPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	synth, err := NewMacOSSaySynthesizer(MacOSSayConfig{ExecutablePath: stubPath})
	if err != nil {
		t.Fatalf("NewMacOSSaySynthesizer: %v", err)
	}
	_, err = synth.Synthesize(context.Background(), SynthesisRequest{Text: "Online."})
	if err == nil || !strings.Contains(err.Error(), "header-only AIFF") {
		t.Fatalf("expected header-only AIFF error, got %v", err)
	}
}
