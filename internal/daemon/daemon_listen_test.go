package daemon

import (
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/audiocapture"
	"roboticus/internal/core"
	"roboticus/internal/errbus"
	"roboticus/internal/pipeline"
	"roboticus/internal/voice"
)

// stubListenRunner is a pipeline.Runner that records the config each turn ran
// under and returns a canned error, so the daemon's real dispatchListenTurn wiring
// (RunPipeline + the listen preset) can be exercised without a live pipeline.
type stubListenRunner struct {
	mu       sync.Mutex
	calls    int
	lastCfg  pipeline.Config
	runError error
}

func (r *stubListenRunner) Run(_ context.Context, cfg pipeline.Config, _ pipeline.Input) (*pipeline.Outcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.lastCfg = cfg
	return &pipeline.Outcome{}, r.runError
}

func (r *stubListenRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *stubListenRunner) cfg() pipeline.Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastCfg
}

func listenPCM(sample int16, n int) []byte {
	out := make([]byte, n*2)
	for i := 0; i < n; i++ {
		v := sample
		if i%2 == 1 {
			v = -sample
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

type scriptedListenProvider struct {
	frames [][]byte
}

func (p *scriptedListenProvider) Stream(ctx context.Context, _ audiocapture.StreamOptions) (<-chan audiocapture.Frame, error) {
	ch := make(chan audiocapture.Frame)
	go func() {
		defer close(ch)
		for _, pcm := range p.frames {
			select {
			case ch <- audiocapture.Frame{PCM: pcm}:
			case <-ctx.Done():
				return
			}
		}
		<-ctx.Done()
	}()
	return ch, nil
}

type stubTranscriber struct{ text string }

func (s stubTranscriber) Transcribe(context.Context, voice.TranscriptionRequest) (*voice.TranscriptionResult, error) {
	return &voice.TranscriptionResult{Text: s.text}, nil
}

type listenDispatchRecorder struct {
	count atomic.Int64
	last  atomic.Value
}

func (r *listenDispatchRecorder) dispatch(_ context.Context, in pipeline.Input) error {
	r.last.Store(in.Content)
	r.count.Add(1)
	return nil
}

// TestRunListenSession_JoinsWaitGroupAndDispatchesThroughSeam proves the daemon
// wiring starts a listen session joined to the WaitGroup for clean shutdown and
// routes a wake utterance into the pipeline via the dispatcher.
func TestRunListenSession_JoinsWaitGroupAndDispatchesThroughSeam(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Listen.Enabled = true

	frames := [][]byte{listenPCM(8000, 160), listenPCM(8000, 160)}
	for i := 0; i <= cfg.Listen.EffectiveHangoverFrames()+1; i++ {
		frames = append(frames, listenPCM(0, 160))
	}

	rec := &listenDispatchRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup

	runListenSession(ctx, cfg, &scriptedListenProvider{frames: frames}, stubTranscriber{text: "hey robot hello"}, rec.dispatch, nil, nil, nil, listenBargeIn{}, &wg)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && rec.count.Load() == 0 {
		runtime.Gosched()
	}
	if rec.count.Load() != 1 {
		t.Fatalf("expected exactly one dispatched turn, got %d", rec.count.Load())
	}
	if got, _ := rec.last.Load().(string); got != "hello" {
		t.Fatalf("dispatched content must be the wake-stripped remainder: got %q", got)
	}

	cancel()
	wg.Wait() // must return: the session is joined to the WaitGroup.
}

// TestStartListenSession_EnabledWiresCaptureToAmbientPipeline exercises the real
// startListenSession body with Enabled=true: the Enabled gate, provider and
// transcriber resolution (via the test overrides, so no real mic), the
// runListenSession call, and the daemon's own dispatchListenTurn routing a wake
// hit through pipeline.RunPipeline. It fails if the runListenSession call is
// removed (no Run reaches the pipeline) or if the mic turn is routed under
// anything but ambient authority.
func TestStartListenSession_EnabledWiresCaptureToAmbientPipeline(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Listen.Enabled = true

	frames := [][]byte{listenPCM(8000, 160), listenPCM(8000, 160)}
	for i := 0; i <= cfg.Listen.EffectiveHangoverFrames()+1; i++ {
		frames = append(frames, listenPCM(0, 160))
	}

	runner := &stubListenRunner{}
	d := &Daemon{
		cfg:                       &cfg,
		pipe:                      runner,
		listenProviderOverride:    &scriptedListenProvider{frames: frames},
		listenTranscriberOverride: stubTranscriber{text: "hey robot hello"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.startListenSession(ctx)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && runner.count() == 0 {
		runtime.Gosched()
	}
	if got := runner.count(); got != 1 {
		t.Fatalf("enabled startListenSession must wire capture through to the pipeline runner exactly once: got %d Run calls", got)
	}
	if mode := runner.cfg().AuthorityMode; mode != pipeline.AuthorityAmbient {
		t.Fatalf("a mic turn must run under ambient (unauthenticated) authority: got mode %d", mode)
	}

	cancel()
	d.wg.Wait() // the session is joined to the daemon WaitGroup.
}

// TestDispatchListenTurn_PropagatesErrorUnderAmbientAuthority pins that the real
// Dispatcher wired into the pipeline surfaces a pipeline error rather than
// swallowing it, and routes the turn through the ambient listen preset.
func TestDispatchListenTurn_PropagatesErrorUnderAmbientAuthority(t *testing.T) {
	runner := &stubListenRunner{runError: errors.New("pipeline rejected the turn")}
	d := &Daemon{pipe: runner}

	err := d.dispatchListenTurn(context.Background(), pipeline.Input{Platform: "listen", Content: "hello"})
	if err == nil {
		t.Fatal("dispatchListenTurn must propagate the pipeline error, not swallow it")
	}
	if mode := runner.cfg().AuthorityMode; mode != pipeline.AuthorityAmbient {
		t.Fatalf("dispatchListenTurn must route through the ambient listen preset: got mode %d", mode)
	}
}

// captureErrSub records every error event the bus dispatches to it, so a test can prove a barge-in
// refusal actually reached the error bus.
type captureErrSub struct {
	mu     sync.Mutex
	events []errbus.ErrorEvent
}

func (c *captureErrSub) HandleError(ev errbus.ErrorEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, ev)
}

func (c *captureErrSub) snapshot() []errbus.ErrorEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]errbus.ErrorEvent(nil), c.events...)
}

// TestListenBargeInDeps_WiresRealPipelineCancellerAndRefusalToErrorBus exercises the listenBargeInDeps
// wiring itself against a REAL pipeline: it must hand the session the SAME TurnCanceller the pipeline
// registers each run's cancel into, and an onRefused closure that surfaces a non-quiescing barge-in on
// the error bus. It reddens if the type assertion is flipped (barge-in would never activate against the
// real pipeline: nil canceller) or if the onRefused body is dropped (a stuck turn's refusal would
// vanish instead of reaching the error bus).
func TestListenBargeInDeps_WiresRealPipelineCancellerAndRefusalToErrorBus(t *testing.T) {
	p := pipeline.New(pipeline.PipelineDeps{})
	sub := &captureErrSub{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := errbus.NewErrorBus(ctx, 16, sub)
	d := &Daemon{pipe: p, errBus: bus}

	deps := d.listenBargeInDeps()
	if deps.canceller == nil {
		t.Fatal("barge-in against a real pipeline must be wired to its run-cancellation registry")
	}
	if deps.canceller != p.TurnCanceller() {
		t.Fatal("barge-in must use the SAME TurnCanceller the pipeline registers each run's cancel into")
	}
	if deps.onRefused == nil {
		t.Fatal("a non-quiescing barge-in must have a surfacing callback")
	}

	deps.onRefused("turn-xyz")
	bus.Drain(2 * time.Second)

	events := sub.snapshot()
	if len(events) != 1 {
		t.Fatalf("the refusal must reach the error bus exactly once, got %d events", len(events))
	}
	ev := events[0]
	if ev.Subsystem != "listen" || ev.Op != "barge_in_quiesce" || ev.Severity != errbus.SevWarning {
		t.Fatalf("refusal must surface as a listen/barge_in_quiesce warning, got %s/%s sev %v", ev.Subsystem, ev.Op, ev.Severity)
	}
	if ev.Err == nil || !strings.Contains(ev.Err.Error(), "turn-xyz") {
		t.Fatalf("the refusal must name the stuck turn id, got %v", ev.Err)
	}
}

// TestListenBargeInDeps_NonPipelineRunnerYieldsNoBargeIn pins the other branch: a pipe that is not the
// concrete pipeline (a test fake) yields the zero barge-in, a nil canceller the session reads as "no
// barge-in, dispatch synchronously". It reddens if the type assertion is flipped so a fake wrongly
// gets a populated (and unusable) barge-in.
func TestListenBargeInDeps_NonPipelineRunnerYieldsNoBargeIn(t *testing.T) {
	d := &Daemon{pipe: &stubListenRunner{}}
	deps := d.listenBargeInDeps()
	if deps.canceller != nil || deps.onRefused != nil {
		t.Fatal("a non-pipeline runner must yield the zero barge-in: nil canceller, synchronous dispatch")
	}
}

// TestListenCaptureProvider_OSGate pins the runtime OS gate: the avfoundation
// backend is macOS-only, so every other OS must fail loud here instead of
// returning a provider whose ffmpeg input format does not exist and would retry
// forever.
func TestListenCaptureProvider_OSGate(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		if _, err := listenCaptureProvider(goos, ""); err == nil {
			t.Fatalf("listen capture must fail loud on %s (avfoundation is macOS-only)", goos)
		}
	}
	provider, err := listenCaptureProvider("darwin", "")
	if err != nil {
		t.Fatalf("listen capture must build on macOS: %v", err)
	}
	if provider == nil {
		t.Fatal("macOS listen capture provider must not be nil")
	}
}

// TestStartListenSession_DisabledIsNoOp proves a disabled [listen] section starts
// nothing: no goroutine joins the WaitGroup. The context is deliberately NOT
// cancelled, so if the gate were removed the spawned session would run its retry
// loop and the WaitGroup would block, failing the assertion.
func TestStartListenSession_DisabledIsNoOp(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Listen.Enabled = false
	d := &Daemon{cfg: &cfg}

	d.startListenSession(context.Background())

	done := make(chan struct{})
	go func() { d.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("disabled [listen] must start nothing; the WaitGroup blocked, so a session was started")
	}
}

func TestListenUtteranceNeedsVision(t *testing.T) {
	if listenUtteranceNeedsVision("tell me about the weather forecast from monroe louisiana") {
		t.Fatal("weather query must not trigger heavy camera image encoding")
	}
	for _, q := range []string{"can you see me", "what am I holding", "remember what I look like", "who am I"} {
		if !listenUtteranceNeedsVision(q) {
			t.Fatalf("expected visual query %q to attach camera frame", q)
		}
	}
}
