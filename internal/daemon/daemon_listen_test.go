package daemon

import (
	"context"
	"encoding/binary"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/audiocapture"
	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/voice"
)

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

	runListenSession(ctx, cfg, &scriptedListenProvider{frames: frames}, stubTranscriber{text: "hey robot hello"}, rec.dispatch, &wg)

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
