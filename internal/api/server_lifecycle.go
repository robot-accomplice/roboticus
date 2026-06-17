package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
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
		return nil, fmt.Errorf("api listener bind failed on %s: %w", srv.Addr, err)
	}
	return ln, nil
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
