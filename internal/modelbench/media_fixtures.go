// Code organization: part of package modelbench, split from media.go (~500-line cap).
package modelbench

import (
	"context"
	"time"

	"roboticus/internal/camera"
	"roboticus/internal/llm"
	"roboticus/internal/video"
	"roboticus/internal/voice"
)

type fixtureTranscriber struct{}

func (fixtureTranscriber) Transcribe(context.Context, voice.TranscriptionRequest) (*voice.TranscriptionResult, error) {
	return &voice.TranscriptionResult{
		Text:          "roboticus media benchmark fixture transcript",
		Language:      "en",
		Confidence:    0.99,
		Backend:       voice.BackendWhisperCPP,
		Model:         "fixture-whisper",
		Latency:       17 * time.Millisecond,
		Format:        voice.AudioWav,
		SourceChannel: "benchmark",
	}, nil
}

type fixtureMediaSynthesizer struct{}

func (fixtureMediaSynthesizer) Synthesize(context.Context, voice.SynthesisRequest) (*voice.SynthesisResult, error) {
	return &voice.SynthesisResult{
		Audio:         []byte("RIFF fixture wav bytes"),
		Backend:       voice.BackendPiper,
		Model:         "fixture-piper",
		Voice:         "fixture-voice",
		Latency:       13 * time.Millisecond,
		Format:        voice.AudioWav,
		SourceChannel: "benchmark",
	}, nil
}

type fixtureCameraProvider struct{}

func (fixtureCameraProvider) Capture(context.Context, camera.CaptureRequest) (*camera.Frame, error) {
	return &camera.Frame{
		Data:        []byte("fixture jpeg bytes"),
		ContentType: llm.MediaTypeImageJPEG,
		StorageRef:  llm.EphemeralCameraStoragePrefix + "fixture",
		Width:       640,
		Height:      360,
		CapturedAt:  time.Now().UTC(),
		Source:      llm.SourceCamera,
		Provider:    "fixture",
		DeviceID:    "fixture-camera",
	}, nil
}

type fixtureVideoExtractor struct{}

func (fixtureVideoExtractor) ExtractFrames(context.Context, video.ExtractRequest) ([]video.Frame, error) {
	return []video.Frame{
		{Name: "fixture frame 1", MediaType: video.DefaultFrameMime, Data: []byte("jpeg frame one"), Index: 1},
		{Name: "fixture frame 2", MediaType: video.DefaultFrameMime, Data: []byte("jpeg frame two"), Index: 2},
	}, nil
}

type fixtureVisionPreprocessor struct{}

func (fixtureVisionPreprocessor) PreprocessVision(context.Context, []llm.ContentPart) (*VisionPreprocessResult, error) {
	return &VisionPreprocessResult{
		Description: "fixture image contains a Roboticus benchmark marker",
		Route:       "fixture/vision",
		Latency:     19 * time.Millisecond,
	}, nil
}

type fixtureMediaTurnProcessor struct{}

func (fixtureMediaTurnProcessor) RunMediaTurn(context.Context, MediaTurnInput) (*MediaTurnResult, error) {
	return &MediaTurnResult{
		Response: "The media fixture was processed through the benchmark turn.",
		Route:    "fixture/media-turn",
		Latency:  23 * time.Millisecond,
	}, nil
}
