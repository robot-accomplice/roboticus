package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog/log"
)

// Listen binds the server's address synchronously so a bind failure (port
// already in use, permission denied) surfaces at startup instead of inside a
// background goroutine. A daemon whose API endpoint cannot bind must fail
// loudly: continuing half-alive leaves channels and agency running while
// clients silently reach whatever process owns the port (live incident
// 2026-06-11: a stale dev server squatted the production port and served a
// day-old build to the operator while production logged one ERR and carried
// on).
func Listen(srv *http.Server) (net.Listener, error) {
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		if isAddrInUse(err) {
			// The usual cause is a stale/forgotten `roboticus serve` still holding the
			// port. Turn the cryptic EADDRINUSE into an actionable message so the operator
			// can clear the stale instance rather than guess (housekeeping, not auto-kill —
			// auto-killing risks taking down the wrong process or serving a stale build).
			return nil, fmt.Errorf("api listener bind failed on %s: %w\n\n%s", srv.Addr, err, staleInstanceGuidance(srv.Addr))
		}
		return nil, fmt.Errorf("api listener bind failed on %s: %w", srv.Addr, err)
	}
	return ln, nil
}

// isAddrInUse reports whether a bind failed because the address is already in use,
// portably: errors.Is matches syscall.EADDRINUSE on unix and WSAEADDRINUSE on Windows,
// with a string fallback for wrappers that don't surface the errno cleanly.
func isAddrInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "address already in use") ||
		strings.Contains(s, "only one usage of each socket address")
}

// staleInstanceGuidance explains an in-use bind and how to clear it. Another roboticus
// instance on the same port is the common cause; we refuse to start a second one
// (it would serve a different build behind the same URL — live incident 2026-06-11).
func staleInstanceGuidance(addr string) string {
	port := addr
	if _, p, e := net.SplitHostPort(addr); e == nil && p != "" {
		port = p
	}
	return "Another instance is already serving on " + addr + " — almost certainly a stale or\n" +
		"forgotten `roboticus serve`. Roboticus will not start a second instance on the same\n" +
		"port (that would serve a different build behind the same URL).\n" +
		"  - Find it:  lsof -nP -iTCP:" + port + " -sTCP:LISTEN   (macOS/Linux)\n" +
		"  - Stop that process, then start again — or set a different [server] address in config."
}

// Serve runs the server on an already-bound listener with graceful shutdown
// support. Pair with Listen.
func Serve(ctx context.Context, srv *http.Server, ln net.Listener) error {
	errCh := make(chan error, 1)
	go func() {
		log.Info().Str("addr", srv.Addr).Msg("server listening")
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		log.Info().Msg("shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

// ListenAndServe starts the server with graceful shutdown support, binding
// synchronously via Listen so bind failures are returned to the caller before
// any serving begins.
func ListenAndServe(ctx context.Context, srv *http.Server) error {
	ln, err := Listen(srv)
	if err != nil {
		return err
	}
	return Serve(ctx, srv, ln)
}
