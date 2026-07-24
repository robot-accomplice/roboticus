package listen

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/audiocapture"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/mediaingress"
	"roboticus/internal/pipeline"
	"roboticus/internal/textutil"
	"roboticus/internal/voice"
)

const (
	// defaultRetryBackoff is the idle wait between capture retries when a request
	// leaves RetryBackoff unset. The session stays idle across the backoff rather
	// than exiting, so a transient capture failure self-heals.
	defaultRetryBackoff = 2 * time.Second
	// maxConsecutiveCaptureFailures bounds retry of a capture that never recovers: past this many
	// back-to-back failures the session reports a hard error rather than logging Warn forever.
	maxConsecutiveCaptureFailures = 10
	// defaultHandleTimeout bounds one segment's transcribe-plus-dispatch when a
	// request leaves HandleTimeout unset, so a hung transcriber or a stalled pipeline
	// run cannot block the capture loop forever. The capture loop resumes reading
	// frames once the deadline fires, and the abandoned segment is logged, not
	// fabricated into a transcript.
	defaultHandleTimeout = 300 * time.Second
	// transcriptLogLimit bounds a transcript logged for diagnostics so a long
	// utterance cannot flood the log.
	transcriptLogLimit = 256
	// bytesPerSample is the width of one s16le PCM sample.
	bytesPerSample = 2
	// ListenPlatform is the pipeline platform label a mic-triggered turn carries,
	// so a listen turn is attributable to this surface like any connector message.
	ListenPlatform = "listen"
)

// Dispatcher hands a prepared pipeline.Input to the runner. It is injected so
// the session depends on the pipeline only through the canonical Input, never on
// a concrete runner, and so the loop is testable without a live pipeline.
type Dispatcher func(ctx context.Context, input pipeline.Input) error

// Config parameterises a listen Session: how to capture, how to gate speech,
// what phrase wakes a turn, and how the resulting turn is labelled.
type Config struct {
	// StreamOptions selects the capture device, sample rate, and channels.
	StreamOptions audiocapture.StreamOptions
	// VAD gates when a segment is transcribed.
	VAD VADConfig
	// WakePhrase is the literal trigger phrase (see MatchWake's recorded
	// exact-match exception).
	WakePhrase string
	// Platform labels the pipeline turn's origin channel.
	Platform string
	// AgentName optionally names the agent the turn runs as.
	AgentName string
	// RetryBackoff is the idle wait between capture retries. Zero uses
	// defaultRetryBackoff.
	RetryBackoff time.Duration
	// HandleTimeout bounds one segment's transcribe-plus-dispatch so a hung
	// transcriber or a stalled pipeline run cannot block the capture loop forever.
	// Zero uses defaultHandleTimeout.
	HandleTimeout time.Duration
}

// Deps are the collaborators a Session drives: the capture provider, the
// transcriber, the media-ingress config, and the pipeline dispatcher.
type Deps struct {
	Provider    audiocapture.Provider
	Transcriber voice.Transcriber
	Core        core.Config
	Dispatch    Dispatcher
	// OnCaptureOpen, when set, is invoked each time a capture stream successfully
	// opens (Provider.Stream returned without error). It is the honest readiness
	// signal: the caller announces "capture is live" from here rather than claiming
	// success the instant the loop goroutine is scheduled, when capture may still be
	// failing its retry-with-backoff loop.
	OnCaptureOpen func()
}

// Session is the always-on listen loop: capture -> VAD -> wake -> dispatch. It
// reaches the pipeline ONLY through mediaingress.Prepare, adding no second
// ingestion path.
type Session struct {
	cfg  Config
	deps Deps
}

// NewSession builds a Session from its config and dependencies.
func NewSession(cfg Config, deps Deps) *Session {
	return &Session{cfg: cfg, deps: deps}
}

// Run drives the loop until the context is cancelled. A capture start-up failure
// or a capture stream that ends without cancellation is a typed failure: the
// session logs it, waits an idle backoff, and retries, so it never silently
// stops and never fabricates a transcript. It returns nil on clean cancellation.
func (s *Session) Run(ctx context.Context) error {
	failures := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := s.stream(ctx); err != nil {
			failures++
			// A capture that fails this many times in a row is persistently broken (no mic, no
			// ffmpeg, a wedged device) rather than a transient hiccup. Return a real error so the
			// daemon surfaces it at Error level instead of an endless stream of Warn retries -
			// informing loudly, not giving up silently. This is also what keeps the caller's error
			// branch a live signal rather than a false promise.
			if failures >= maxConsecutiveCaptureFailures {
				return fmt.Errorf("listen capture failed %d times in a row; giving up: %w", failures, err)
			}
			log.Warn().Err(err).Int("consecutive", failures).Str("platform", s.cfg.Platform).Msg("listen capture ended; retrying after backoff")
			if !s.idleBackoff(ctx) {
				return nil
			}
			continue
		}
		return nil
	}
}

// stream opens one capture stream and consumes it until the channel closes.
// A start-up error, or a channel that closes while the context is still live
// (a mid-stream capture death, which the provider signals only by closing the
// channel), is returned as an error so Run retries. A close caused by context
// cancellation returns nil.
func (s *Session) stream(ctx context.Context) error {
	frames, err := s.deps.Provider.Stream(ctx, s.cfg.StreamOptions)
	if err != nil {
		return fmt.Errorf("capture start-up failed: %w", err)
	}
	if s.deps.OnCaptureOpen != nil {
		s.deps.OnCaptureOpen()
	}
	log.Info().Str("platform", s.cfg.Platform).Msg("listen capture stream opened")
	seg := NewSegmenter(s.cfg.VAD)
	for {
		select {
		case <-ctx.Done():
			s.flush(ctx, seg)
			return nil
		case frame, ok := <-frames:
			if !ok {
				s.flush(ctx, seg)
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("capture stream closed while still active")
			}
			if segment, done := seg.Push(bytesToSamples(frame.PCM)); done {
				s.handleSegment(ctx, segment)
			}
		}
	}
}

// flush emits any in-progress voiced run buffered in the segmenter when the stream
// ends (context cancellation or a capture-stream close) and dispatches it through
// the same path as a hangover-closed segment. Without it, a mid-utterance segment
// that never reached the hangover threshold is silently discarded when the loop
// restarts after a capture death or when the daemon shuts down, losing the buffered
// speech with no record that anything was dropped.
func (s *Session) flush(ctx context.Context, seg *Segmenter) {
	if segment, done := seg.Flush(); done {
		s.handleSegment(ctx, segment)
	}
}

// handleSegment transcribes one closed speech segment, matches the wake phrase,
// and on a hit dispatches ONE pipeline.Input built from the mediaingress.Result.
// A transcription failure drops the segment (logged) rather than fabricating a
// transcript; a wake miss is a fail-closed no-op. The whole transcribe-plus-dispatch
// runs under a bounded deadline so a hung transcriber or a stalled pipeline run
// cannot block the capture loop forever: on timeout the work returns, the segment
// is logged as abandoned, and the loop resumes reading frames.
func (s *Session) handleSegment(parent context.Context, segment []int16) {
	if len(segment) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parent, s.handleTimeout())
	defer cancel()
	req := voice.TranscriptionRequest{
		Audio:         encodeWAV(segment, s.sampleRate(), s.channels()),
		Format:        voice.AudioWav,
		SourceChannel: llm.SourceVoice,
		StorageRef:    voice.CurrentTurnStorageRef,
	}
	result, err := s.deps.Transcriber.Transcribe(ctx, req)
	if err != nil {
		log.Warn().Err(err).Str("platform", s.cfg.Platform).Msg("listen segment transcription failed; dropping segment")
		return
	}
	remainder, matched := MatchWake(result.Text, s.cfg.WakePhrase)
	if !matched {
		return
	}
	if err := s.dispatch(ctx, req, result, remainder); err != nil {
		log.Error().Err(err).Str("platform", s.cfg.Platform).Msg("listen dispatch failed")
	}
}

// handleTimeout resolves the per-segment transcribe-plus-dispatch deadline: the
// configured value, or the shipped default when unset.
func (s *Session) handleTimeout() time.Duration {
	if s.cfg.HandleTimeout > 0 {
		return s.cfg.HandleTimeout
	}
	return defaultHandleTimeout
}

// dispatch routes the wake-stripped remainder into the pipeline through the one
// canonical seam: mediaingress.Prepare produces the pipeline-facing Result, and
// the Input is built from that Result rather than by hand-filling fields that
// bypass Prepare. The transcription's engine provenance (backend and model) is
// logged and attached to the dispatched turn as an audio content part, so an
// operator auditing the turn can tell which STT engine produced the ambient
// transcript (whether it was transcribed on-device or sent to a cloud endpoint).
func (s *Session) dispatch(ctx context.Context, req voice.TranscriptionRequest, result *voice.TranscriptionResult, remainder string) error {
	prepared, err := mediaingress.Prepare(ctx, s.deps.Core, remainder, nil)
	if err != nil {
		return fmt.Errorf("media ingress failed: %w", err)
	}
	log.Info().
		Str("platform", s.cfg.Platform).
		Str("stt_backend", result.Backend).
		Str("stt_model", result.Model).
		Str("utterance", textutil.TruncateBytes(prepared.Content, transcriptLogLimit)).
		Msg("listen wake hit; dispatching turn")
	return s.deps.Dispatch(ctx, pipeline.Input{
		Content:      prepared.Content,
		ContentParts: append(prepared.Parts, provenancePart(req, result)),
		Platform:     s.cfg.Platform,
		AgentName:    s.cfg.AgentName,
	})
}

// provenancePart builds the audio content part that records the transcription's
// engine provenance (backend and model, populated by voice.AudioContentPart) on
// the dispatched turn. Its transcript text is cleared: the actionable, wake-
// stripped remainder is already the turn's Content, so this part records who
// transcribed the audio without re-injecting the raw transcript (including the
// wake phrase) into the model prompt.
func provenancePart(req voice.TranscriptionRequest, result *voice.TranscriptionResult) llm.ContentPart {
	part := voice.AudioContentPart(req, result)
	part.Text = ""
	part.Name = ListenPlatform + "-utterance." + string(voice.AudioWav)
	return part
}

// idleBackoff waits the configured backoff or until the context is cancelled. It
// reports true if the wait completed (retry) and false if the context ended.
func (s *Session) idleBackoff(ctx context.Context) bool {
	backoff := s.cfg.RetryBackoff
	if backoff <= 0 {
		backoff = defaultRetryBackoff
	}
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Session) sampleRate() int {
	if s.cfg.StreamOptions.SampleRateHz > 0 {
		return s.cfg.StreamOptions.SampleRateHz
	}
	return audiocapture.DefaultSampleRateHz
}

func (s *Session) channels() int {
	if s.cfg.StreamOptions.Channels > 0 {
		return s.cfg.StreamOptions.Channels
	}
	return audiocapture.DefaultChannels
}

// bytesToSamples reinterprets little-endian s16le PCM bytes as int16 samples,
// dropping a trailing odd byte that cannot form a whole sample.
func bytesToSamples(pcm []byte) []int16 {
	n := len(pcm) / bytesPerSample
	samples := make([]int16, n)
	for i := 0; i < n; i++ {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*bytesPerSample:]))
	}
	return samples
}

// encodeWAV wraps raw PCM16 samples in a canonical 44-byte WAV header so the
// transcriber receives a self-describing file (whisper reads WAV, not headerless
// PCM). Sample rate and channels come from the capture options.
func encodeWAV(samples []int16, sampleRateHz, channels int) []byte {
	dataLen := len(samples) * bytesPerSample
	byteRate := sampleRateHz * channels * bytesPerSample
	blockAlign := channels * bytesPerSample

	buf := make([]byte, 0, 44+dataLen)
	buf = append(buf, "RIFF"...)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(36+dataLen))
	buf = append(buf, "WAVE"...)
	buf = append(buf, "fmt "...)
	buf = binary.LittleEndian.AppendUint32(buf, 16)
	buf = binary.LittleEndian.AppendUint16(buf, 1) // PCM
	buf = binary.LittleEndian.AppendUint16(buf, uint16(channels))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(sampleRateHz))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(byteRate))
	buf = binary.LittleEndian.AppendUint16(buf, uint16(blockAlign))
	buf = binary.LittleEndian.AppendUint16(buf, 16) // bits per sample
	buf = append(buf, "data"...)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(dataLen))
	for _, s := range samples {
		buf = binary.LittleEndian.AppendUint16(buf, uint16(s))
	}
	return buf
}
