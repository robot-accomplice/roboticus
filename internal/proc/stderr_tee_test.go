package proc

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// safeBuf is written by the collector goroutine and read by the test goroutine.
type safeBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestStderrTee_ReceivesOutputOfAHealthyChild pins the reason the tee exists.
//
// WHY this matters and not just "the field is copied": the bounded ring keeps the
// LAST StderrLimit bytes and Diagnostic() reads it at FAILURE time. A child that
// exits 0 and logs more than the ring holds therefore loses everything an operator
// needed. The bundled llama-server is exactly that child: it logs one line per
// request naming how much prompt prefix it reused, and a latency investigation
// could read none of it. The test writes more than the ring holds, exits 0, and
// asserts the FIRST line survived in the tee while the ring has already dropped it.
func TestStderrTee_ReceivesOutputOfAHealthyChild(t *testing.T) {
	const limit = 64
	tee := &safeBuf{}

	p, err := Start(context.Background(), Options{
		Command:     os.Args[0],
		Args:        []string{"-test.run=^TestHelperProcess$"},
		Env:         map[string]string{"GO_PROC_HELPER": "tee-lines"}, // 40 lines: far more than the 64-byte ring
		StderrLimit: limit,
		StderrTee:   tee,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	select {
	case <-p.Done():
		if err := p.ExitErr(); err != nil {
			t.Fatalf("child exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child did not exit")
	}

	got := tee.String()
	if !strings.Contains(got, "line-0-") {
		t.Errorf("tee lost the first line; a healthy child's early output must survive.\ntee=%q", got)
	}
	if !strings.Contains(got, "line-39-") {
		t.Errorf("tee lost the last line.\ntee=%q", got)
	}

	// The ring is NOT a substitute: it has already dropped the start of the stream.
	if ring := p.Diagnostic(); strings.Contains(ring, "line-0-") {
		t.Errorf("the ring kept the first line, so this test no longer proves the tee is needed; raise the line count. ring=%q", ring)
	}
}

// TestStderrTee_NilTeeKeepsTheRing proves the tee is optional and changes nothing
// when unset. Every caller that does not set EnvSidecarLogDir takes this path.
func TestStderrTee_NilTeeKeepsTheRing(t *testing.T) {
	p, err := Start(context.Background(), Options{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperProcess$"},
		Env:     map[string]string{"GO_PROC_HELPER": "stderr-ok"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-p.Done():
		if err := p.ExitErr(); err != nil {
			t.Fatalf("child exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child did not exit")
	}
	if !strings.Contains(p.Diagnostic(), "boom") {
		t.Errorf("ring lost the output with no tee set: %q", p.Diagnostic())
	}
}
