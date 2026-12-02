package daemon

import (
	"context"
	"fmt"
	"runtime"
	"sync"

	"github.com/rs/zerolog/log"

	"kopos/internal/audiocapture"
	"kopos/internal/core"
	"kopos/internal/errbus"
	"kopos/internal/listen"
	"kopos/internal/pipeline"
	"kopos/internal/pipeline/inflight"
	"kopos/internal/voice"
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
	if d.cfg == nil || !d.cfg.Listen.Enabled {
		return
	}
	provider, err := d.buildListenProvider()
	if err != nil {
		log.Error().Err(err).Msg("listen session not started: capture provider unavailable")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "listen", "capture_provider", errbus.SevWarning)
		}
		return
	}
	transcriber, err := d.buildListenTranscriber()
	if err != nil {
		log.Error().Err(err).Msg("listen session not started: transcriber unavailable")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "listen", "transcriber_build", errbus.SevWarning)
		}
		return
	}
	wakePhrase := d.cfg.Listen.EffectiveWakePhrase()
	var startedOnce sync.Once
	onCaptureOpen := func() {
		startedOnce.Do(func() {
			log.Info().Str("wake_phrase", wakePhrase).Msg("listen session started")
		})
	}
	runListenSession(ctx, *d.cfg, provider, transcriber, d.dispatchListenTurn, onCaptureOpen, d.listenBargeInDeps(), &d.wg)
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

// buildListenProvider resolves the microphone capture provider, honoring a test
// override and otherwise OS-gating the macOS-only avfoundation backend.
func (d *Daemon) buildListenProvider() (audiocapture.Provider, error) {
	if d.listenProviderOverride != nil {
		return d.listenProviderOverride, nil
	}
	return listenCaptureProvider(runtime.GOOS, d.cfg.Voice.FFmpegPath)
}

// buildListenTranscriber builds the STT transcriber the listen loop transcribes
// through, honoring a test override so the wiring is exercisable without a real
// speech backend.
func (d *Daemon) buildListenTranscriber() (voice.Transcriber, error) {
	if d.listenTranscriberOverride != nil {
		return d.listenTranscriberOverride, nil
	}
	return voice.NewTranscriptionService(listen.VoiceConfigForListen(*d.cfg))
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
func runListenSession(ctx context.Context, cfg core.Config, provider audiocapture.Provider, transcriber voice.Transcriber, dispatch listen.Dispatcher, onCaptureOpen func(), bargeIn listenBargeIn, wg *sync.WaitGroup) {
	deps := listen.Deps{
		Provider:         provider,
		Transcriber:      transcriber,
		Core:             cfg,
		Dispatch:         dispatch,
		OnCaptureOpen:    onCaptureOpen,
		OnBargeInRefused: bargeIn.onRefused,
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
// same runner every other surface uses, under the ambient-microphone preset. Reply
// egress (speaking the outcome back) is intentionally out of Part 4 scope, whose
// boundary is ingestion INTO the pipeline through the one canonical seam; a spoken-
// response surface is a separate part and has no listen-output channel yet, so the
// outcome is logged, not silently dropped.
func (d *Daemon) dispatchListenTurn(ctx context.Context, input pipeline.Input) error {
	outcome, err := pipeline.RunPipeline(ctx, d.pipe, pipeline.PresetListen(input.Platform), input)
	if err != nil {
		return err
	}
	if outcome != nil && outcome.Content != "" {
		log.Info().Str("platform", input.Platform).Msg("listen turn produced a response (egress is a later part)")
	}
	return nil
}
