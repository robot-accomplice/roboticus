package camera

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"path/filepath"
	"strings"
	"testing"
)

type stubFaceEmbedder struct {
	faces []DetectedFace
	err   error
}

func (s stubFaceEmbedder) DetectAndEmbed(_ context.Context, _ []byte) ([]DetectedFace, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.faces, nil
}

func TestFaceRecognizer_EnrollAndRecognizeKnownPerson(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "faceprints.json")
	store, err := NewFaceprintStore(storePath)
	if err != nil {
		t.Fatalf("NewFaceprintStore: %v", err)
	}

	rec := &FaceRecognizer{
		Store: store,
		Embedder: stubFaceEmbedder{
			faces: []DetectedFace{
				{Box: [4]float64{0.2, 0.2, 0.3, 0.4}, Confidence: 0.96, Embedding: []float32{1, 0, 0, 0}},
			},
		},
	}

	fp, err := rec.EnrollFromJPEG(context.Background(), "Jon", []byte("jpeg"))
	if err != nil {
		t.Fatalf("EnrollFromJPEG: %v", err)
	}
	if fp.Name != "Jon" || fp.SampleCount != 1 {
		t.Fatalf("enrolled faceprint = %+v", fp)
	}

	// Second enrollment sample merges into centroid (SampleCount == 2).
	fp2, err := rec.EnrollFromJPEG(context.Background(), "Jon", []byte("jpeg2"))
	if err != nil {
		t.Fatalf("second EnrollFromJPEG: %v", err)
	}
	if fp2.SampleCount != 2 {
		t.Fatalf("SampleCount = %d, want 2", fp2.SampleCount)
	}

	// Reload from disk and verify recognition.
	reloaded, err := NewFaceprintStore(storePath)
	if err != nil {
		t.Fatalf("reload faceprints: %v", err)
	}
	rec2 := &FaceRecognizer{
		Store: reloaded,
		Embedder: stubFaceEmbedder{
			faces: []DetectedFace{
				{Box: [4]float64{0.1, 0.2, 0.2, 0.3}, Confidence: 0.95, Embedding: []float32{0.92, 0.15, 0, 0}},
				{Box: [4]float64{0.6, 0.2, 0.2, 0.3}, Confidence: 0.91, Embedding: []float32{0, 0, 1, 0}},
			},
		},
	}
	got, err := rec2.Recognize(context.Background(), []byte("jpeg"))
	if err != nil {
		t.Fatalf("Recognize: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d faces, want 2", len(got))
	}
	if !got[0].Matched || got[0].Name != "Jon" {
		t.Fatalf("face 0 = %+v, want matched Jon", got[0])
	}
	if got[1].Matched || got[1].Name != "Unknown" {
		t.Fatalf("face 1 = %+v, want Unknown", got[1])
	}

	// Multi-face targeted enrollment: click the second face on the right side (x=0.6).
	rightBox := [4]float64{0.6, 0.2, 0.2, 0.3}
	if _, err := rec2.EnrollFaceAtBox(context.Background(), "Alice", []byte("jpeg"), &rightBox); err != nil {
		t.Fatalf("EnrollFaceAtBox Alice: %v", err)
	}
	gotAfter, err := rec2.Recognize(context.Background(), []byte("jpeg"))
	if err != nil {
		t.Fatalf("Recognize after multi-face enroll: %v", err)
	}
	if !gotAfter[0].Matched || gotAfter[0].Name != "Jon" {
		t.Fatalf("face 0 = %+v, want Jon", gotAfter[0])
	}
	if !gotAfter[1].Matched || gotAfter[1].Name != "Alice" {
		t.Fatalf("face 1 = %+v, want Alice", gotAfter[1])
	}
}

func TestFaceRecognizer_EnrollStoresCroppedThumbnail(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 160; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode test jpeg: %v", err)
	}

	storePath := filepath.Join(t.TempDir(), "faceprints.json")
	store, err := NewFaceprintStore(storePath)
	if err != nil {
		t.Fatalf("NewFaceprintStore: %v", err)
	}
	rec := &FaceRecognizer{
		Store: store,
		Embedder: stubFaceEmbedder{
			faces: []DetectedFace{{Box: [4]float64{0.25, 0.2, 0.3, 0.4}, Confidence: 0.95, Embedding: []float32{1, 0, 0, 0}}},
		},
	}

	fp, err := rec.EnrollFromJPEG(context.Background(), "Jon", buf.Bytes())
	if err != nil {
		t.Fatalf("EnrollFromJPEG: %v", err)
	}
	if !strings.HasPrefix(fp.Thumbnail, "data:image/jpeg;base64,") {
		t.Fatalf("expected JPEG data URI thumbnail, got %q", fp.Thumbnail)
	}

	reloaded, err := NewFaceprintStore(storePath)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	list := reloaded.List()
	if len(list) != 1 || list[0].Thumbnail != fp.Thumbnail {
		t.Fatalf("thumbnail did not persist across reload: %+v", list)
	}
}
