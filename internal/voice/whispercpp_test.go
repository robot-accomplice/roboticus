package voice

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseWhisperCPPJSON_TextAndSegments(t *testing.T) {
	text, lang, _, confidence, err := parseWhisperCPPJSON([]byte(`{
		"result": {"language": "en"},
		"transcription": [
			{"text": " hello", "confidence": 0.7},
			{"text": " world", "confidence": 0.9}
		]
	}`))
	if err != nil {
		t.Fatalf("parseWhisperCPPJSON: %v", err)
	}
	if text != "hello world" {
		t.Fatalf("text = %q", text)
	}
	if lang != "en" {
		t.Fatalf("language = %q", lang)
	}
	if confidence < 0.79 || confidence > 0.81 {
		t.Fatalf("confidence = %v", confidence)
	}
}

func TestResolveWhisperCPPExecutable_RejectsMissingConfiguredPath(t *testing.T) {
	_, err := ResolveWhisperCPPExecutable("/definitely/not/whisper-cli")
	if err == nil {
		t.Fatal("expected missing configured path to fail")
	}
}

func TestWhisperCPPSmoke_Env(t *testing.T) {
	if os.Getenv("ROBOTICUS_WHISPERCPP_SMOKE") != "1" {
		t.Skip("set ROBOTICUS_WHISPERCPP_SMOKE=1 with ROBOTICUS_WHISPERCPP_MODEL and ROBOTICUS_WHISPERCPP_AUDIO to run")
	}
	modelPath := os.Getenv("ROBOTICUS_WHISPERCPP_MODEL")
	audioPath := os.Getenv("ROBOTICUS_WHISPERCPP_AUDIO")
	if modelPath == "" || audioPath == "" {
		t.Fatal("ROBOTICUS_WHISPERCPP_MODEL and ROBOTICUS_WHISPERCPP_AUDIO are required for smoke test")
	}
	audio, err := os.ReadFile(audioPath)
	if err != nil {
		t.Fatalf("read smoke audio: %v", err)
	}
	svc, err := NewService(Config{
		Enabled:          true,
		STTBackend:       BackendWhisperCPP,
		TTSBackend:       BackendWhisperCPP,
		WhisperPath:      os.Getenv("ROBOTICUS_WHISPERCPP_BIN"),
		WhisperModelPath: modelPath,
		MinConfidence:    0,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := svc.Transcribe(ctx, TranscriptionRequest{
		Audio:         audio,
		Format:        AudioWav,
		SourceChannel: DefaultSourceChannel,
		Filename:      "whisper-smoke.wav",
		ContentType:   "audio/wav",
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	text := strings.ToLower(result.Text)
	if !strings.Contains(text, "country") {
		t.Fatalf("transcript %q does not contain expected fixture word %q", result.Text, "country")
	}
	if result.Backend != BackendWhisperCPP {
		t.Fatalf("backend = %q, want %q", result.Backend, BackendWhisperCPP)
	}
	if result.Model != modelPath {
		t.Fatalf("model = %q, want %q", result.Model, modelPath)
	}
}
