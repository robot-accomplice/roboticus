package voice

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

func TestWhisperCPPTranscribe_NormalizesCompressedAudioBeforeSTT(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses POSIX helper scripts")
	}
	dir := t.TempDir()
	modelPath := filepath.Join(dir, "model.bin")
	if err := os.WriteFile(modelPath, []byte("model"), 0o600); err != nil {
		t.Fatalf("write model: %v", err)
	}
	ffmpegArgsPath := filepath.Join(dir, "ffmpeg.args")
	whisperInputPath := filepath.Join(dir, "whisper.input")
	ffmpegPath := writeExecutable(t, filepath.Join(dir, "ffmpeg"), `#!/bin/sh
printf '%s\n' "$@" > "`+ffmpegArgsPath+`"
for arg do out="$arg"; done
printf 'wav' > "$out"
`)
	whisperPath := writeExecutable(t, filepath.Join(dir, "whisper-cli"), `#!/bin/sh
while [ "$#" -gt 0 ]; do
  case "$1" in
    -f) shift; printf '%s' "$1" > "`+whisperInputPath+`" ;;
    -of) shift; out="$1" ;;
  esac
  shift
done
printf '{"text":"normalized telegram voice note","result":{"language":"en"}}' > "$out.json"
`)
	transcriber, err := NewWhisperCPPTranscriber(WhisperCPPConfig{
		ExecutablePath: whisperPath,
		ModelPath:      modelPath,
		FFmpegPath:     ffmpegPath,
	})
	if err != nil {
		t.Fatalf("NewWhisperCPPTranscriber: %v", err)
	}
	result, err := transcriber.Transcribe(context.Background(), TranscriptionRequest{
		Audio:         []byte("ogg opus bytes"),
		Format:        AudioOgg,
		SourceChannel: "telegram",
		Filename:      "voice.ogg",
		ContentType:   "audio/ogg",
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if result.Text != "normalized telegram voice note" {
		t.Fatalf("text = %q", result.Text)
	}
	whisperInput, err := os.ReadFile(whisperInputPath)
	if err != nil {
		t.Fatalf("read whisper input path: %v", err)
	}
	// The ogg the channel delivered must never reach whisper.cpp: the file it is handed
	// is the wav the shared normalizer produced (normalizeWhisperAudio), so a .wav
	// extension on an ogg request is exactly the proof that the transcode happened.
	if !strings.HasSuffix(string(whisperInput), "."+string(AudioWav)) {
		t.Fatalf("whisper input = %q, want the normalized wav rather than the source ogg", string(whisperInput))
	}
	ffmpegArgs, err := os.ReadFile(ffmpegArgsPath)
	if err != nil {
		t.Fatalf("read ffmpeg args: %v", err)
	}
	args := string(ffmpegArgs)
	for _, want := range []string{"-ar\n16000", "-ac\n1", "-c:a\npcm_s16le"} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args %q missing %q", args, want)
		}
	}
}

func writeExecutable(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatalf("write executable %s: %v", path, err)
	}
	return path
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
