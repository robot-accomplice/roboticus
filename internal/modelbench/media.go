package modelbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/camera"
	"roboticus/internal/llm"
	"roboticus/internal/video"
	"roboticus/internal/voice"
)

type MediaBenchmarkFamily string

const (
	MediaBenchmarkSTT               MediaBenchmarkFamily = "stt"
	MediaBenchmarkTTS               MediaBenchmarkFamily = "tts"
	MediaBenchmarkVisionPreprocess  MediaBenchmarkFamily = "vision_preprocessing"
	MediaBenchmarkCamera            MediaBenchmarkFamily = "camera"
	MediaBenchmarkVideo             MediaBenchmarkFamily = "video"
	MediaBenchmarkEndToEndMediaTurn MediaBenchmarkFamily = "end_to_end_media_turn"

	MediaBenchmarkStatePass = "pass"
	MediaBenchmarkStateFail = "fail"
)

type MediaBenchmarkReport struct {
	Results []MediaBenchmarkResult `json:"results"`
}

type MediaBenchmarkResult struct {
	Family                MediaBenchmarkFamily `json:"family"`
	State                 string               `json:"state"`
	Detail                string               `json:"detail,omitempty"`
	Quality               float64              `json:"quality"`
	Grade                 string               `json:"grade"`
	MediaServiceLatencyMs int64                `json:"media_service_latency_ms"`
	LLMLatencyMs          int64                `json:"llm_latency_ms,omitempty"`
	TotalLatencyMs        int64                `json:"total_latency_ms"`
	Backend               string               `json:"backend,omitempty"`
	Model                 string               `json:"model,omitempty"`
	Route                 string               `json:"route,omitempty"`
	DeviceID              string               `json:"device_id,omitempty"`
	VoiceID               string               `json:"voice_id,omitempty"`
	MediaType             string               `json:"media_type,omitempty"`
	SizeBytes             int64                `json:"size_bytes,omitempty"`
	AudioBytes            int                  `json:"audio_bytes,omitempty"`
	FrameCount            int                  `json:"frame_count,omitempty"`
	Transcript            string               `json:"transcript,omitempty"`
	Description           string               `json:"description,omitempty"`
	FailureClass          string               `json:"failure_class,omitempty"`
	Evidence              []string             `json:"evidence,omitempty"`
}

type MediaBenchmarkRunner struct {
	Voice              *voice.Service
	Camera             *camera.Service
	Video              *video.Service
	VisionPreprocessor VisionPreprocessor
	TurnProcessor      MediaTurnProcessor
	FixtureDir         string
}

type VisionPreprocessor interface {
	PreprocessVision(ctx context.Context, parts []llm.ContentPart) (*VisionPreprocessResult, error)
}

type VisionPreprocessResult struct {
	Description string
	Route       string
	Latency     time.Duration
}

type MediaTurnProcessor interface {
	RunMediaTurn(ctx context.Context, input MediaTurnInput) (*MediaTurnResult, error)
}

type MediaTurnInput struct {
	Prompt       string
	Transcript   string
	ContentParts []llm.ContentPart
}

type MediaTurnResult struct {
	Response string
	Route    string
	Latency  time.Duration
}

func RequiredMediaBenchmarkFamilies() []MediaBenchmarkFamily {
	return []MediaBenchmarkFamily{
		MediaBenchmarkSTT,
		MediaBenchmarkTTS,
		MediaBenchmarkVisionPreprocess,
		MediaBenchmarkCamera,
		MediaBenchmarkVideo,
		MediaBenchmarkEndToEndMediaTurn,
	}
}

func ParseMediaBenchmarkFamilies(raw []string) ([]MediaBenchmarkFamily, error) {
	if len(raw) == 0 {
		return RequiredMediaBenchmarkFamilies(), nil
	}
	allowed := map[MediaBenchmarkFamily]struct{}{}
	for _, family := range RequiredMediaBenchmarkFamilies() {
		allowed[family] = struct{}{}
	}
	seen := map[MediaBenchmarkFamily]struct{}{}
	out := make([]MediaBenchmarkFamily, 0, len(raw))
	for _, value := range raw {
		value = strings.TrimSpace(value)
		if value == "" || strings.EqualFold(value, "all") {
			return RequiredMediaBenchmarkFamilies(), nil
		}
		family := MediaBenchmarkFamily(strings.ToLower(value))
		if _, ok := allowed[family]; !ok {
			return nil, fmt.Errorf("unknown media benchmark family %q", value)
		}
		if _, ok := seen[family]; ok {
			continue
		}
		seen[family] = struct{}{}
		out = append(out, family)
	}
	return out, nil
}

func RunFixtureMediaBenchmarks(ctx context.Context, families []MediaBenchmarkFamily) (*MediaBenchmarkReport, error) {
	dir, err := os.MkdirTemp("", "roboticus-media-benchmark-*")
	if err != nil {
		return nil, fmt.Errorf("create media benchmark fixture dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	runner := MediaBenchmarkRunner{
		Voice: voice.NewServiceWithBackends(
			voice.Config{Enabled: true, MinConfidence: 0.50},
			fixtureTranscriber{},
			fixtureMediaSynthesizer{},
		),
		Camera: camera.NewService(
			camera.Config{
				Enabled:          true,
				DefaultProvider:  "fixture",
				DefaultDeviceID:  "fixture-camera",
				RequireConsent:   true,
				MaxCaptureBytes:  1024 * 1024,
				DefaultRetention: llm.RetentionEphemeral,
			},
			map[string]camera.Provider{"fixture": fixtureCameraProvider{}},
		),
		Video: video.NewService(
			video.Config{Enabled: true, MaxVideoSizeBytes: 1024 * 1024, MaxFrames: 2},
			fixtureVideoExtractor{},
		),
		VisionPreprocessor: fixtureVisionPreprocessor{},
		TurnProcessor:      fixtureMediaTurnProcessor{},
		FixtureDir:         dir,
	}
	return runner.Run(ctx, families)
}

func (r MediaBenchmarkRunner) Run(ctx context.Context, families []MediaBenchmarkFamily) (*MediaBenchmarkReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(families) == 0 {
		families = RequiredMediaBenchmarkFamilies()
	}
	report := &MediaBenchmarkReport{Results: make([]MediaBenchmarkResult, 0, len(families))}
	for _, family := range families {
		var result MediaBenchmarkResult
		switch family {
		case MediaBenchmarkSTT:
			result = r.runSTT(ctx)
		case MediaBenchmarkTTS:
			result = r.runTTS(ctx)
		case MediaBenchmarkVisionPreprocess:
			result = r.runVisionPreprocess(ctx)
		case MediaBenchmarkCamera:
			result = r.runCamera(ctx)
		case MediaBenchmarkVideo:
			result = r.runVideo(ctx)
		case MediaBenchmarkEndToEndMediaTurn:
			result = r.runEndToEndMediaTurn(ctx)
		default:
			result = failMediaBenchmark(family, 0, fmt.Errorf("unknown media benchmark family %q", family))
		}
		report.Results = append(report.Results, result)
	}
	return report, nil
}

func (r MediaBenchmarkRunner) runSTT(ctx context.Context) MediaBenchmarkResult {
	start := time.Now()
	result, err := r.Voice.Transcribe(ctx, voice.TranscriptionRequest{
		Audio:         []byte("roboticus media benchmark audio fixture"),
		Format:        voice.AudioWav,
		SourceChannel: "benchmark",
		Filename:      "media-benchmark.wav",
		ContentType:   "audio/wav",
	})
	total := time.Since(start)
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkSTT, total, err)
	}
	quality := 1.0
	if !strings.Contains(strings.ToLower(result.Text), "roboticus media benchmark") {
		quality = 0.40
	}
	return passMediaBenchmark(MediaBenchmarkResult{
		Family:                MediaBenchmarkSTT,
		Detail:                "fixture transcript matched",
		Quality:               quality,
		MediaServiceLatencyMs: durationMillis(result.Latency, total),
		TotalLatencyMs:        total.Milliseconds(),
		Backend:               result.Backend,
		Model:                 result.Model,
		MediaType:             "audio/" + string(result.Format),
		Transcript:            result.Text,
		Evidence:              []string{"voice.Service.Transcribe", "canonical audio fixture"},
	})
}

func (r MediaBenchmarkRunner) runTTS(ctx context.Context) MediaBenchmarkResult {
	start := time.Now()
	result, err := r.Voice.Synthesize(ctx, voice.SynthesisRequest{
		Text:          "Roboticus media benchmark response.",
		Format:        voice.AudioWav,
		Voice:         "fixture-voice",
		SourceChannel: "benchmark",
	})
	total := time.Since(start)
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkTTS, total, err)
	}
	quality := 1.0
	if len(result.Audio) == 0 {
		quality = 0
	}
	return passMediaBenchmark(MediaBenchmarkResult{
		Family:                MediaBenchmarkTTS,
		Detail:                "fixture audio synthesized",
		Quality:               quality,
		MediaServiceLatencyMs: durationMillis(result.Latency, total),
		TotalLatencyMs:        total.Milliseconds(),
		Backend:               result.Backend,
		Model:                 result.Model,
		VoiceID:               result.Voice,
		MediaType:             "audio/" + string(result.Format),
		AudioBytes:            len(result.Audio),
		SizeBytes:             int64(len(result.Audio)),
		Evidence:              []string{"voice.Service.Synthesize", "canonical synthesized audio fixture"},
	})
}

func (r MediaBenchmarkRunner) runCamera(ctx context.Context) MediaBenchmarkResult {
	start := time.Now()
	result, err := r.captureFixtureFrame(ctx)
	total := time.Since(start)
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkCamera, total, err)
	}
	quality := 1.0
	if result.ContentPart.Type != llm.ContentPartCameraFrame || result.ContentPart.Consent != llm.ConsentGranted {
		quality = 0.40
	}
	return passMediaBenchmark(MediaBenchmarkResult{
		Family:                MediaBenchmarkCamera,
		Detail:                "fixture camera frame captured",
		Quality:               quality,
		MediaServiceLatencyMs: durationMillis(result.Latency, total),
		TotalLatencyMs:        total.Milliseconds(),
		Backend:               result.Frame.Provider,
		DeviceID:              result.Frame.DeviceID,
		MediaType:             result.Frame.ContentType,
		SizeBytes:             int64(len(result.Frame.Data)),
		Evidence:              []string{"camera.Service.Capture", "canonical camera_frame content part"},
	})
}

func (r MediaBenchmarkRunner) runVideo(ctx context.Context) MediaBenchmarkResult {
	start := time.Now()
	result, err := r.extractFixtureVideo(ctx)
	total := time.Since(start)
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkVideo, total, err)
	}
	quality := 1.0
	if len(result.Parts) == 0 {
		quality = 0
	}
	return passMediaBenchmark(MediaBenchmarkResult{
		Family:                MediaBenchmarkVideo,
		Detail:                "fixture video frames extracted",
		Quality:               quality,
		MediaServiceLatencyMs: durationMillis(result.Latency, total),
		TotalLatencyMs:        total.Milliseconds(),
		Backend:               "fixture-extractor",
		MediaType:             video.DefaultFrameMime,
		FrameCount:            len(result.Frames),
		SizeBytes:             summedFrameBytes(result.Frames),
		Evidence:              []string{"video.Service.Extract", "canonical video-provenance image parts"},
	})
}

func (r MediaBenchmarkRunner) runVisionPreprocess(ctx context.Context) MediaBenchmarkResult {
	start := time.Now()
	if r.VisionPreprocessor == nil {
		return failMediaBenchmark(MediaBenchmarkVisionPreprocess, time.Since(start), fmt.Errorf("vision preprocessor is unavailable"))
	}
	part := llm.ImageBase64Part(llm.MediaTypeImageJPEG, "ZmFrZS1qcGVn")
	part.Name = "fixture-image.jpg"
	part.Source = llm.SourceVideo
	part.StorageRef = llm.EphemeralVideoStoragePrefix + "fixture/frame-1"
	part.Retention = llm.RetentionEphemeral
	result, err := r.VisionPreprocessor.PreprocessVision(ctx, []llm.ContentPart{part})
	total := time.Since(start)
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkVisionPreprocess, total, err)
	}
	quality := 1.0
	if strings.TrimSpace(result.Description) == "" || strings.TrimSpace(result.Route) == "" {
		quality = 0
	}
	return passMediaBenchmark(MediaBenchmarkResult{
		Family:                MediaBenchmarkVisionPreprocess,
		Detail:                "fixture image described for text route",
		Quality:               quality,
		MediaServiceLatencyMs: durationMillis(result.Latency, total),
		LLMLatencyMs:          durationMillis(result.Latency, 0),
		TotalLatencyMs:        total.Milliseconds(),
		Route:                 result.Route,
		MediaType:             part.MediaType,
		Description:           result.Description,
		Evidence:              []string{"runtime vision preprocessing seam", "canonical image content part"},
	})
}

func (r MediaBenchmarkRunner) runEndToEndMediaTurn(ctx context.Context) MediaBenchmarkResult {
	start := time.Now()
	transcript, err := r.Voice.Transcribe(ctx, voice.TranscriptionRequest{
		Audio:         []byte("roboticus media benchmark audio fixture"),
		Format:        voice.AudioWav,
		SourceChannel: "benchmark",
		Filename:      "media-turn.wav",
		ContentType:   "audio/wav",
	})
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkEndToEndMediaTurn, time.Since(start), err)
	}
	cameraResult, err := r.captureFixtureFrame(ctx)
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkEndToEndMediaTurn, time.Since(start), err)
	}
	visionResult, err := r.VisionPreprocessor.PreprocessVision(ctx, []llm.ContentPart{cameraResult.ContentPart})
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkEndToEndMediaTurn, time.Since(start), err)
	}
	turnResult, err := r.TurnProcessor.RunMediaTurn(ctx, MediaTurnInput{
		Prompt:       "Answer from the media evidence.",
		Transcript:   transcript.Text,
		ContentParts: []llm.ContentPart{cameraResult.ContentPart, llm.TextPart(visionResult.Description)},
	})
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkEndToEndMediaTurn, time.Since(start), err)
	}
	synth, err := r.Voice.Synthesize(ctx, voice.SynthesisRequest{
		Text:          turnResult.Response,
		Format:        voice.AudioWav,
		Voice:         "fixture-voice",
		SourceChannel: "benchmark",
	})
	total := time.Since(start)
	if err != nil {
		return failMediaBenchmark(MediaBenchmarkEndToEndMediaTurn, total, err)
	}
	mediaLatency := transcript.Latency + cameraResult.Latency + visionResult.Latency + synth.Latency
	quality := 1.0
	if strings.TrimSpace(turnResult.Response) == "" || len(synth.Audio) == 0 {
		quality = 0
	}
	return passMediaBenchmark(MediaBenchmarkResult{
		Family:                MediaBenchmarkEndToEndMediaTurn,
		Detail:                "fixture media turn completed",
		Quality:               quality,
		MediaServiceLatencyMs: durationMillis(mediaLatency, total),
		LLMLatencyMs:          durationMillis(turnResult.Latency, 0),
		TotalLatencyMs:        total.Milliseconds(),
		Route:                 turnResult.Route,
		DeviceID:              cameraResult.Frame.DeviceID,
		VoiceID:               synth.Voice,
		MediaType:             cameraResult.Frame.ContentType,
		AudioBytes:            len(synth.Audio),
		Transcript:            transcript.Text,
		Description:           visionResult.Description,
		Evidence:              []string{"voice STT", "camera capture", "vision preprocessing", "canonical media turn", "voice TTS"},
	})
}

func (r MediaBenchmarkRunner) captureFixtureFrame(ctx context.Context) (*camera.CaptureResult, error) {
	if r.Camera == nil {
		return nil, fmt.Errorf("camera service is unavailable")
	}
	return r.Camera.Capture(ctx, camera.CaptureRequest{
		Provider:    "fixture",
		DeviceID:    "fixture-camera",
		Source:      llm.SourceCamera,
		RequestedBy: "benchmark",
		Channel:     "benchmark",
		Purpose:     "media benchmark fixture",
		Consent:     llm.ConsentGranted,
		Retention:   llm.RetentionEphemeral,
	})
}

func (r MediaBenchmarkRunner) extractFixtureVideo(ctx context.Context) (*video.DescribeResult, error) {
	if r.Video == nil {
		return nil, fmt.Errorf("video service is unavailable")
	}
	dir := r.FixtureDir
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = os.MkdirTemp("", "roboticus-media-benchmark-video-*")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
	}
	path := filepath.Join(dir, "fixture-video.mp4")
	if err := os.WriteFile(path, []byte("fixture video bytes"), 0o600); err != nil {
		return nil, fmt.Errorf("write fixture video: %w", err)
	}
	return r.Video.Extract(ctx, video.DescribeInput{
		VideoPath: path,
		Source:    llm.SourceVideo,
		Retention: llm.RetentionEphemeral,
	})
}

func passMediaBenchmark(result MediaBenchmarkResult) MediaBenchmarkResult {
	result.State = MediaBenchmarkStatePass
	result.Grade = QualitativeGradeFromFraction(result.Quality)
	if result.MediaServiceLatencyMs <= 0 {
		result.MediaServiceLatencyMs = 1
	}
	if result.TotalLatencyMs < result.MediaServiceLatencyMs+result.LLMLatencyMs {
		result.TotalLatencyMs = result.MediaServiceLatencyMs + result.LLMLatencyMs
	}
	if result.TotalLatencyMs <= 0 {
		result.TotalLatencyMs = 1
	}
	return result
}

func failMediaBenchmark(family MediaBenchmarkFamily, latency time.Duration, err error) MediaBenchmarkResult {
	return MediaBenchmarkResult{
		Family:         family,
		State:          MediaBenchmarkStateFail,
		Detail:         strings.TrimSpace(errorString(err)),
		Quality:        0,
		Grade:          QualitativeGradeFromFraction(0),
		TotalLatencyMs: maxInt64(1, latency.Milliseconds()),
		FailureClass:   mediaFailureClass(err),
	}
}

func mediaFailureClass(err error) string {
	var voiceErr *voice.Error
	if errors.As(err, &voiceErr) {
		return voiceErr.Class
	}
	var cameraErr *camera.Error
	if errors.As(err, &cameraErr) {
		return cameraErr.Class
	}
	var videoErr *video.Failure
	if errors.As(err, &videoErr) {
		return string(videoErr.Kind)
	}
	return "unknown"
}

func durationMillis(primary time.Duration, fallback time.Duration) int64 {
	if primary > 0 {
		return maxInt64(1, primary.Milliseconds())
	}
	if fallback > 0 {
		return maxInt64(1, fallback.Milliseconds())
	}
	return 1
}

func summedFrameBytes(frames []video.Frame) int64 {
	var total int64
	for _, frame := range frames {
		total += int64(len(frame.Data))
	}
	return total
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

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
