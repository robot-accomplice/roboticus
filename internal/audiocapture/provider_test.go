package audiocapture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const streamTestDeadline = 5 * time.Second

// writeFakeFFmpeg writes an executable POSIX shell script that stands in for
// ffmpeg: it ignores the avfoundation argv and emits body to stdout. This lets
// the streaming path be driven deterministically without a live microphone.
func writeFakeFFmpeg(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake ffmpeg backend requires a POSIX shell")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-ffmpeg")
	script := "#!/bin/sh\n" + body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	return path
}

func recvFrame(t *testing.T, ch <-chan Frame) (Frame, bool) {
	t.Helper()
	select {
	case f, ok := <-ch:
		return f, ok
	case <-time.After(streamTestDeadline):
		t.Fatal("timed out waiting on frame channel")
		return Frame{}, false
	}
}

func TestStreamMissingFFmpegReturnsActionableError(t *testing.T) {
	provider := &FFmpegAVFoundationProvider{ExecutablePath: filepath.Join(t.TempDir(), "no-such-ffmpeg")}
	ch, err := provider.Stream(context.Background(), StreamOptions{})
	if err == nil {
		t.Fatal("expected error when ffmpeg is absent, got nil")
	}
	if ch != nil {
		t.Fatalf("expected nil channel on start-up failure, got %v", ch)
	}
	if !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("error must name ffmpeg so it is actionable, got %q", err.Error())
	}
	var typed *Error
	if !errors.As(err, &typed) || typed.Class != FailureUnavailable {
		t.Fatalf("expected typed %q failure, got %v", FailureUnavailable, err)
	}
}

func TestServiceStreamMissingFFmpegSurfacesResolverError(t *testing.T) {
	provider := &FFmpegAVFoundationProvider{ExecutablePath: filepath.Join(t.TempDir(), "no-such-ffmpeg")}
	svc := NewService(Config{Enabled: true}, map[string]Provider{ProviderFFmpegAVFoundation: provider})
	ch, err := svc.Stream(context.Background(), StreamRequest{})
	if err == nil || ch != nil {
		t.Fatalf("expected actionable error and nil channel, got ch=%v err=%v", ch, err)
	}
	if !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("service must surface the resolver error, got %q", err.Error())
	}
}

func TestServiceUnknownProviderErrors(t *testing.T) {
	svc := NewService(Config{Enabled: true}, map[string]Provider{
		ProviderFFmpegAVFoundation: &FFmpegAVFoundationProvider{},
	})
	ch, err := svc.Stream(context.Background(), StreamRequest{Provider: "does-not-exist"})
	if err == nil || ch != nil {
		t.Fatalf("expected error and nil channel for unknown provider, got ch=%v err=%v", ch, err)
	}
	if !strings.Contains(err.Error(), "does-not-exist") {
		t.Fatalf("error must name the unknown provider, got %q", err.Error())
	}
	var typed *Error
	if !errors.As(err, &typed) || typed.Class != FailureUnavailable {
		t.Fatalf("expected typed %q failure, got %v", FailureUnavailable, err)
	}
}

func TestServiceDisabledErrors(t *testing.T) {
	svc := NewService(Config{Enabled: false}, map[string]Provider{
		ProviderFFmpegAVFoundation: &FFmpegAVFoundationProvider{},
	})
	ch, err := svc.Stream(context.Background(), StreamRequest{})
	if err == nil || ch != nil {
		t.Fatalf("expected disabled error and nil channel, got ch=%v err=%v", ch, err)
	}
	var typed *Error
	if !errors.As(err, &typed) || typed.Class != FailureDisabled {
		t.Fatalf("expected typed %q failure, got %v", FailureDisabled, err)
	}
}

func TestServiceStreamsPCMFramesFromBackend(t *testing.T) {
	fake := writeFakeFFmpeg(t, "printf 'KOPOSPCM'\n")
	svc := NewService(Config{Enabled: true}, map[string]Provider{
		ProviderFFmpegAVFoundation: &FFmpegAVFoundationProvider{ExecutablePath: fake},
	})
	ch, err := svc.Stream(context.Background(), StreamRequest{})
	if err != nil {
		t.Fatalf("unexpected stream error: %v", err)
	}
	if ch == nil {
		t.Fatal("expected a frame channel, got nil")
	}
	var got []byte
	deadline := time.After(streamTestDeadline)
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				if string(got) != "KOPOSPCM" {
					t.Fatalf("streamed PCM = %q, want %q", string(got), "KOPOSPCM")
				}
				return
			}
			got = append(got, f.PCM...)
		case <-deadline:
			t.Fatalf("timed out; streamed %q so far", string(got))
		}
	}
}

func TestProviderClosesChannelOnContextCancel(t *testing.T) {
	// A backend that keeps emitting until killed proves cancellation stops the
	// stream: the frame channel must close after the context is cancelled. The
	// loop forks no child that could inherit and hold the stdout pipe open, so
	// killing the shell closes the pipe promptly (as real ffmpeg does); pipe
	// backpressure bounds the loop once the consumer stops reading.
	fake := writeFakeFFmpeg(t, "while true; do printf 'beep'; done\n")
	provider := &FFmpegAVFoundationProvider{ExecutablePath: fake}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := provider.Stream(ctx, StreamOptions{})
	if err != nil {
		cancel()
		t.Fatalf("unexpected stream error: %v", err)
	}
	if _, ok := recvFrame(t, ch); !ok {
		cancel()
		t.Fatal("expected at least one frame before cancel")
	}
	cancel()
	deadline := time.After(streamTestDeadline)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return // channel closed after cancel, as required
			}
		case <-deadline:
			t.Fatal("frame channel did not close after context cancel")
		}
	}
}

func TestProviderExitsOnCtxDoneWhenConsumerStopsReadingBeforeCancel(t *testing.T) {
	// Exercises the leak guard in the capture goroutine's select: once the
	// consumer stops reading, the next send on the unbuffered frames channel
	// has no receiver and blocks. Killing the fake ffmpeg process does not
	// unblock that send; only ctx.Done() can. If that case were removed, the
	// goroutine (and the ffmpeg process it holds via cmd.Wait) would leak
	// forever whenever a consumer abandons the stream before cancelling.
	fake := writeFakeFFmpeg(t, "while true; do printf 'beep'; done\n")
	provider := &FFmpegAVFoundationProvider{ExecutablePath: fake}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := provider.Stream(ctx, StreamOptions{})
	if err != nil {
		cancel()
		t.Fatalf("unexpected stream error: %v", err)
	}
	if _, ok := recvFrame(t, ch); !ok {
		cancel()
		t.Fatal("expected at least one frame before abandoning the consumer")
	}

	// Stop reading here: do not receive from ch again except for the single
	// bounded check below. The producer's next send now has no receiver, so
	// it can only be freed by ctx.Done().
	cancel()

	// Drain any frame that was ALREADY in flight, then require the close.
	//
	// The property under test is that ctx.Done() frees the goroutine, not that no further
	// frame is ever observed. When cancel() lands, the producer's select has BOTH cases
	// ready at once -- the send that was blocked now has a receiver again, and ctx.Done()
	// is closed -- and Go chooses uniformly between ready cases. So a single additional
	// frame is a legal interleaving, and asserting on the FIRST receive made this test fail
	// on the coin flip rather than on a leak. CI lost that flip on the ubuntu shard.
	//
	// The deadline still fails a genuine leak: a goroutine that never exits closes nothing,
	// and the bound below stops a runaway producer from masking one.
	const maxInFlight = 16
	deadline := time.After(streamTestDeadline)
	for i := 0; ; i++ {
		select {
		case _, ok := <-ch:
			if !ok {
				return // the goroutine exited and closed the channel: the guard works
			}
			if i >= maxInFlight {
				t.Fatal("frames kept arriving after ctx cancel; the capture goroutine is not exiting on ctx.Done()")
			}
		case <-deadline:
			t.Fatal("capture goroutine leaked: frames channel did not close within deadline after ctx cancel with an abandoned consumer")
		}
	}
}
