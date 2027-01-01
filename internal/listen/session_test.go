package listen

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/audiocapture"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/voice"
)

// pcmBytes packs int16 samples as little-endian s16le, the on-the-wire capture
// format, so a test frame matches what a real provider yields.
func pcmBytes(samples []int16) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(s))
	}
	return out
}

// scriptedProvider yields a canned sequence of PCM frames then holds the channel
// open until the context is cancelled, so the stream never closes mid-test and
// segment closure is driven by the scripted trailing silence, not by EOF.
type scriptedProvider struct {
	frames [][]byte
}

func (p *scriptedProvider) Stream(ctx context.Context, _ audiocapture.StreamOptions) (<-chan audiocapture.Frame, error) {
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

// captureDeathProvider emits its frames once and then closes the frame channel
// while the context is still live, standing in for a mid-stream capture death
// (the provider signals it only by closing the channel). Subsequent streams stay
// open until cancellation so the retry loop does not re-emit the utterance.
type captureDeathProvider struct {
	frames [][]byte
	calls  atomic.Int64
}

func (p *captureDeathProvider) Stream(ctx context.Context, _ audiocapture.StreamOptions) (<-chan audiocapture.Frame, error) {
	first := p.calls.Add(1) == 1
	ch := make(chan audiocapture.Frame)
	go func() {
		defer close(ch)
		if !first {
			<-ctx.Done()
			return
		}
		for _, pcm := range p.frames {
			select {
			case ch <- audiocapture.Frame{PCM: pcm}:
			case <-ctx.Done():
				return
			}
		}
		// Return without waiting on ctx: closes the channel while ctx is live, the
		// mid-stream capture-death signal.
	}()
	return ch, nil
}

// failingProvider always fails at start-up, standing in for a missing capture
// backend, so the retry-with-backoff path is exercised.
type failingProvider struct {
	calls atomic.Int64
}

func (p *failingProvider) Stream(context.Context, audiocapture.StreamOptions) (<-chan audiocapture.Frame, error) {
	p.calls.Add(1)
	return nil, fmt.Errorf("capture backend unavailable")
}

type fakeTranscriber struct {
	text    string
	backend string
	model   string
	calls   atomic.Int64
}

func (f *fakeTranscriber) Transcribe(context.Context, voice.TranscriptionRequest) (*voice.TranscriptionResult, error) {
	f.calls.Add(1)
	return &voice.TranscriptionResult{Text: f.text, Backend: f.backend, Model: f.model}, nil
}

// blockingTranscriber blocks until the passed context is cancelled, standing in for
// an unresponsive STT backend (e.g. a hung local whisper server). It records whether
// it observed a deadline so a test can assert the caller bounded the call.
type blockingTranscriber struct {
	sawDeadline atomic.Bool
}

func (b *blockingTranscriber) Transcribe(ctx context.Context, _ voice.TranscriptionRequest) (*voice.TranscriptionResult, error) {
	<-ctx.Done()
	if _, ok := ctx.Deadline(); ok {
		b.sawDeadline.Store(true)
	}
	return nil, ctx.Err()
}

type dispatchRecorder struct {
	mu     sync.Mutex
	inputs []pipeline.Input
}

func (d *dispatchRecorder) dispatch(_ context.Context, in pipeline.Input) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inputs = append(d.inputs, in)
	return nil
}

func (d *dispatchRecorder) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.inputs)
}

func (d *dispatchRecorder) first() pipeline.Input {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.inputs[0]
}

// waitFor polls a condition to a deadline. No time.Sleep: the loop yields the
// scheduler so the session goroutine makes progress.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("timed out waiting for %s", what)
}

func scriptedUtterance() [][]byte {
	return [][]byte{
		pcmBytes(speechFrame(160)),
		pcmBytes(speechFrame(160)),
		pcmBytes(silentFrame(160)),
		pcmBytes(silentFrame(160)),
	}
}

func testSessionConfig() Config {
	return Config{
		StreamOptions: audiocapture.StreamOptions{SampleRateHz: 16000, Channels: 1},
		VAD:           testVADConfig(),
		WakePhrase:    "hey robot",
		Platform:      "listen",
		RetryBackoff:  time.Millisecond,
	}
}

func TestSession_WakeHitDispatchesOneInputThroughPrepare(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &dispatchRecorder{}
	trans := &fakeTranscriber{text: "hey robot what is the weather"}
	sess := NewSession(testSessionConfig(), Deps{
		Provider:    &scriptedProvider{frames: scriptedUtterance()},
		Transcriber: trans,
		Core:        core.DefaultConfig(),
		Dispatch:    rec.dispatch,
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()

	waitFor(t, "one dispatch", func() bool { return rec.count() == 1 })
	got := rec.first()
	if got.Content != "what is the weather" {
		t.Fatalf("dispatched content must be the wake-stripped remainder: got %q", got.Content)
	}
	if got.Platform != "listen" {
		t.Fatalf("dispatched input must carry the session platform: got %q", got.Platform)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run must return nil on cancel: %v", err)
	}
	if rec.count() != 1 {
		t.Fatalf("exactly one input must be dispatched for one wake utterance: got %d", rec.count())
	}
}

// An operator auditing an ambient wake-triggered turn must be able to tell which STT
// engine produced the transcript (on-device vs a cloud endpoint). The dispatched turn
// therefore carries the transcription's engine provenance as an audio content part;
// without it the turn record names no engine and the provenance the voice package
// already returns is silently discarded.
func TestSession_DispatchedTurnNamesTranscriptionEngine(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &dispatchRecorder{}
	trans := &fakeTranscriber{text: "hey robot what is the weather", backend: "whisper.cpp", model: "whisper-base.en"}
	sess := NewSession(testSessionConfig(), Deps{
		Provider:    &scriptedProvider{frames: scriptedUtterance()},
		Transcriber: trans,
		Core:        core.DefaultConfig(),
		Dispatch:    rec.dispatch,
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()
	waitFor(t, "one dispatch", func() bool { return rec.count() == 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run must return nil on cancel: %v", err)
	}

	var enginePart *llm.ContentPart
	for i, part := range rec.first().ContentParts {
		if part.Type == llm.ContentPartAudioRef {
			enginePart = &rec.first().ContentParts[i]
			break
		}
	}
	if enginePart == nil {
		t.Fatal("the dispatched turn must carry an audio content part recording the transcription engine")
	}
	if enginePart.Backend != "whisper.cpp" || enginePart.Model != "whisper-base.en" {
		t.Fatalf("the audio part must name the STT engine the voice package returned: got backend %q model %q", enginePart.Backend, enginePart.Model)
	}
}

func TestSession_NoWakePhraseDispatchesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &dispatchRecorder{}
	trans := &fakeTranscriber{text: "what is the weather"}
	sess := NewSession(testSessionConfig(), Deps{
		Provider:    &scriptedProvider{frames: scriptedUtterance()},
		Transcriber: trans,
		Core:        core.DefaultConfig(),
		Dispatch:    rec.dispatch,
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()

	// The segment is transcribed but carries no wake phrase: fail-closed, no dispatch.
	waitFor(t, "the segment to be transcribed", func() bool { return trans.calls.Load() >= 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run must return nil on cancel: %v", err)
	}
	if rec.count() != 0 {
		t.Fatalf("a segment without the wake phrase must dispatch nothing: got %d", rec.count())
	}
}

func TestSession_MidUtteranceSegmentFlushedOnCaptureDeath(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &dispatchRecorder{}
	trans := &fakeTranscriber{text: "hey robot hello"}
	// Two voiced frames and no trailing silence: the segmenter never sees silence
	// beyond the hangover, so Push never closes the run. The only way the buffered
	// utterance reaches dispatch is a Flush when the capture stream dies mid-word.
	frames := [][]byte{pcmBytes(speechFrame(160)), pcmBytes(speechFrame(160))}
	sess := NewSession(testSessionConfig(), Deps{
		Provider:    &captureDeathProvider{frames: frames},
		Transcriber: trans,
		Core:        core.DefaultConfig(),
		Dispatch:    rec.dispatch,
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()

	// The in-flight utterance must be flushed and dispatched when capture dies, not
	// silently dropped on the way to the retry.
	waitFor(t, "the flushed in-flight utterance to dispatch", func() bool { return rec.count() == 1 })
	if got := rec.first().Content; got != "hello" {
		t.Fatalf("flushed segment must carry the wake-stripped remainder: got %q", got)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run must return nil on cancel: %v", err)
	}
}

// A hung transcriber (or a stalled downstream pipeline) must not block the capture
// loop forever: handleSegment bounds the whole transcribe-plus-dispatch with a
// deadline, so it returns and the loop resumes reading frames. Without the per-segment
// timeout, handleSegment passes the session's long-lived context straight to the
// blocking transcriber and never returns, so the loop stalls until the daemon shuts
// down. The test-side deadline turns that stall into a deterministic failure rather
// than a hung test run.
func TestSession_HandleSegmentTimesOutOnHungTranscriber(t *testing.T) {
	cfg := testSessionConfig()
	cfg.HandleTimeout = 50 * time.Millisecond
	trans := &blockingTranscriber{}
	sess := NewSession(cfg, Deps{
		Provider:    &scriptedProvider{},
		Transcriber: trans,
		Core:        core.DefaultConfig(),
		Dispatch:    (&dispatchRecorder{}).dispatch,
	})

	done := make(chan struct{})
	go func() {
		// A non-empty segment so transcription is actually attempted.
		sess.handleSegment(context.Background(), speechFrame(160))
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handleSegment did not return: a hung transcriber blocked the capture loop with no per-segment deadline")
	}
	if !trans.sawDeadline.Load() {
		t.Fatal("the transcriber must be invoked with a bounded (deadline-carrying) context so a hang cannot stall the loop forever")
	}
}

func TestSession_CaptureStartupFailureRetriesStayingIdle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &dispatchRecorder{}
	prov := &failingProvider{}
	sess := NewSession(testSessionConfig(), Deps{
		Provider:    prov,
		Transcriber: &fakeTranscriber{text: "hey robot hello"},
		Core:        core.DefaultConfig(),
		Dispatch:    rec.dispatch,
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()

	// A start-up failure must not stop the session: it retries with backoff.
	waitFor(t, "the capture provider to be retried", func() bool { return prov.calls.Load() >= 2 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run must return nil on cancel: %v", err)
	}
	if rec.count() != 0 {
		t.Fatalf("a failed capture must never fabricate a dispatch: got %d", rec.count())
	}
}

// TestSession_PersistentCaptureFailureReturnsError pins that a capture which never recovers is
// surfaced as a hard error rather than retried with Warn logs forever. Removing the
// maxConsecutiveCaptureFailures bound makes Run retry indefinitely, so the deadline below fires.
func TestSession_PersistentCaptureFailureReturnsError(t *testing.T) {
	sess := NewSession(testSessionConfig(), Deps{
		Provider:    &failingProvider{},
		Transcriber: &fakeTranscriber{text: "hey robot hi"},
		Core:        core.DefaultConfig(),
		Dispatch:    (&dispatchRecorder{}).dispatch,
	})

	done := make(chan error, 1)
	go func() { done <- sess.Run(context.Background()) }()

	// No cancel: a persistently-failing capture must give up on its OWN after the consecutive
	// bound, informing loudly (a returned error the daemon logs at Error), not looping forever.
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a persistently-failing capture must return a hard error, not nil")
		}
		if !strings.Contains(err.Error(), "giving up") {
			t.Fatalf("the error must name the persistent failure, got: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run never returned on persistent failure; the retry bound is not enforced")
	}
}
