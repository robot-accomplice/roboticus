package video

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/llm"

	"roboticus/internal/core"
)

const (
	DefaultMaxFrames = 4
	MaxFrameLimit    = 12
	DefaultFrameMime = llm.MediaTypeImageJPEG
)

type FailureKind string

const (
	FailureInvalidRequest FailureKind = "invalid_request"
	FailureDisabled       FailureKind = "disabled"
	FailureUnavailable    FailureKind = "unavailable"
	FailureExtraction     FailureKind = "extraction_failed"
	FailureOversized      FailureKind = "oversized"
)

type Failure struct {
	Kind FailureKind
	Err  error
}

func (f *Failure) Error() string {
	if f == nil || f.Err == nil {
		return string(FailureInvalidRequest)
	}
	return string(f.Kind) + ": " + f.Err.Error()
}

func (f *Failure) Unwrap() error {
	if f == nil {
		return nil
	}
	return f.Err
}

type Config struct {
	Enabled           bool
	MaxVideoSizeBytes int64
	MaxFrames         int
	FFmpegPath        string
}

type Service struct {
	cfg       Config
	extractor Extractor
}

type Extractor interface {
	ExtractFrames(ctx context.Context, req ExtractRequest) ([]Frame, error)
}

type ExtractRequest struct {
	VideoPath string
	MaxFrames int
	WorkDir   string
}

type Frame struct {
	Name       string
	MediaType  string
	Data       []byte
	StorageRef string
	Index      int
}

type DescribeInput struct {
	VideoPath string
	Source    string
	Retention string
}

type DescribeResult struct {
	VideoPath string
	Frames    []Frame
	Parts     []llm.ContentPart
	Latency   time.Duration
}

func NewService(cfg Config, extractor Extractor) *Service {
	cfg = defaultConfig(cfg)
	if extractor == nil {
		extractor = NewFFmpegExtractor(cfg.FFmpegPath)
	}
	return &Service{cfg: cfg, extractor: extractor}
}

func (s *Service) Extract(ctx context.Context, input DescribeInput) (*DescribeResult, error) {
	if s == nil {
		return nil, classify(FailureUnavailable, fmt.Errorf("video service is nil"))
	}
	if !s.cfg.Enabled {
		return nil, classify(FailureDisabled, fmt.Errorf("video understanding is disabled"))
	}
	videoPath := strings.TrimSpace(input.VideoPath)
	if videoPath == "" {
		return nil, classify(FailureInvalidRequest, fmt.Errorf("video path is required"))
	}
	stat, err := os.Stat(videoPath)
	if err != nil {
		return nil, classify(FailureInvalidRequest, fmt.Errorf("stat video: %w", err))
	}
	if stat.IsDir() {
		return nil, classify(FailureInvalidRequest, fmt.Errorf("video path is a directory"))
	}
	if s.cfg.MaxVideoSizeBytes > 0 && stat.Size() > s.cfg.MaxVideoSizeBytes {
		return nil, classify(FailureOversized, fmt.Errorf("video size %d exceeds limit %d", stat.Size(), s.cfg.MaxVideoSizeBytes))
	}

	workDir, err := core.NewCaptureTempDir("video-frames")
	if err != nil {
		return nil, classify(FailureInvalidRequest, fmt.Errorf("create frame workdir: %w", err))
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	start := time.Now()
	frames, err := s.extractor.ExtractFrames(ctx, ExtractRequest{
		VideoPath: videoPath,
		MaxFrames: s.cfg.MaxFrames,
		WorkDir:   workDir,
	})
	if err != nil {
		return nil, classify(FailureExtraction, err)
	}
	if len(frames) == 0 {
		return nil, classify(FailureExtraction, fmt.Errorf("no frames extracted"))
	}

	parts := make([]llm.ContentPart, 0, len(frames))
	videoID := time.Now().UTC().UnixNano()
	for i := range frames {
		frame := frames[i]
		frame.Index = i + 1
		frame.Name = firstNonEmpty(frame.Name, fmt.Sprintf("%s frame %d", filepath.Base(videoPath), frame.Index))
		frame.MediaType = firstNonEmpty(frame.MediaType, DefaultFrameMime)
		frame.StorageRef = firstNonEmpty(frame.StorageRef, fmt.Sprintf("%s%d/frame-%d", llm.EphemeralVideoStoragePrefix, videoID, frame.Index))
		frames[i] = frame

		part := llm.ImageBase64Part(frame.MediaType, base64.StdEncoding.EncodeToString(frame.Data))
		part.Name = frame.Name
		part.SizeBytes = int64(len(frame.Data))
		part.Source = firstNonEmpty(input.Source, llm.SourceVideo)
		part.Provenance = llm.ProvenanceToolResult
		part.StorageRef = frame.StorageRef
		part.Retention = firstNonEmpty(input.Retention, llm.RetentionEphemeral)
		if err := llm.ValidateContentPart(part); err != nil {
			return nil, classify(FailureExtraction, fmt.Errorf("validate extracted frame: %w", err))
		}
		parts = append(parts, part)
	}

	return &DescribeResult{
		VideoPath: videoPath,
		Frames:    frames,
		Parts:     parts,
		Latency:   time.Since(start),
	}, nil
}

func defaultConfig(cfg Config) Config {
	if cfg.MaxFrames == 0 {
		cfg.MaxFrames = DefaultMaxFrames
	}
	if cfg.MaxFrames < 0 {
		cfg.MaxFrames = 0
	}
	if cfg.MaxFrames > MaxFrameLimit {
		cfg.MaxFrames = MaxFrameLimit
	}
	return cfg
}

func classify(kind FailureKind, err error) error {
	return &Failure{Kind: kind, Err: err}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
