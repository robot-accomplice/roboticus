package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/appstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// activeFeatureGate builds the required-settings gate from the active profile's kept app manifest.
// If the manifest cannot be read it logs and returns a gate that fails closed, so features that
// declare requires_feature stay blocked instead of running with unknown settings.
func activeFeatureGate(cfg *core.Config, store *db.Store) interface {
	FeatureReady(ctx context.Context, feature string) ([]string, error)
} {
	gate, err := appstate.NewFeatureGate(store, cfg)
	if err != nil {
		log.Error().Err(err).Msg("app manifest unreadable: features that require settings stay blocked")
		return failedGate{err: err}
	}
	return gate
}

type failedGate struct{ err error }

func (g failedGate) FeatureReady(context.Context, string) ([]string, error) { return nil, g.err }
