package mediaegress

import (
	"context"
	"testing"

	"roboticus/internal/voice"
)

type fakeSynthesizer struct {
	gotText string
}

func (f *fakeSynthesizer) Synthesize(_ context.Context, req voice.SynthesisRequest) (*voice.SynthesisResult, error) {
	f.gotText = req.Text
	return &voice.SynthesisResult{
		Audio:         []byte("audio-bytes"),
		Backend:       "fake",
		Voice:         req.Voice,
		Format:        voice.AudioWav,
		SourceChannel: req.SourceChannel,
	}, nil
}

func TestPrepareSpeechWithService_CleansAssistantTextAndReturnsAudioAttachment(t *testing.T) {
	synth := &fakeSynthesizer{}
	service := voice.NewServiceWithBackends(voice.Config{
		Enabled:    true,
		TTSBackend: "fake",
	}, nil, synth)

	result, err := PrepareSpeechWithService(context.Background(), service, "websocket", "**assistant:** Hello [docs](https://example.com).")
	if err != nil {
		t.Fatalf("prepare speech: %v", err)
	}
	if result == nil {
		t.Fatal("result is nil")
	}
	if synth.gotText != "Hello docs." {
		t.Fatalf("synthesized text = %q", synth.gotText)
	}
	if result.Attachment.Type != "audio" || string(result.Attachment.Data) != "audio-bytes" {
		t.Fatalf("attachment = %#v", result.Attachment)
	}
	if result.Attachment.ContentType != "audio/wav" || result.Attachment.Filename != "assistant-response.wav" {
		t.Fatalf("attachment metadata = %#v", result.Attachment)
	}
}

func TestPrepareSpeechWithService_UnescapesTelegramMarkdownBeforeTTS(t *testing.T) {
	synth := &fakeSynthesizer{}
	service := voice.NewServiceWithBackends(voice.Config{
		Enabled:    true,
		TTSBackend: "fake",
	}, nil, synth)

	_, err := PrepareSpeechWithService(context.Background(), service, "telegram", `One\-stop \(reasonable alternatives\)\. Travel dates \(or a rough window\)\.`)
	if err != nil {
		t.Fatalf("prepare speech: %v", err)
	}
	if synth.gotText != "One-stop (reasonable alternatives). Travel dates (or a rough window)." {
		t.Fatalf("synthesized text = %q", synth.gotText)
	}
}

func TestPrepareSpeechWithService_EmptyCleanedSpeechReturnsNil(t *testing.T) {
	service := voice.NewServiceWithBackends(voice.Config{Enabled: true}, nil, &fakeSynthesizer{})
	result, err := PrepareSpeechWithService(context.Background(), service, "telegram", "```go\nfmt.Println(\"skip\")\n```")
	if err != nil {
		t.Fatalf("prepare speech: %v", err)
	}
	if result != nil {
		t.Fatalf("result = %#v, want nil", result)
	}
}
