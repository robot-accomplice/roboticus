package api

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
)

// Binding a port another instance already holds must fail loud AND actionable: name the
// address and explain it's a stale/forgotten instance, so the operator clears it instead
// of debugging a cryptic EADDRINUSE (the 2026-06-11 stale-server-squat incident).
func TestListen_InUsePortGivesStaleInstanceGuidance(t *testing.T) {
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	addr := first.Addr().String()

	_, err = Listen(&http.Server{Addr: addr})
	if err == nil {
		t.Fatal("expected bind to fail on an already-in-use port")
	}
	msg := err.Error()
	if !strings.Contains(msg, "Another instance is already serving") {
		t.Fatalf("bind error lacks actionable stale-instance guidance:\n%s", msg)
	}
	if !strings.Contains(msg, addr) {
		t.Fatalf("bind error should name the conflicting address %q:\n%s", addr, msg)
	}
}

func TestIsAddrInUse(t *testing.T) {
	if !isAddrInUse(syscall.EADDRINUSE) {
		t.Fatal("EADDRINUSE must be detected")
	}
	if !isAddrInUse(errors.New("listen tcp 127.0.0.1:80: bind: address already in use")) {
		t.Fatal("string fallback must detect 'address already in use'")
	}
	if isAddrInUse(errors.New("permission denied")) {
		t.Fatal("an unrelated error must not be flagged as in-use")
	}
}
