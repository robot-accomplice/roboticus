package daemon

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/voice"

	"github.com/rs/zerolog/log"
)

// dispatchListenPipeline executes a wake-triggered utterance through the shared
// pipeline with optional listen.no_reasoning and live token-to-sentence streaming
// TTS so Duncan begins speaking the first completed sentence while later sentences
// are still decoding.
func (d *Daemon) dispatchListenPipeline(ctx context.Context, cfg *core.Config, authority string, input pipeline.Input) error {
	runCtx := ctx
	if cfg != nil && cfg.Listen.EffectiveNoReasoning() {
		runCtx = core.WithForceNoReasoning(runCtx)
	}

	var speaker *listenStreamSpeaker
	if cfg != nil && cfg.Voice.Enabled && cfg.Voice.StreamSentences && d.listenProviderOverride == nil {
		speaker = d.newListenStreamSpeaker(runCtx, cfg)
		if speaker != nil {
			runCtx = core.WithTextDeltaCallback(runCtx, speaker.OnDelta)
		}
	}

	outcome, err := pipeline.RunPipeline(runCtx, d.pipe, pipeline.PresetListenWithAuthority(input.Platform, authority), input)
	if err != nil {
		if speaker != nil {
			speaker.Abort()
		}
		d.microReact(ctx, "listen_error", "sad", "Hit a snag.", microReactionCooldown)
		return err
	}

	reply := ""
	if outcome != nil {
		reply = strings.TrimSpace(outcome.Content)
	}
	if reply != "" {
		d.publishPresenceEmotion(InferReplyEmotion(reply, nil), "", microReactionDefaultHoldMs)
	}
	if speaker != nil {
		if speaker.Finish() {
			return nil
		}
	}
	if reply != "" {
		d.speakListenReply(ctx, reply)
	}
	return nil
}

type streamedAudioChunk struct {
	idx int
	res *voice.SynthesisResult
	err error
}

// listenStreamSpeaker bridges live LLM text deltas -> SentenceAccumulator ->
// 1-ahead TTS synthesis -> sequential audio playback with echo mute and barge-in.
type listenStreamSpeaker struct {
	daemon     *Daemon
	ctx        context.Context
	cancel     context.CancelFunc
	svc        *voice.Service
	player     *voice.AudioPlayer
	voiceCfg   voice.Config
	acc        *voice.SentenceAccumulator
	mu         sync.Mutex
	closed     bool
	sentences  chan string
	done       chan struct{}
	streamed   atomic.Bool
	spokeStart atomic.Bool
}

func (d *Daemon) newListenStreamSpeaker(parent context.Context, cfg *core.Config) *listenStreamSpeaker {
	if d == nil || cfg == nil || !cfg.Voice.Enabled {
		return nil
	}
	voiceCfg := voice.DefaultConfig(voice.ConfigFromCore(*cfg))
	svc, err := voice.NewSynthesisService(voiceCfg)
	if err != nil && runtime.GOOS == "darwin" && !strings.EqualFold(voiceCfg.TTSBackend, voice.BackendMacOSSay) {
		voiceCfg.TTSBackend = voice.BackendMacOSSay
		voiceCfg = voice.DefaultConfig(voiceCfg)
		svc, err = voice.NewSynthesisService(voiceCfg)
	}
	if err != nil {
		log.Warn().Err(err).Str("backend", voiceCfg.TTSBackend).Msg("listen stream egress: voice service unavailable")
		return nil
	}
	player, err := voice.NewAudioPlayer(voice.PlaybackConfig{Backend: voice.PlaybackAutoBackend})
	if err != nil {
		log.Warn().Err(err).Msg("listen stream egress: audio player unavailable")
		return nil
	}

	streamCtx, cancel := context.WithCancel(parent)
	s := &listenStreamSpeaker{
		daemon:    d,
		ctx:       streamCtx,
		cancel:    cancel,
		svc:       svc,
		player:    player,
		voiceCfg:  voiceCfg,
		acc:       voice.NewSentenceAccumulator(cfg.Voice.StreamMinChars),
		sentences: make(chan string, 16),
		done:      make(chan struct{}),
	}
	go s.run()
	return s
}

// OnDelta receives each streamed LLM content delta and queues any completed
// sentences immediately for synthesis + playback.
func (s *listenStreamSpeaker) OnDelta(delta string) {
	if s == nil || delta == "" || s.ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	ready := s.acc.Push(delta)
	s.mu.Unlock()

	for _, sent := range ready {
		s.enqueue(sent)
	}
}

func (s *listenStreamSpeaker) enqueue(sent string) {
	sent = strings.TrimSpace(sent)
	if sent == "" || s.ctx.Err() != nil {
		return
	}
	s.streamed.Store(true)
	select {
	case s.sentences <- sent:
	case <-s.ctx.Done():
	}
}

// Abort cancels in-flight synthesis/playback (e.g. on pipeline error).
func (s *listenStreamSpeaker) Abort() {
	if s == nil {
		return
	}
	s.cancel()
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.sentences)
	}
	s.mu.Unlock()
	<-s.done
}

// Finish flushes any buffered tail sentence, waits for playback to drain, and
// reports whether at least one sentence was spoken through the streaming path.
func (s *listenStreamSpeaker) Finish() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	if !s.closed {
		tail := s.acc.Flush()
		if tail != "" && s.ctx.Err() == nil {
			s.streamed.Store(true)
			select {
			case s.sentences <- tail:
			case <-s.ctx.Done():
			}
		}
		s.closed = true
		close(s.sentences)
	}
	s.mu.Unlock()
	<-s.done
	s.cancel()
	return s.streamed.Load()
}

func (s *listenStreamSpeaker) run() {
	defer close(s.done)
	defer func() {
		if s.spokeStart.Load() {
			s.daemon.listenMuteUntilNs.Store(time.Now().Add(500 * time.Millisecond).UnixNano())
			s.daemon.publishPresenceState("listening", "")
		}
	}()

	// 1-ahead synthesis pipeline: sentence i+1 synthesizes while sentence i plays.
	audioCh := make(chan streamedAudioChunk, 1)
	go func() {
		defer close(audioCh)
		idx := 0
		for sent := range s.sentences {
			if s.ctx.Err() != nil {
				return
			}
			req := voice.SynthesisRequest{Text: sent, Voice: s.voiceCfg.TTSVoice}
			res, err := s.svc.Synthesize(s.ctx, req)
			select {
			case audioCh <- streamedAudioChunk{idx: idx, res: res, err: err}:
			case <-s.ctx.Done():
				return
			}
			if err != nil {
				return
			}
			idx++
		}
	}()

	for item := range audioCh {
		if item.err != nil {
			if s.ctx.Err() == nil {
				log.Warn().Err(item.err).Str("backend", s.voiceCfg.TTSBackend).Msg("listen stream egress: synthesis failed")
			}
			return
		}
		if item.res == nil || len(item.res.Audio) == 0 || s.ctx.Err() != nil {
			continue
		}
		if s.spokeStart.CompareAndSwap(false, true) {
			s.daemon.publishPresenceState("speaking", "")
		}
		// Refresh echo-mute window before each sentence so long replies stay muted.
		s.daemon.listenMuteUntilNs.Store(time.Now().Add(60 * time.Second).UnixNano())
		if err := s.playChunk(item.idx, item.res); err != nil {
			if s.ctx.Err() != nil {
				log.Info().Err(s.ctx.Err()).Msg("listen stream egress: playback cancelled")
			} else {
				log.Warn().Err(err).Int("chunk", item.idx).Msg("listen stream egress: playback failed")
			}
			s.cancel()
			return
		}
	}
}

func (s *listenStreamSpeaker) playChunk(idx int, res *voice.SynthesisResult) error {
	ext := strings.TrimPrefix(strings.TrimSpace(string(res.Format)), ".")
	if ext == "" {
		ext = "wav"
	}
	tmp, err := os.CreateTemp("", "roboticus-tts-*."+ext)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(res.Audio); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	playRes, err := s.player.Play(s.ctx, tmpPath)
	if err != nil {
		return err
	}
	var playMs int64
	var playBackend string
	if playRes != nil {
		playMs = playRes.Latency.Milliseconds()
		playBackend = playRes.Backend
	}
	log.Info().
		Int("chunk", idx).
		Str("backend", res.Backend).
		Str("player_backend", playBackend).
		Int("audio_bytes", len(res.Audio)).
		Int64("synth_ms", res.Latency.Milliseconds()).
		Int64("play_ms", playMs).
		Msg("listen stream egress: chunk played")
	return nil
}
