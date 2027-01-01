package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/audiocapture"
	"roboticus/internal/camera"
	"roboticus/internal/core"
	"roboticus/internal/errbus"
	"roboticus/internal/listen"
	"roboticus/internal/llm"
	"roboticus/internal/mediadevices"
	"roboticus/internal/pipeline"
	"roboticus/internal/pipeline/inflight"
	"roboticus/internal/voice"
)

// startListenSession starts the always-on listen loop when [listen] is enabled,
// joined to the daemon WaitGroup for clean shutdown. The capture provider is
// OS-gated (the only backend is macOS avfoundation), so a non-macOS daemon fails
// loud here instead of spinning a loop that can never capture. A transcriber that
// cannot be built also fails loud (logged and reported). The "listen session
// started" success line is emitted only when a capture stream actually opens
// (OnCaptureOpen), never the instant the goroutine is scheduled, when capture may
// already be failing.
func (d *Daemon) startListenSession(ctx context.Context) {
	if d == nil {
		return
	}
	d.listenMu.Lock()
	d.listenBaseCtx = ctx
	d.listenMu.Unlock()
	d.reconcileListenSession(d.currentConfig())
}

// reconcileListenSession starts, restarts, or stops the ambient listen loop to
// match cfg.Listen without requiring a daemon restart. Called at boot and on
// config hot-reload.
func (d *Daemon) reconcileListenSession(cfg *core.Config) {
	if d == nil || cfg == nil {
		return
	}
	d.listenMu.Lock()
	baseCtx := d.listenBaseCtx
	if baseCtx == nil {
		d.listenMu.Unlock()
		return
	}
	if !cfg.Listen.Enabled {
		if d.listenCancel != nil {
			d.listenCancel()
			d.listenCancel = nil
		}
		wasRunning := d.listenRunning
		d.listenRunning = false
		d.eyesWindowLaunched = false
		d.listenMu.Unlock()
		if wasRunning {
			log.Info().Msg("listen session stopped via config reload")
		}
		d.publishPresenceState("idle", "")
		return
	}
	if d.listenRunning && listenConfigEquivalent(d.listenActiveCfg, cfg.Listen) && d.cameraActive == cfg.Camera.Enabled {
		d.listenMu.Unlock()
		d.publishPresenceState("listening", "")
		return
	}
	if d.listenCancel != nil {
		d.listenCancel()
		d.listenCancel = nil
	}
	listenCtx, cancel := context.WithCancel(baseCtx)
	d.listenCancel = cancel
	d.listenActiveCfg = cfg.Listen
	d.cameraActive = cfg.Camera.Enabled
	d.listenRunning = true
	d.listenMu.Unlock()

	provider, err := d.buildListenProviderFor(cfg)
	if err != nil {
		log.Error().Err(err).Msg("listen session not started: capture provider unavailable")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "listen", "capture_provider", errbus.SevWarning)
		}
		d.clearListenRunning(cancel)
		return
	}
	transcriber, err := d.buildListenTranscriberFor(cfg)
	if err != nil {
		log.Error().Err(err).Msg("listen session not started: transcriber unavailable")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "listen", "transcriber_build", errbus.SevWarning)
		}
		d.clearListenRunning(cancel)
		return
	}
	effectiveCfg := *cfg
	if strings.TrimSpace(effectiveCfg.Listen.DeviceID) == "" && d.listenProviderOverride == nil && runtime.GOOS == "darwin" {
		if defID := resolveDefaultListenDeviceID(listenCtx, effectiveCfg.Voice.FFmpegPath); defID != "" {
			effectiveCfg.Listen.DeviceID = defID
			log.Info().Str("device_id", defID).Msg("listen session selected OS default audio input device")
		}
	}
	wakePhrase := effectiveCfg.Listen.EffectiveWakePhrase()
	var startedOnce sync.Once
	onCaptureOpen := func() {
		startedOnce.Do(func() {
			log.Info().Str("wake_phrase", wakePhrase).Msg("listen session started")
			d.publishPresenceState("listening", wakePhrase)
			d.launchEyesWindow(&effectiveCfg)
			d.startCameraGazeLoop(listenCtx, effectiveCfg)
		})
	}
	runListenSession(listenCtx, effectiveCfg, provider, transcriber, d.dispatchListenTurn, onCaptureOpen, d.publishPresenceState, d.isListenMuted, d.listenBargeInDeps(), &d.wg)
}

func resolveDefaultListenDeviceID(ctx context.Context, ffmpegPath string) string {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	opts := mediadevices.Options{FFmpegPath: ffmpegPath}
	inv, err := mediadevices.DefaultService(opts).List(probeCtx, opts)
	if err != nil {
		return ""
	}
	for _, dev := range inv.Devices {
		if dev.Kind == mediadevices.KindAudioInput && dev.Selected && dev.ID != "" {
			return dev.ID
		}
	}
	return ""
}

func (d *Daemon) clearListenRunning(cancel context.CancelFunc) {
	cancel()
	d.listenMu.Lock()
	d.listenCancel = nil
	d.listenRunning = false
	d.listenMu.Unlock()
}

func listenConfigEquivalent(a, b core.ListenConfig) bool {
	return a.Enabled == b.Enabled &&
		strings.TrimSpace(a.DeviceID) == strings.TrimSpace(b.DeviceID) &&
		strings.TrimSpace(a.WakePhrase) == strings.TrimSpace(b.WakePhrase) &&
		slices.Equal(a.WakeAliases, b.WakeAliases) &&
		a.AlwaysRespond == b.AlwaysRespond &&
		strings.TrimSpace(a.STTBackend) == strings.TrimSpace(b.STTBackend) &&
		a.SampleRate == b.SampleRate &&
		a.Channels == b.Channels &&
		a.EnergyFloor == b.EnergyFloor &&
		a.HangoverFrames == b.HangoverFrames &&
		a.AdaptiveTurnEnd == b.AdaptiveTurnEnd &&
		a.MidClauseHangoverMultiplier == b.MidClauseHangoverMultiplier &&
		strings.EqualFold(strings.TrimSpace(a.Authority), strings.TrimSpace(b.Authority)) &&
		a.Speaker == b.Speaker
}

func (d *Daemon) publishPresenceState(state, detail string) {
	if d == nil || d.eventBus == nil {
		return
	}
	cfg := d.currentConfig()
	payload := map[string]any{
		"state":  state,
		"detail": detail,
	}
	if cfg != nil {
		payload["listen_enabled"] = cfg.Listen.Enabled
		payload["camera_enabled"] = cfg.Camera.Enabled
		payload["speech_style"] = strings.ToLower(strings.TrimSpace(cfg.Voice.SpeechStyle))
		payload["wake_phrase"] = cfg.Listen.EffectiveWakePhrase()
		payload["always_respond"] = cfg.Listen.AlwaysRespond
		payload["listen_authority"] = cfg.Listen.EffectiveAuthority()
		payload["eye_theme"] = d.effectiveEyeTheme()
	}
	d.eventBus.PublishEvent("presence.state", payload)
}

// listenBargeIn bundles the barge-in collaborators the listen session needs: the run-cancellation
// registry and the refusal surfacing callback. A zero value (nil canceller) keeps the session on its
// synchronous, non-interrupting path.
type listenBargeIn struct {
	canceller *inflight.TurnCanceller
	onRefused func(turnID string)
}

// listenBargeInDeps resolves the barge-in collaborators from the running pipeline. Barge-in needs the
// SAME TurnCanceller the pipeline registers each run's cancel into, so a new utterance can stop the
// turn in flight by id. A pipe that is not the concrete pipeline (a test fake) yields a nil canceller,
// which the session reads as "no barge-in" and dispatches synchronously, so the wiring never forces a
// dependency a fake cannot satisfy. The refusal callback surfaces a non-quiescing cancel as a warning
// on the error bus, the incident the session must not swallow.
func (d *Daemon) listenBargeInDeps() listenBargeIn {
	p, ok := d.pipe.(*pipeline.Pipeline)
	if !ok {
		return listenBargeIn{}
	}
	return listenBargeIn{
		canceller: p.TurnCanceller(),
		onRefused: func(turnID string) {
			if d.errBus != nil {
				d.errBus.ReportIfErr(fmt.Errorf("listen barge-in refused: turn %s did not quiesce after cancel", turnID),
					"listen", "barge_in_quiesce", errbus.SevWarning)
			}
		},
	}
}

func (d *Daemon) buildListenProviderFor(cfg *core.Config) (audiocapture.Provider, error) {
	if d.listenProviderOverride != nil {
		return d.listenProviderOverride, nil
	}
	return listenCaptureProvider(runtime.GOOS, cfg.Voice.FFmpegPath)
}

func (d *Daemon) buildListenTranscriberFor(cfg *core.Config) (voice.Transcriber, error) {
	if d.listenTranscriberOverride != nil {
		return d.listenTranscriberOverride, nil
	}
	return voice.NewTranscriptionService(listen.VoiceConfigForListen(*cfg))
}

// listenCaptureProvider selects the microphone capture provider for the given OS.
// The only implemented backend spawns ffmpeg with the avfoundation input, which
// exists only on macOS, so every other OS fails loud here rather than starting a
// loop that can never capture and would retry the missing backend forever.
func listenCaptureProvider(goos, ffmpegPath string) (audiocapture.Provider, error) {
	if goos != "darwin" {
		return nil, fmt.Errorf("listen capture is unavailable on %s: the avfoundation backend is macOS-only", goos)
	}
	return &audiocapture.FFmpegAVFoundationProvider{ExecutablePath: ffmpegPath}, nil
}

// runListenSession builds the listen Session from injected collaborators and runs
// it in a WaitGroup-tracked goroutine. It is separate from startListenSession so
// the wiring is testable with a scripted capture provider and a fake transcriber,
// no live microphone. onCaptureOpen is the session's readiness signal (nil is
// allowed); it fires when a capture stream actually opens.
func runListenSession(ctx context.Context, cfg core.Config, provider audiocapture.Provider, transcriber voice.Transcriber, dispatch listen.Dispatcher, onCaptureOpen func(), onStateChange func(string, string), isMuted func() bool, bargeIn listenBargeIn, wg *sync.WaitGroup) {
	deps := listen.Deps{
		Provider:         provider,
		Transcriber:      transcriber,
		Core:             cfg,
		Dispatch:         dispatch,
		OnCaptureOpen:    onCaptureOpen,
		OnStateChange:    onStateChange,
		IsMuted:          isMuted,
		OnBargeInRefused: bargeIn.onRefused,
		SpeakerVerifier:  buildSpeakerVerifier(cfg),
	}
	// Assign the canceller only when barge-in is actually wired. Deps.Canceller is an interface, so a
	// nil *inflight.TurnCanceller stored into it would be a NON-nil interface value, flipping the
	// session onto the barge-in path with a canceller that panics on Cancel. Leaving the field unset
	// keeps the historical synchronous path a non-concrete pipe is meant to have.
	if bargeIn.canceller != nil {
		deps.Canceller = bargeIn.canceller
	}
	session := listen.NewSession(listen.ConfigFromCore(cfg), deps)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := session.Run(ctx); err != nil {
			log.Error().Err(err).Msg("listen session ended with error")
		}
	}()
}

// dispatchListenTurn runs a wake-triggered utterance through the pipeline via the
// same runner every other surface uses, under the ambient-microphone preset, and
// speaks the reply aloud via the configured local TTS backend when voice is enabled.
func (d *Daemon) dispatchListenTurn(ctx context.Context, input pipeline.Input) error {
	if strings.TrimSpace(input.Content) == "" {
		ack := "Listening."
		if cfg := d.currentConfig(); cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.Voice.SpeechStyle), "staccato") {
			ack = "Online. Input?"
		}
		d.speakListenReply(ctx, ack)
		return nil
	}
	if cfg := d.currentConfig(); cfg != nil && cfg.Listen.Omni.Enabled && d.listenProviderOverride == nil {
		if cfg.Camera.Enabled {
			if person := d.CurrentRecognizedPerson(15 * time.Second); person != "" {
				input.Content = fmt.Sprintf("%s\n[visual identity: looking at %s]", input.Content, person)
			}
		}
		return d.dispatchOmniListenTurn(ctx, cfg, input)
	}
	if cfg := d.currentConfig(); cfg != nil && cfg.Camera.Enabled && d.listenProviderOverride == nil {
		rawUtterance := input.Content
		if person := d.CurrentRecognizedPerson(15 * time.Second); person != "" {
			input.Content = fmt.Sprintf("%s\n[visual identity: looking at %s]", input.Content, person)
		}
		if listenUtteranceNeedsVision(rawUtterance) {
			if hot := d.latestCameraCaptureResult(input.Platform, "listen_turn_vision"); hot != nil {
				input.ContentParts = append(input.ContentParts, hot.EmbeddedContentPart())
			} else if camSvc := buildCameraService(cfg.Camera); camSvc != nil {
				capCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
				res, err := camSvc.Capture(capCtx, camera.CaptureRequest{
					Channel:   input.Platform,
					Purpose:   "listen_turn_vision",
					Consent:   llm.ConsentGranted,
					Retention: llm.RetentionEphemeral,
				})
				cancel()
				if err == nil && res != nil {
					input.ContentParts = append(input.ContentParts, res.EmbeddedContentPart())
				}
			}
		}
	}
	cfg := d.currentConfig()
	authority := strings.TrimSpace(input.ListenAuthority)
	if authority == "" && cfg != nil {
		authority = cfg.Listen.EffectiveAuthority()
	}
	return d.dispatchListenPipeline(ctx, cfg, authority, input)
}

func (d *Daemon) speakListenReply(ctx context.Context, text string) {
	cfg := d.currentConfig()
	if cfg == nil || !cfg.Voice.Enabled || strings.TrimSpace(text) == "" {
		voiceEnabled := cfg != nil && cfg.Voice.Enabled
		log.Info().Bool("voice_enabled", voiceEnabled).Int("text_len", len(strings.TrimSpace(text))).Msg("listen egress: skipped")
		return
	}
	voiceCfg := voice.DefaultConfig(voice.ConfigFromCore(*cfg))
	svc, err := voice.NewSynthesisService(voiceCfg)
	if err != nil && runtime.GOOS == "darwin" && !strings.EqualFold(voiceCfg.TTSBackend, voice.BackendMacOSSay) {
		log.Warn().Err(err).Str("backend", voiceCfg.TTSBackend).Msg("listen egress: falling back to native macOS macos_say TTS")
		voiceCfg.TTSBackend = voice.BackendMacOSSay
		voiceCfg = voice.DefaultConfig(voiceCfg)
		svc, err = voice.NewSynthesisService(voiceCfg)
	}
	if err != nil {
		log.Warn().Err(err).Str("backend", voiceCfg.TTSBackend).Msg("listen egress: voice service unavailable")
		return
	}
	player, err := voice.NewAudioPlayer(voice.PlaybackConfig{Backend: voice.PlaybackAutoBackend})
	if err != nil {
		log.Warn().Err(err).Msg("listen egress: audio player unavailable")
		return
	}
	log.Info().
		Str("backend", voiceCfg.TTSBackend).
		Str("voice", voiceCfg.TTSVoice).
		Bool("stream_sentences", cfg.Voice.StreamSentences).
		Int("text_len", len(strings.TrimSpace(text))).
		Msg("listen egress: speaking reply")
	d.publishPresenceState("speaking", text)
	d.listenMuteUntilNs.Store(time.Now().Add(60 * time.Second).UnixNano())
	defer func() {
		// Keep mic muted for 500ms after playback finishes to drain room echo.
		d.listenMuteUntilNs.Store(time.Now().Add(500 * time.Millisecond).UnixNano())
		d.publishPresenceState("listening", "")
	}()
	playChunk := func(idx int, res *voice.SynthesisResult) error {
		if res == nil || len(res.Audio) == 0 {
			return nil
		}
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
		playRes, err := player.Play(ctx, tmpPath)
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
			Msg("listen egress: chunk played")
		return nil
	}
	synthReq := voice.SynthesisRequest{Voice: voiceCfg.TTSVoice}
	if cfg.Voice.StreamSentences {
		if err := svc.SynthesizeStream(ctx, text, synthReq, cfg.Voice.StreamMinChars, func(idx int, _ string, res *voice.SynthesisResult) error {
			return playChunk(idx, res)
		}); err != nil {
			if ctx.Err() != nil {
				log.Info().Err(ctx.Err()).Msg("listen egress: streaming playback cancelled")
			} else {
				log.Warn().Err(err).Str("backend", voiceCfg.TTSBackend).Msg("listen egress: streaming TTS playback failed")
			}
		}
		return
	}
	synthReq.Text = text
	res, err := svc.Synthesize(ctx, synthReq)
	if err != nil {
		if ctx.Err() != nil {
			log.Info().Err(ctx.Err()).Msg("listen egress: synthesis cancelled")
		} else {
			log.Warn().Err(err).Str("backend", voiceCfg.TTSBackend).Msg("listen egress: TTS synthesis failed")
		}
		return
	}
	if err := playChunk(0, res); err != nil {
		if ctx.Err() != nil {
			log.Info().Err(ctx.Err()).Msg("listen egress: playback cancelled")
		} else {
			log.Warn().Err(err).Str("backend", voiceCfg.TTSBackend).Int("audio_bytes", len(res.Audio)).Msg("listen egress: audio playback failed")
		}
	}
}

func (d *Daemon) isListenMuted() bool {
	if d == nil {
		return false
	}
	until := d.listenMuteUntilNs.Load()
	return until > 0 && time.Now().UnixNano() < until
}

// listenUtteranceNeedsVision reports whether a spoken utterance asks about what
// the agent sees, so non-visual queries (such as weather or reminders) skip heavy
// multimodal image encoding while still keeping the lightweight face-ID text tag.
func listenUtteranceNeedsVision(utterance string) bool {
	low := strings.ToLower(strings.TrimSpace(utterance))
	if low == "" {
		return false
	}
	for _, cue := range []string{
		"see ", "see?", "see me", "look", "watch", "camera", "wearing", "holding",
		"room", "behind me", "desk", "shirt", "glasses", "face", "who am i",
		"who is", "who's ", "what is this", "what's this", "what am i", "show you",
		"picture", "photo", "visual", "appear", "color", "colour",
	} {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

func buildSpeakerVerifier(cfg core.Config) *listen.SpeakerVerifier {
	instDir := core.InstanceDir(&cfg)
	store, err := listen.NewVoiceprintStore(filepath.Join(instDir, "voiceprints.json"))
	if err != nil {
		log.Warn().Err(err).Msg("listen speaker verification: failed to open voiceprint store")
		return nil
	}
	binPath := strings.TrimSpace(cfg.Listen.Speaker.EmbedderBin)
	if binPath == "" {
		name := "sherpa-onnx-speaker-id"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		binPath = filepath.Join(instDir, "bin", name)
	}
	modelPath := strings.TrimSpace(cfg.Listen.Speaker.EmbedderModel)
	if modelPath == "" {
		modelPath = filepath.Join(instDir, "models", "speaker", "speaker.onnx")
	}
	return &listen.SpeakerVerifier{
		Store:    store,
		Embedder: &listen.SherpaONNXEmbedder{BinaryPath: binPath, ModelPath: modelPath},
	}
}
