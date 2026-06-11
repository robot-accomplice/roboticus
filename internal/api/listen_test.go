package api

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestListen_BindConflictReturnsError pins the fail-loud contract from the
// 2026-06-11 incident: when the API address is already owned by another
// process, the bind failure must surface synchronously to the caller so the
// daemon can stop instead of running half-alive (channels and agency up,
// clients silently reaching the squatter process).
func TestListen_BindConflictReturnsError(t *testing.T) {
	squatter, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("squatter listen: %v", err)
	}
	defer func() { _ = squatter.Close() }()

	srv := &http.Server{Addr: squatter.Addr().String()}
	ln, err := Listen(srv)
	if err == nil {
		_ = ln.Close()
		t.Fatal("Listen on an occupied address must return an error, got nil")
	}
	if !strings.Contains(err.Error(), srv.Addr) {
		t.Fatalf("bind error should name the contested address %q for the operator, got %q", srv.Addr, err.Error())
	}
}

// TestListenAndServe_BindConflictReturnsBeforeServing pins that the combined
// helper reports the bind failure synchronously (no background goroutine
// swallowing it).
func TestListenAndServe_BindConflictReturnsBeforeServing(t *testing.T) {
	squatter, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("squatter listen: %v", err)
	}
	defer func() { _ = squatter.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv := &http.Server{Addr: squatter.Addr().String()}
	if err := ListenAndServe(ctx, srv); err == nil {
		t.Fatal("ListenAndServe on an occupied address must return the bind error, got nil")
	}
}

// TestServe_GracefulShutdownOnContextCancel pins that the successful-bind path
// still shuts down cleanly when the daemon lifecycle context ends.
func TestServe_GracefulShutdownOnContextCancel(t *testing.T) {
	srv := &http.Server{Addr: "127.0.0.1:0", Handler: http.NewServeMux()}
	ln, err := Listen(srv)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, srv, ln) }()

	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("graceful shutdown should return nil, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after context cancellation")
	}
}
