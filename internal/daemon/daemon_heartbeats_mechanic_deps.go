package daemon

import (
	"roboticus/internal/mechanic"
	"roboticus/internal/pipeline/guards"
)

// autonomicMechanicDeps builds the mechanic deps for the heartbeat pass from what the daemon holds.
func (d *Daemon) autonomicMechanicDeps() mechanic.Deps {
	// RegisteredToolNames lets the wiring domain check the operator's approval gates against the
	// REAL tool surface. Supplied only here: the daemon is the one caller holding the COMPLETE
	// registry (built-ins plus synced plugin tools), and a partial list would report correctly
	// gated tools as inert -- a false alarm on a security knob.
	deps := mechanic.Deps{Store: d.store, Config: d.cfg, ConfigPath: d.configPath}
	if d.tools != nil {
		deps.RegisteredToolNames = d.tools.Names()
	}
	// The keystore holds the OAuth grants the capability domain reads. Supplied only when it is
	// actually unlocked: the domain declines its grant checks without one rather than reporting
	// every grant as missing.
	if d.ks != nil && d.ks.IsUnlocked() {
		deps.CapabilitySecrets = d.ks
	}
	// The registered guard set, for the loops domain's never-fired inventory. Taken from the same
	// default registry the pipeline builds its chains from, so the two cannot name different guards.
	deps.ActiveGuardNames = guards.NewDefaultGuardRegistry().GuardNames()
	// The live embedding tier, so the capability domain reads the tier the daemon serves instead
	// of probing the embedder on every heartbeat (KOP-457).
	if d.appState != nil {
		deps.LiveEmbeddingTier = d.appState.CurrentEmbeddingTier
	}
	return deps
}
