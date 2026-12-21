package guards

import "sort"

// GuardRegistry manages named guards and materializes guard chains from presets.
type GuardRegistry struct {
	guards map[string]Guard
}

// NewGuardRegistry creates an empty guard registry.
func NewGuardRegistry() *GuardRegistry {
	return &GuardRegistry{guards: make(map[string]Guard)}
}

// NewDefaultGuardRegistry creates a registry with all built-in guards registered.
func NewDefaultGuardRegistry() *GuardRegistry {
	r := NewGuardRegistry()

	// HARD SAFETY NET ONLY. Every shaping and truthfulness guard was deleted:
	// they cost a post-response round trip each and the recorded evidence showed
	// no quality return for it. The four that remain protect against disclosure,
	// config damage and fabricated financial action, and each must still prove
	// its own value from recorded state or follow the others out.
	r.Register(&ActionVerificationGuard{})
	r.Register(NewSystemPromptLeakGuard())
	r.Register(&ConfigProtectionGuard{})
	r.Register(&FinancialActionTruthGuard{})
	r.Register(&CapabilityDenialTruthGuard{})
	r.Register(&DelegationProvenanceGuard{})
	r.Register(&ToolReplayLeakGuard{})

	return r
}

// Register adds a guard to the registry.
func (r *GuardRegistry) Register(g Guard) {
	r.guards[g.Name()] = g
}

// Get returns a guard by name.
func (r *GuardRegistry) Get(name string) (Guard, bool) {
	g, ok := r.guards[name]
	return g, ok
}

// Chain materializes a guard chain for the given preset. Full and stream share
// the same hard-safety set: a disclosure or fabricated-financial-action risk does
// not depend on whether the answer streamed.
func (r *GuardRegistry) Chain(preset GuardSetPreset) *GuardChain {
	switch preset {
	case GuardSetFull, GuardSetStream:
		return r.chainFromNames(
			"action_verification", "system_prompt_leak",
			"config_protection", "financial_action_truth",
			"capability_denial_truth", "delegation_provenance",
			"tool_replay_leak",
		)
	case GuardSetNone:
		return NewGuardChain()
	}
	return NewGuardChain()
}

func (r *GuardRegistry) chainFromNames(names ...string) *GuardChain {
	var guards []Guard
	for _, name := range names {
		if g, ok := r.guards[name]; ok {
			guards = append(guards, g)
		}
	}
	return NewGuardChain(guards...)
}

// GuardNames returns the registered guard names, sorted.
//
// It exposes NAMES only, never the guards themselves, which is why this is safe as a production
// accessor where the concrete slice is not: a guard name is already public record -- every
// violation is stored as "<name>: <reason>". The mechanic reads it to inventory guards that have
// never fired.
func (r *GuardRegistry) GuardNames() []string {
	names := make([]string, 0, len(r.guards))
	for name := range r.guards {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
