package routes

import "context"

// ctxKeyUnauthedLoopback marks a request that was admitted ONLY because it came from
// loopback while no API key is configured -- i.e. the caller proved nothing about who it
// is. Any local process (a package postinstall script, a browser extension's native host,
// a compromised shell) can produce such a request, so surfaces that take irreversible
// real-world action must not treat it as the operator.
//
// Lives in `routes` rather than `api` because the api package already imports routes;
// putting it the other way round would be an import cycle.
type ctxKeyUnauthedLoopback struct{}

// WithUnauthenticatedLoopback tags a request as admitted by the loopback fallback.
func WithUnauthenticatedLoopback(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyUnauthedLoopback{}, true)
}

// IsUnauthenticatedLoopback reports whether the request proved no identity.
func IsUnauthenticatedLoopback(ctx context.Context) bool {
	v, _ := ctx.Value(ctxKeyUnauthedLoopback{}).(bool)
	return v
}
