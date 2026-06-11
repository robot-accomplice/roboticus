package voice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type fakeTranscriber struct {
	result *TranscriptionResult
	err    error
}

func (f fakeTranscriber) Transcribe(context.Context, TranscriptionRequest) (*TranscriptionResult, error) {
	return f.result, f.err
}

func TestService_TranscribeClassifiesDisabledAndLowConfidence(t *testing.T) {
	disabled := NewServiceWithBackends(Config{Enabled: false}, fakeTranscriber{}, nil)
	_, err := disabled.Transcribe(context.Background(), TranscriptionRequest{Audio: []byte("audio"), Format: AudioWav})
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureDisabled {
		t.Fatalf("disabled error = %#v, want %s", err, FailureDisabled)
	}

	svc := NewServiceWithBackends(
		Config{Enabled: true, MinConfidence: 0.8},
		fakeTranscriber{result: &TranscriptionResult{Text: "hello", Confidence: 0.4}},
		nil,
	)
	_, err = svc.Transcribe(context.Background(), TranscriptionRequest{Audio: []byte("audio"), Format: AudioWav})
	if !errors.As(err, &vErr) || vErr.Class != FailureLowConfidence {
		t.Fatalf("low-confidence error = %#v, want %s", err, FailureLowConfidence)
	}
}

func TestAudioContentPart_CarriesTranscriptMetadataWithoutOwningInterpretation(t *testing.T) {
	part := AudioContentPart(
		TranscriptionRequest{
			Audio:         []byte("audio"),
			Format:        AudioWav,
			SourceChannel: "web",
			StorageRef:    "media://voice/1",
			Filename:      "voice.wav",
			ContentType:   "audio/wav",
		},
		&TranscriptionResult{Text: "hello world"},
	)
	if part.Type != "audio_ref" || part.StorageRef != "media://voice/1" {
		t.Fatalf("unexpected part: %#v", part)
	}
	if part.Text != "Audio transcript: hello world" {
		t.Fatalf("part text = %q", part.Text)
	}
}

func TestNewService_WhisperCPPRequiresModelPath(t *testing.T) {
	_, err := NewService(Config{Enabled: true, STTBackend: BackendWhisperCPP, WhisperPath: testExecutablePath(t)})
	var vErr *Error
	if !errors.As(err, &vErr) || vErr.Class != FailureUnavailable {
		t.Fatalf("error = %#v, want unavailable", err)
	}
}

func TestNewTranscriptionService_DoesNotRequireTTSModel(t *testing.T) {
	model := filepath.Join(t.TempDir(), "ggml-test.bin")
	if err := os.WriteFile(model, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := NewTranscriptionService(Config{
		Enabled:          true,
		STTBackend:       BackendWhisperCPP,
		WhisperPath:      testExecutablePath(t),
		WhisperModelPath: model,
		TTSBackend:       BackendPiper,
	})
	if err != nil {
		t.Fatalf("NewTranscriptionService should not require TTS model: %v", err)
	}
}

func TestNewSynthesisService_DoesNotRequireSTTModel(t *testing.T) {
	model := filepath.Join(t.TempDir(), "voice.onnx")
	if err := os.WriteFile(model, []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model+".json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := NewSynthesisService(Config{
		Enabled:    true,
		STTBackend: BackendWhisperCPP,
		TTSBackend: BackendPiper,
		TTSPath:    testExecutablePath(t),
		TTSModel:   model,
	})
	if err != nil {
		t.Fatalf("NewSynthesisService should not require STT model: %v", err)
	}
}
