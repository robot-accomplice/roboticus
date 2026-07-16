package channel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// rateLimitedDoer always answers 429 with a long Retry-After, using the adapter's existing
// injectable HTTP seam rather than a new production field for testability.
//
// served is closed once the 429 has been returned, which is the OBSERVABLE moment the backoff is
// entered. The test waits on that signal instead of guessing a fixed delay: a sleep here would be
// a bet that 100ms is always enough on a loaded CI runner, and losing that bet is a flake.
type rateLimitedDoer struct {
	retryAfter string
	served     chan struct{}
}

func (d *rateLimitedDoer) Do(req *http.Request) (*http.Response, error) {
	h := http.Header{}
	h.Set("Retry-After", d.retryAfter)
	close(d.served)
	return &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    req,
	}, nil
}

// TestRecv_RateLimitBackoffHonorsCancellation pins the 429 path.
//
// The handler used a bare sleep of Telegram's Retry-After. Telegram chooses that value and it can
// be minutes, so an uninterruptible wait held the SHARED poll loop for the whole window AND
// ignored shutdown: the daemon could not stop until Telegram relented. Cancelling the context must
// interrupt the backoff promptly -- that is what makes shutdown bounded. The backoff itself still
// holds; only the waiting became cancellable.
func TestRecv_RateLimitBackoffHonorsCancellation(t *testing.T) {
	doer := &rateLimitedDoer{retryAfter: "300", served: make(chan struct{})} // 5 min: unbounded in practice
	adapter := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "t", PollTimeout: 1}, doer)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := adapter.Recv(ctx)
		done <- err
	}()

	<-doer.served // the 429 is served: Recv is in the backoff. Deterministic, not a timed guess.
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a cancelled backoff must report the cancellation, not report success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelling the context did NOT interrupt the 429 backoff: the shared poll loop stays " +
			"wedged for Telegram's chosen Retry-After and shutdown hangs behind it")
	}
}
