package routes

import (
	"context"

	"roboticus/internal/pipeline"
)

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

// APIPresetFor returns the pipeline preset an API turn must run under, downgrading to
// the unauthenticated preset when the request proved no identity.
//
// It exists so the two agent-turn entry points cannot drift apart, and so adding a third
// is a question the author has to answer. Before this, the loopback tag had exactly two
// consumers, both governing the BROWSER (lifecycle and state-changing actions), while the
// route that runs an agent turn -- with bash, config_set and wallet spend behind it --
// read the tag nowhere and resolved to the configured api_authority ("operator" by
// default). The narrower surface was gated and the wider one was not.
//
// MUST be given the REQUEST's context: a handler that swaps in a detached context for
// timeout control (see AgentMessage) drops the tag, and reading the preset from that
// context silently restores the old behavior.
func APIPresetFor(ctx context.Context) pipeline.Config {
	if IsUnauthenticatedLoopback(ctx) {
		return pipeline.PresetUnauthenticatedAPI()
	}
	return pipeline.PresetAPI()
}
