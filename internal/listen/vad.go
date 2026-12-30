// Package listen owns the always-on local listening loop: it pulls PCM from an
// audiocapture.Provider, gates transcription with a voice-activity detector,
// matches a wake phrase, and feeds the resulting utterance into the pipeline
// through the one canonical seam (mediaingress.Prepare). It adds no pipeline
// concept of its own and constructs no bypassing ingestion path.
package listen

import "math"

// VADConfig parameterises the voice-activity detector. It is provider-agnostic
// and I/O-free: the same thresholds classify frames from any capture backend.
type VADConfig struct {
	// EnergyFloor is the minimum root-mean-square sample amplitude a frame must
	// reach to be voiced. Below it a frame is silence regardless of crossings.
	EnergyFloor int
	// MinZeroCrossings is the minimum sign changes a frame must contain to be
	// voiced. It rejects high-energy non-speech (a DC hum, a thump) that clears
	// the energy floor but carries no voice-band oscillation.
	MinZeroCrossings int
	// HangoverFrames is how many consecutive silent frames are tolerated inside
	// a speech run before the segment is considered ended, so a brief pause
	// mid-utterance does not split one utterance into two segments.
	HangoverFrames int
	// MaxSegmentSamples caps the number of buffered samples one voiced run may reach
	// before it is force-closed, bounding the segment buffer so a continuous or
	// falsely-voiced source (music, a TV, ambient talk that never drops below the
	// thresholds for longer than the hangover) cannot grow it without bound until
	// the process runs out of memory. A non-positive value disables the cap.
	MaxSegmentSamples int
	// AdaptiveTurnEnd extends HangoverFrames when an utterance appears mid-clause.
	AdaptiveTurnEnd bool
	// MidClauseHangoverMultiplier scales HangoverFrames for incomplete utterances
	// (0 or <=1 uses DefaultListenMidClauseHangoverMultiplier).
	MidClauseHangoverMultiplier float64
}

// DetectSpeech reports whether one PCM frame is voiced. It is a pure function of
// the samples and the config: energy above the floor AND enough zero-crossings.
// Both conditions are required so neither silence nor a high-energy hum counts.
func DetectSpeech(frame []int16, cfg VADConfig) bool {
	if len(frame) == 0 {
		return false
	}
	var sumSquares float64
	crossings := 0
	for i, sample := range frame {
		sumSquares += float64(sample) * float64(sample)
		if i > 0 && signChanged(frame[i-1], sample) {
			crossings++
		}
	}
	rms := math.Sqrt(sumSquares / float64(len(frame)))
	return rms >= float64(cfg.EnergyFloor) && crossings >= cfg.MinZeroCrossings
}

// signChanged reports a zero-crossing between two adjacent samples: one is
// non-negative and the other is negative.
func signChanged(prev, cur int16) bool {
	return (prev >= 0) != (cur >= 0)
}

// Segmenter turns a stream of PCM frames into speech segments. It is stateful
// but I/O-free: the caller pushes frames pulled from a capture provider and the
// Segmenter accumulates a voiced run, closing it once silence outlasts the
// configured hangover.
type Segmenter struct {
	cfg        VADConfig
	active     bool
	silenceRun int
	buffer     []int16
}

// NewSegmenter builds a Segmenter for the given VAD thresholds.
func NewSegmenter(cfg VADConfig) *Segmenter {
	return &Segmenter{cfg: cfg}
}

// Push feeds one frame. It returns the completed segment and true when a voiced
// run has just ended (silence exceeded the hangover); otherwise it returns nil
// and false while the run continues or the stream stays silent.
func (s *Segmenter) Push(frame []int16) ([]int16, bool) {
	return s.PushWithTurnEnd(frame, false)
}

// PushWithTurnEnd feeds one frame and closes the segment using the adaptive
// hangover threshold when incomplete is true (mid-clause pause).
func (s *Segmenter) PushWithTurnEnd(frame []int16, incomplete bool) ([]int16, bool) {
	if DetectSpeech(frame, s.cfg) {
		s.active = true
		s.silenceRun = 0
		s.buffer = append(s.buffer, frame...)
		if s.overCap() {
			return s.close(), true
		}
		return nil, false
	}
	if !s.active {
		return nil, false
	}
	// Silence inside a voiced run: keep the samples (they may be bridging a
	// brief pause) until the hangover is exceeded, then close the segment.
	s.buffer = append(s.buffer, frame...)
	s.silenceRun++
	if s.silenceRun > s.cfg.EffectiveHangoverFrames(incomplete) || s.overCap() {
		return s.close(), true
	}
	return nil, false
}

// overCap reports whether the buffered segment has reached the configured maximum
// sample count, forcing a close so a continuous or falsely-voiced source cannot
// grow the buffer without bound. A non-positive cap disables the check.
func (s *Segmenter) overCap() bool {
	return s.cfg.MaxSegmentSamples > 0 && len(s.buffer) >= s.cfg.MaxSegmentSamples
}

// Flush emits any in-progress voiced run at stream end. It returns the segment
// and true when one was buffered, otherwise nil and false.
func (s *Segmenter) Flush() ([]int16, bool) {
	if !s.active {
		return nil, false
	}
	return s.close(), true
}

// Reset clears any buffered partial audio without emitting a segment
// (for example while speaker playback is active to avoid echo feedback).
func (s *Segmenter) Reset() {
	s.buffer = nil
	s.active = false
	s.silenceRun = 0
}

func (s *Segmenter) close() []int16 {
	out := s.buffer
	s.buffer = nil
	s.active = false
	s.silenceRun = 0
	return out
}
