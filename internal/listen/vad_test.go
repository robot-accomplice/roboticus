package listen

import "testing"

// silentFrame is a frame of pure silence: zero energy, zero crossings.
func silentFrame(n int) []int16 {
	return make([]int16, n)
}

// speechFrame is a loud, high-zero-crossing frame that stands in for voiced
// audio: alternating full-amplitude samples give both high RMS energy and the
// maximum zero-crossing count.
func speechFrame(n int) []int16 {
	frame := make([]int16, n)
	for i := range frame {
		if i%2 == 0 {
			frame[i] = 8000
		} else {
			frame[i] = -8000
		}
	}
	return frame
}

func testVADConfig() VADConfig {
	return VADConfig{EnergyFloor: 1000, MinZeroCrossings: 8, HangoverFrames: 1}
}

func TestDetectSpeech_SilenceIsNotSpeech(t *testing.T) {
	if DetectSpeech(silentFrame(160), testVADConfig()) {
		t.Fatal("a silent frame must not be classified as speech")
	}
}

func TestDetectSpeech_LoudVoicedFrameIsSpeech(t *testing.T) {
	if !DetectSpeech(speechFrame(160), testVADConfig()) {
		t.Fatal("a loud frame above the energy floor with high zero-crossings must be speech")
	}
}

func TestDetectSpeech_LoudButNoZeroCrossingsIsNotSpeech(t *testing.T) {
	// A constant DC offset has high energy but zero crossings: a hum, not voice.
	frame := make([]int16, 160)
	for i := range frame {
		frame[i] = 8000
	}
	if DetectSpeech(frame, testVADConfig()) {
		t.Fatal("a high-energy frame with no zero-crossings must not be speech")
	}
}

func TestDetectSpeech_QuietOscillationIsNotSpeech(t *testing.T) {
	// High zero-crossings but tiny amplitude: quiet background noise, not voice.
	// Pins the energy floor as load-bearing independent of the crossing check.
	frame := make([]int16, 160)
	for i := range frame {
		if i%2 == 0 {
			frame[i] = 10
		} else {
			frame[i] = -10
		}
	}
	if DetectSpeech(frame, testVADConfig()) {
		t.Fatal("a low-amplitude frame below the energy floor must not be speech")
	}
}

func TestSegmenter_EmitsOneSegmentPerContiguousRun(t *testing.T) {
	seg := NewSegmenter(testVADConfig())
	frameLen := 160
	// Two speech frames, then silence beyond the hangover, closes one segment.
	if out, done := seg.Push(speechFrame(frameLen)); done {
		t.Fatalf("segment closed too early on first speech frame: %d samples", len(out))
	}
	if _, done := seg.Push(speechFrame(frameLen)); done {
		t.Fatal("segment closed too early on second speech frame")
	}
	if _, done := seg.Push(silentFrame(frameLen)); done {
		t.Fatal("segment closed on the first silent frame, within hangover")
	}
	out, done := seg.Push(silentFrame(frameLen))
	if !done {
		t.Fatal("segment did not close once silence exceeded the hangover")
	}
	if len(out) < 2*frameLen {
		t.Fatalf("closed segment lost speech samples: got %d, want at least %d", len(out), 2*frameLen)
	}
}

func TestSegmenter_HangoverKeepsBriefPauseInOneSegment(t *testing.T) {
	seg := NewSegmenter(testVADConfig())
	frameLen := 160
	seg.Push(speechFrame(frameLen))
	if _, done := seg.Push(silentFrame(frameLen)); done {
		t.Fatal("a single mid-utterance silent frame must not split the segment (hangover)")
	}
	if _, done := seg.Push(speechFrame(frameLen)); done {
		t.Fatal("speech resuming within the hangover must stay one segment")
	}
	out, done := seg.Flush()
	if !done {
		t.Fatal("Flush must emit the in-progress segment at stream end")
	}
	if len(out) < 3*frameLen {
		t.Fatalf("bridged segment lost samples: got %d, want at least %d", len(out), 3*frameLen)
	}
}

// A continuous or falsely-voiced source that never drops below the VAD thresholds
// for longer than the hangover would otherwise keep the run active forever, growing
// the buffer without bound until the process runs out of memory. The sample cap must
// force-close the segment so the buffer is bounded regardless of how long the source
// stays voiced. Without the cap this test never sees a close and the buffer grows past
// the ceiling.
func TestSegmenter_ForceClosesAtMaxSegmentSamples(t *testing.T) {
	frameLen := 160
	cfg := testVADConfig()
	// Two frames' worth of samples: the run must close on or before it exceeds this.
	cfg.MaxSegmentSamples = 2 * frameLen
	seg := NewSegmenter(cfg)

	// Feed far more contiguous voiced frames than the cap allows; a force-close must
	// happen, and no buffered segment may ever exceed the cap.
	closed := false
	for i := 0; i < 100; i++ {
		out, done := seg.Push(speechFrame(frameLen))
		if done {
			closed = true
			if len(out) > cfg.MaxSegmentSamples {
				t.Fatalf("force-closed segment exceeded the cap: got %d samples, cap %d", len(out), cfg.MaxSegmentSamples)
			}
			if len(seg.buffer) != 0 {
				t.Fatalf("buffer must be reset after a force-close: still holds %d samples", len(seg.buffer))
			}
		}
	}
	if !closed {
		t.Fatal("a continuous voiced source must force-close the segment at the sample cap, not grow the buffer without bound")
	}
}

func TestSegmenter_FlushWithoutSpeechEmitsNothing(t *testing.T) {
	seg := NewSegmenter(testVADConfig())
	seg.Push(silentFrame(160))
	if _, done := seg.Flush(); done {
		t.Fatal("a stream of pure silence must emit no segment")
	}
}
