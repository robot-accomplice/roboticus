package api

import (
	"context"

	"kopos/internal/appstate"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/schedule"
)

// cronFeatureGate builds the gate that run-now paths check, from the active profile's kept app
// manifest. If the manifest cannot be read, the gate fails closed: every gated job reports the error.
func cronFeatureGate(store *db.Store, cfg *core.Config) schedule.FeatureGate {
	gate, err := appstate.NewFeatureGate(store, cfg)
	if err != nil {
		return failedFeatureGate{err: err}
	}
	return gate
}

type failedFeatureGate struct{ err error }

func (g failedFeatureGate) FeatureReady(context.Context, string) ([]string, error) {
	return nil, g.err
}
