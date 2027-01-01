package camera

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"roboticus/internal/llm"
)

func makeSyntheticFrame(t *testing.T, patchX, patchY int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	// Dark cool background (non-skin)
	bg := color.RGBA{R: 20, G: 30, B: 50, A: 255}
	for y := 0; y < 120; y++ {
		for x := 0; x < 160; x++ {
			img.SetRGBA(x, y, bg)
		}
	}
	// Warm skin-tone face patch
	skin := color.RGBA{R: 215, G: 165, B: 135, A: 255}
	for y := patchY; y < patchY+30 && y < 120; y++ {
		for x := patchX; x < patchX+30 && x < 160; x++ {
			img.SetRGBA(x, y, skin)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestFaceMotionTracker_TracksFaceLeftAndRight(t *testing.T) {
	tr := NewFaceMotionTracker()
	leftFrame := makeSyntheticFrame(t, 15, 20)
	var resLeft TrackResult
	for i := 0; i < 6; i++ {
		resLeft = tr.Track(leftFrame)
	}
	if !resLeft.Detected {
		t.Fatal("expected face patch on left side to be detected")
	}
	// Mirrored X: left side of image => positive GazeX
	if resLeft.GazeX <= 0.25 {
		t.Fatalf("expected positive mirrored GazeX for left patch, got %.3f", resLeft.GazeX)
	}

	rightFrame := makeSyntheticFrame(t, 115, 20)
	var resRight TrackResult
	for i := 0; i < 10; i++ {
		resRight = tr.Track(rightFrame)
	}
	if !resRight.Detected {
		t.Fatal("expected face patch on right side to be detected")
	}
	if resRight.GazeX >= -0.25 {
		t.Fatalf("expected negative mirrored GazeX for right patch, got %.3f", resRight.GazeX)
	}
}

func TestScanJPEGStream_ExtractsMultipleFrames(t *testing.T) {
	f1 := makeSyntheticFrame(t, 20, 20)
	f2 := makeSyntheticFrame(t, 100, 30)
	stream := append(append([]byte{0x00, 0x11}, f1...), f2...)
	var got [][]byte
	if err := scanJPEGStream(context.Background(), bytes.NewReader(stream), func(b []byte) {
		got = append(got, b)
	}); err != nil {
		t.Fatalf("scanJPEGStream: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("extracted %d frames, want 2", len(got))
	}
	if !bytes.Equal(got[0], f1) || !bytes.Equal(got[1], f2) {
		t.Fatal("extracted frames do not match input JPEG bytes")
	}
}

func TestCaptureResultFromFrame_ValidatesContentPart(t *testing.T) {
	f := Frame{
		Data:        makeSyntheticFrame(t, 40, 40),
		ContentType: DefaultFrameMime,
		Width:       160,
		Height:      120,
		DeviceID:    "0:none",
	}
	res := CaptureResultFromFrame(f, "listen", "listen_turn_vision", llm.ConsentGranted, llm.RetentionEphemeral)
	part := res.EmbeddedContentPart()
	if err := llm.ValidateContentPart(part); err != nil {
		t.Fatalf("ValidateContentPart failed: %v", err)
	}
	if part.Data == "" {
		t.Fatal("expected EmbeddedContentPart to inline base64 frame bytes")
	}
}
