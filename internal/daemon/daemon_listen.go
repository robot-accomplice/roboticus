package daemon

import (
	"context"
	"sync"

	"github.com/rs/zerolog/log"

	"roboticus/internal/audiocapture"
	"roboticus/internal/core"
	"roboticus/internal/listen"
	"roboticus/internal/pipeline"
	"roboticus/internal/voice"
)

// startListenSession starts the always-on listen loop when [listen] is enabled,
// joined to the daemon WaitGroup for clean shutdown. A transcriber that cannot be
// built fails loud (logged and reported) rather than silently disabling the loop.
func (d *Daemon) startListenSession(ctx context.Context) {
	if d.cfg == nil || !d.cfg.Listen.Enabled {
		return
	}
	transcriber, err := voice.NewTranscriptionService(listen.VoiceConfigForListen(*d.cfg))
	if err != nil {
		log.Error().Err(err).Msg("listen session not started: transcriber unavailable")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "listen", "transcriber_build", core.SevWarning)
		}
		return
	}
	provider := &audiocapture.FFmpegAVFoundationProvider{ExecutablePath: d.cfg.Voice.FFmpegPath}
	runListenSession(ctx, *d.cfg, provider, transcriber, d.dispatchListenTurn, &d.wg)
	log.Info().Str("wake_phrase", d.cfg.Listen.EffectiveWakePhrase()).Msg("listen session started")
}

// runListenSession builds the listen Session from injected collaborators and runs
// it in a WaitGroup-tracked goroutine. It is separate from startListenSession so
// the wiring is testable with a scripted capture provider and a fake transcriber,
// no live microphone.
func runListenSession(ctx context.Context, cfg core.Config, provider audiocapture.Provider, transcriber voice.Transcriber, dispatch listen.Dispatcher, wg *sync.WaitGroup) {
	session := listen.NewSession(listen.ConfigFromCore(cfg), listen.Deps{
		Provider:    provider,
		Transcriber: transcriber,
		Core:        cfg,
		Dispatch:    dispatch,
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := session.Run(ctx); err != nil {
			log.Error().Err(err).Msg("listen session ended with error")
		}
	}()
}

// dispatchListenTurn runs a wake-triggered utterance through the pipeline via the
// same runner every other surface uses. Reply egress (speaking the outcome back)
// is intentionally out of Part 4 scope, whose boundary is ingestion INTO the
// pipeline through the one canonical seam; a spoken-response surface is a separate
// part and has no listen-output channel yet, so the outcome is logged, not
// silently dropped.
func (d *Daemon) dispatchListenTurn(ctx context.Context, input pipeline.Input) error {
	outcome, err := pipeline.RunPipeline(ctx, d.pipe, pipeline.PresetChannel(input.Platform), input)
	if err != nil {
		return err
	}
	if outcome != nil && outcome.Content != "" {
		log.Info().Str("platform", input.Platform).Msg("listen turn produced a response (egress is a later part)")
	}
	return nil
}
