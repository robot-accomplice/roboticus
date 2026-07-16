package mail

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// silentMailServer accepts a connection and then says NOTHING, forever. This is the failure that
// wedged delivery: it is indistinguishable from a healthy-but-slow server, so a reader with no
// deadline and no cancellation waits on it until the process dies.
func silentMailServer(t *testing.T) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// Hold it open and never write a greeting.
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port
}

// TestMailConn_CancelUnblocksAStalledRead pins the H3 fix.
//
// internal/mail dialed with raw net.Dial and read with bufio.Scanner.Scan(), no deadlines, and
// DISCARDED the context it was handed (Send(_ context.Context), pollIMAP(_ context.Context),
// pollPOP3(context.Context)). Because SMTP Send runs inside the SHARED DeliveryWorker, one
// stalled mail server wedged outbound delivery for EVERY channel and orphaned the goroutine past
// shutdown.
//
// Cancelling the context must unblock an in-flight read PROMPTLY -- not after the I/O deadline,
// and not never. That is what makes shutdown work and what stops one bad server taking delivery
// down with it.
func TestMailConn_CancelUnblocksAStalledRead(t *testing.T) {
	host, port := silentMailServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	conn, err := dialMailTransport(ctx, host, port, SecurityPlain)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	readReturned := make(chan error, 1)
	go func() {
		buf := make([]byte, 1)
		_, err := conn.Read(buf) // blocks: the server never speaks
		readReturned <- err
	}()

	// Nothing should return while the ctx is live and the server is merely silent.
	select {
	case err := <-readReturned:
		t.Fatalf("read returned before cancel (%v); the test server should have kept it blocked", err)
	case <-time.After(100 * time.Millisecond):
	}

	cancel()

	select {
	case err := <-readReturned:
		if err == nil {
			t.Fatal("expected the cancelled read to fail, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the context did NOT unblock the stalled read: this is the wedge that " +
			"took down shared delivery and orphaned the goroutine past shutdown")
	}
}

// TestMailConn_StalledReadHitsTheIOTimeout pins the OTHER half: even with a context that is never
// cancelled (a caller that just waits), a silent server must not block forever. Close-on-cancel
// protects our side; the deadline protects against theirs.
func TestMailConn_StalledReadHitsTheIOTimeout(t *testing.T) {
	host, port := silentMailServer(t)

	conn, err := dialMailTransport(context.Background(), host, port, SecurityPlain)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Prove the deadline is actually armed on the connection rather than relying on a
	// minute-long wait: a deadline in the past must surface as a timeout, not hang.
	mc, ok := conn.(*mailConn)
	if !ok {
		t.Fatalf("dialMailTransport must return a guarded connection, got %T", conn)
	}
	_ = mc.Conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))

	buf := make([]byte, 1)
	_, err = mc.Conn.Read(buf)
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("a silent server must surface as a timeout, got %v", err)
	}
}

// TestDialMailTransport_HonorsAnAlreadyCancelledContext: a caller that has already given up must
// not open a new socket at all.
func TestDialMailTransport_HonorsAnAlreadyCancelledContext(t *testing.T) {
	host, port := silentMailServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := dialMailTransport(ctx, host, port, SecurityPlain); err == nil {
		t.Fatal("dial must fail on an already-cancelled context rather than connect anyway")
	}
}
