package video

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/llm"
)

type fakeExtractor struct {
	frames []Frame
	err    error
	req    ExtractRequest
}

func (f *fakeExtractor) ExtractFrames(_ context.Context, req ExtractRequest) ([]Frame, error) {
	f.req = req
	return f.frames, f.err
}

func TestServiceExtract_CreatesCanonicalVideoFrameParts(t *testing.T) {
	videoPath := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("video-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	extractor := &fakeExtractor{frames: []Frame{{Data: []byte("jpeg-one")}, {Data: []byte("jpeg-two")}}}
	svc := NewService(Config{Enabled: true, MaxVideoSizeBytes: 1024, MaxFrames: 2}, extractor)

	result, err := svc.Extract(context.Background(), DescribeInput{VideoPath: videoPath})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if extractor.req.MaxFrames != 2 {
		t.Fatalf("max frames = %d, want 2", extractor.req.MaxFrames)
	}
	if len(result.Parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(result.Parts))
	}
	for _, part := range result.Parts {
		if part.Type != llm.ContentPartImageBase64 {
			t.Fatalf("part type = %s, want image_base64", part.Type)
		}
		if part.Source != llm.SourceVideo {
			t.Fatalf("source = %s, want video", part.Source)
		}
		if part.Provenance != llm.ProvenanceToolResult {
			t.Fatalf("provenance = %s, want tool_result", part.Provenance)
		}
		if part.Retention != llm.RetentionEphemeral {
			t.Fatalf("retention = %s, want ephemeral", part.Retention)
		}
		if part.StorageRef == "" {
			t.Fatal("expected storage ref")
		}
		if err := llm.ValidateContentPart(part); err != nil {
			t.Fatalf("ValidateContentPart: %v", err)
		}
	}
}

func TestServiceExtract_RejectsOversizedVideo(t *testing.T) {
	videoPath := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("too large"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := NewService(Config{Enabled: true, MaxVideoSizeBytes: 3, MaxFrames: 1}, &fakeExtractor{})
	_, err := svc.Extract(context.Background(), DescribeInput{VideoPath: videoPath})
	if err == nil {
		t.Fatal("expected oversized error")
	}
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != FailureOversized {
		t.Fatalf("error = %v, want oversized failure", err)
	}
}

func TestServiceExtract_DisabledFailsBeforeExtractor(t *testing.T) {
	videoPath := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	extractor := &fakeExtractor{frames: []Frame{{Data: []byte("jpeg")}}}
	svc := NewService(Config{Enabled: false, MaxFrames: 1}, extractor)
	_, err := svc.Extract(context.Background(), DescribeInput{VideoPath: videoPath})
	if err == nil {
		t.Fatal("expected disabled error")
	}
	if extractor.req.VideoPath != "" {
		t.Fatalf("extractor should not run when disabled: %#v", extractor.req)
	}
}
