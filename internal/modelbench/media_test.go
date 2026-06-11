package modelbench

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/llm"
	"roboticus/internal/voice"
)

func TestRunFixtureMediaBenchmarksCoversRequiredFamilies(t *testing.T) {
	report, err := RunFixtureMediaBenchmarks(context.Background(), nil)
	if err != nil {
		t.Fatalf("RunFixtureMediaBenchmarks: %v", err)
	}
	if len(report.Results) != len(RequiredMediaBenchmarkFamilies()) {
		t.Fatalf("results = %d, want %d", len(report.Results), len(RequiredMediaBenchmarkFamilies()))
	}

	seen := map[MediaBenchmarkFamily]MediaBenchmarkResult{}
	for _, result := range report.Results {
		seen[result.Family] = result
		if result.State != MediaBenchmarkStatePass {
			t.Fatalf("%s state = %s detail=%s", result.Family, result.State, result.Detail)
		}
		if result.Quality < 0.90 {
			t.Fatalf("%s quality = %.2f, want high fixture quality", result.Family, result.Quality)
		}
		if result.Grade == "" {
			t.Fatalf("%s missing grade", result.Family)
		}
		if result.MediaServiceLatencyMs <= 0 {
			t.Fatalf("%s missing media-service latency attribution", result.Family)
		}
		if result.TotalLatencyMs <= 0 {
			t.Fatalf("%s missing total latency attribution", result.Family)
		}
		if result.TotalLatencyMs < result.MediaServiceLatencyMs+result.LLMLatencyMs {
			t.Fatalf("%s total latency %dms is less than attributed media+llm latency %dms",
				result.Family,
				result.TotalLatencyMs,
				result.MediaServiceLatencyMs+result.LLMLatencyMs,
			)
		}
	}

	for _, family := range RequiredMediaBenchmarkFamilies() {
		if _, ok := seen[family]; !ok {
			t.Fatalf("missing media benchmark family %s", family)
		}
	}
	if seen[MediaBenchmarkSTT].Transcript == "" {
		t.Fatal("STT benchmark did not record transcript evidence")
	}
	if seen[MediaBenchmarkTTS].AudioBytes == 0 {
		t.Fatal("TTS benchmark did not record synthesized audio size")
	}
	if seen[MediaBenchmarkCamera].DeviceID == "" || seen[MediaBenchmarkCamera].MediaType != llm.MediaTypeImageJPEG {
		t.Fatalf("camera evidence incomplete: %#v", seen[MediaBenchmarkCamera])
	}
	if seen[MediaBenchmarkVideo].FrameCount == 0 {
		t.Fatal("video benchmark did not record extracted frame count")
	}
	if seen[MediaBenchmarkEndToEndMediaTurn].Route == "" {
		t.Fatal("end-to-end media turn did not record route evidence")
	}
}

func TestRunMediaBenchmarksReportsTypedFailureWithoutHidingOtherFamilies(t *testing.T) {
	runner := MediaBenchmarkRunner{
		Voice: voice.NewServiceWithBackends(voice.Config{Enabled: true}, failingTranscriber{}, fixtureSynthesizer{}),
	}

	report, err := runner.Run(context.Background(), []MediaBenchmarkFamily{MediaBenchmarkSTT, MediaBenchmarkTTS})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(report.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(report.Results))
	}
	if report.Results[0].Family != MediaBenchmarkSTT || report.Results[0].State != MediaBenchmarkStateFail {
		t.Fatalf("STT failure not recorded first: %#v", report.Results[0])
	}
	if report.Results[0].FailureClass != voice.FailureBackendFailed {
		t.Fatalf("failure class = %q, want %q", report.Results[0].FailureClass, voice.FailureBackendFailed)
	}
	if report.Results[1].Family != MediaBenchmarkTTS || report.Results[1].State != MediaBenchmarkStatePass {
		t.Fatalf("TTS should still run after STT failure: %#v", report.Results[1])
	}
}

func TestParseMediaBenchmarkFamiliesRejectsUnknownFamily(t *testing.T) {
	_, err := ParseMediaBenchmarkFamilies([]string{"stt", "bogus"})
	if err == nil || !strings.Contains(err.Error(), "unknown media benchmark family") {
		t.Fatalf("error = %v, want unknown-family error", err)
	}
}

type failingTranscriber struct{}

func (failingTranscriber) Transcribe(context.Context, voice.TranscriptionRequest) (*voice.TranscriptionResult, error) {
	return nil, &voice.Error{Class: voice.FailureBackendFailed, Err: errFixtureFailure}
}

type fixtureSynthesizer struct{}

func (fixtureSynthesizer) Synthesize(context.Context, voice.SynthesisRequest) (*voice.SynthesisResult, error) {
	return &voice.SynthesisResult{
		Audio:   []byte("fixture audio"),
		Backend: voice.BackendPiper,
		Model:   "fixture-piper",
		Voice:   "fixture-voice",
		Latency: 11 * time.Millisecond,
		Format:  voice.AudioWav,
	}, nil
}

var errFixtureFailure = &fixtureError{"fixture failure"}

type fixtureError struct {
	msg string
}

func (e *fixtureError) Error() string { return e.msg }
