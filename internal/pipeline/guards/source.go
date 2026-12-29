package guards

// Source picks the guard chain for one turn. A chain injected through the
// pipeline deps overrides every preset; without one, the default registry
// builds the chain for the preset. The zero Source has no guards.
type Source struct {
	override *GuardChain
	registry *GuardRegistry
}

// NewSource returns a Source backed by the default registry. A non-nil
// override replaces the registry chain for every preset except GuardSetNone.
func NewSource(override *GuardChain) Source {
	return Source{override: override, registry: NewDefaultGuardRegistry()}
}

// For returns the chain for preset, or nil when the turn runs no guards.
func (s Source) For(preset GuardSetPreset) *GuardChain {
	if preset == GuardSetNone {
		return nil
	}
	if s.override != nil {
		return s.override
	}
	if s.registry == nil {
		return nil
	}
	chain := s.registry.Chain(preset)
	if chain == nil || chain.Len() == 0 {
		return nil
	}
	return chain
}
