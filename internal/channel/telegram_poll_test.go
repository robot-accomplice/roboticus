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
type rateLimitedDoer struct{ retryAfter string }

func (d rateLimitedDoer) Do(req *http.Request) (*http.Response, error) {
	h := http.Header{}
	h.Set("Retry-After", d.retryAfter)
	return &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    req,
	}, nil
}

// TestRecv_RateLimitBackoffHonorsCancellation pins the 429 path.
//
// The handler used a bare time.Sleep(Retry-After). Telegram chooses that value and it can be
// minutes, so an uninterruptible sleep held the SHARED poll loop for the whole window AND ignored
// shutdown: the daemon could not stop until Telegram relented. Cancelling the context must
// interrupt the backoff promptly -- that is what makes shutdown bounded. The backoff itself still
// holds; only the waiting became cancellable.
func TestRecv_RateLimitBackoffHonorsCancellation(t *testing.T) {
	adapter := NewTelegramAdapterWithHTTP(
		TelegramConfig{Token: "t", PollTimeout: 1},
		rateLimitedDoer{retryAfter: "300"}, // 5 minutes: unbounded in practice
	)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := adapter.Recv(ctx)
		done <- err
	}()

	time.Sleep(100 * time.Millisecond) // let it reach the backoff
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a cancelled backoff must report the cancellation, not report success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the context did NOT interrupt the 429 backoff: the shared poll loop stays " +
			"wedged for Telegram's chosen Retry-After and shutdown hangs behind it")
	}
}
