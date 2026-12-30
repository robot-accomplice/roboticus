package camera

import (
	"bytes"
	"image"
	"image/color"
	_ "image/jpeg"
	"math"
)

const (
	trackerGridW         = 80
	trackerGridH         = 60
	trackerMotionThresh  = 22
	trackerSmoothAlpha   = 0.35
	trackerDeadzone      = 0.03
	trackerMinSkinWeight = 18.0
	trackerMinMotionCnt  = 10
)

// TrackResult holds smoothed normalized gaze coordinates in [-1, 1] produced
// locally from a camera frame with zero LLM cost.
type TrackResult struct {
	GazeX    float64
	GazeY    float64
	Detected bool
	Changed  bool
}

// FaceMotionTracker performs fast (~1-2ms) pure-Go local face-region (skin-tone
// YCbCr centroid) and temporal motion tracking on low-res camera frames, modeled
// on cgro00/desk-robot's continuous tracker.
type FaceMotionTracker struct {
	prevLuma     []uint8
	gazeX        float64
	gazeY        float64
	lastEmitX    float64
	lastEmitY    float64
	hasEmitted   bool
	initialized  bool
}

// NewFaceMotionTracker returns a fresh tracker instance.
func NewFaceMotionTracker() *FaceMotionTracker {
	return &FaceMotionTracker{
		prevLuma: make([]uint8, trackerGridW*trackerGridH),
	}
}

// Track processes one JPEG frame and returns smoothed normalized gaze coordinates.
// Horizontal gaze is mirrored so moving right in front of the camera causes the
// agent's eyes to look toward the user.
func (t *FaceMotionTracker) Track(jpegBytes []byte) TrackResult {
	if t == nil || len(jpegBytes) == 0 {
		return TrackResult{}
	}
	img, _, err := image.Decode(bytes.NewReader(jpegBytes))
	if err != nil {
		return TrackResult{}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return TrackResult{}
	}

	var skinSumX, skinSumY, skinW float64
	var motSumX, motSumY float64
	var motCount int

	for gy := 0; gy < trackerGridH; gy++ {
		sy := b.Min.Y + (gy*h)/trackerGridH
		// Bias face-region search toward upper 75% of the frame where a seated head appears.
		upperBoost := 1.0
		if gy < (trackerGridH*3)/4 {
			upperBoost = 2.0
		}
		for gx := 0; gx < trackerGridW; gx++ {
			sx := b.Min.X + (gx*w)/trackerGridW
			r, g, bl, _ := img.At(sx, sy).RGBA()
			y, cb, cr := color.RGBToYCbCr(uint8(r>>8), uint8(g>>8), uint8(bl>>8))

			idx := gy*trackerGridW + gx
			if t.initialized {
				diff := int(y) - int(t.prevLuma[idx])
				if diff < 0 {
					diff = -diff
				}
				if diff >= trackerMotionThresh {
					motSumX += float64(gx)
					motSumY += float64(gy)
					motCount++
				}
			}
			t.prevLuma[idx] = y

			if y > 45 && cb >= 77 && cb <= 127 && cr >= 133 && cr <= 173 {
				skinSumX += float64(gx) * upperBoost
				skinSumY += float64(gy) * upperBoost
				skinW += upperBoost
			}
		}
	}
	t.initialized = true

	var targetX, targetY float64
	var detected bool
	hasSkin := skinW >= trackerMinSkinWeight
	hasMot := motCount >= trackerMinMotionCnt

	switch {
	case hasSkin && hasMot:
		sx := skinSumX / skinW
		sy := skinSumY / skinW
		mx := motSumX / float64(motCount)
		my := motSumY / float64(motCount)
		targetX = 0.65*sx + 0.35*mx
		targetY = 0.65*sy + 0.35*my
		detected = true
	case hasSkin:
		targetX = skinSumX / skinW
		targetY = skinSumY / skinW
		detected = true
	case hasMot:
		targetX = motSumX / float64(motCount)
		targetY = motSumY / float64(motCount)
		detected = true
	}
	if !detected {
		return TrackResult{GazeX: t.gazeX, GazeY: t.gazeY}
	}

	// Normalize to [-1, 1]; mirror X so eyes look toward the user.
	normX := -((targetX/float64(trackerGridW-1))*2.0 - 1.0)
	normY := (targetY/float64(trackerGridH-1))*2.0 - 1.0
	normX = clampUnit(normX)
	normY = clampUnit(normY)

	t.gazeX += (normX - t.gazeX) * trackerSmoothAlpha
	t.gazeY += (normY - t.gazeY) * trackerSmoothAlpha

	changed := !t.hasEmitted ||
		math.Abs(t.gazeX-t.lastEmitX) >= trackerDeadzone ||
		math.Abs(t.gazeY-t.lastEmitY) >= trackerDeadzone
	if changed {
		t.lastEmitX = t.gazeX
		t.lastEmitY = t.gazeY
		t.hasEmitted = true
	}
	return TrackResult{
		GazeX:    t.gazeX,
		GazeY:    t.gazeY,
		Detected: true,
		Changed:  changed,
	}
}

func clampUnit(v float64) float64 {
	if v < -1 {
		return -1
	}
	if v > 1 {
		return 1
	}
	return v
}
