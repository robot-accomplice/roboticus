package pipeline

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

	// Rust-aligned guards (order matches Rust reference chain).
	r.Register(&EmptyResponseGuard{})          // 1
	r.Register(&CodeAuditEvidenceOrderGuard{}) // behavior hardening
	r.Register(&SubagentClaimGuard{})          // 2
	r.Register(&ExecutionTruthGuard{})         // 3
	r.Register(&ActionVerificationGuard{})     // 4
	r.Register(&TaskDeferralGuard{})           // 5
	r.Register(&OutputContractGuard{})         // 7
	r.Register(&ModelIdentityTruthGuard{})     // 8
	r.Register(&CurrentEventsTruthGuard{})     // 9

	// Go-only guards (additive, appended after Rust-aligned set).
	r.Register(NewSystemPromptLeakGuard())
	r.Register(&ExecutionBlockGuard{})
	r.Register(&FilesystemDenialGuard{})
	r.Register(&ConfigProtectionGuard{})
	r.Register(&FinancialActionTruthGuard{}) // Financial fabrication detection
	r.Register(&WeakModelFloorGuard{})       // weak-model floor: tool-required-but-none-ran → honest blocker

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

// Chain materializes a guard chain for the given preset.
// Guard ordering matches the Rust reference chain. Go-only guards are appended
// after the Rust-aligned set so they're additive.
func (r *GuardRegistry) Chain(preset GuardSetPreset) *GuardChain {
	switch preset {
	case GuardSetFull:
		return r.chainFromNames(
			// Grounded correctness/truth verification only. Reactive style/voice and
			// infra-jargon shaping guards were removed; a guard earns reinstatement
			// only by proof that shaping is inadequate and its absence does real harm.
			"empty_response", "code_audit_evidence_order", "subagent_claim", "execution_truth",
			"action_verification", "task_deferral", "output_contract",
			"model_identity_truth", "current_events_truth",
			"system_prompt_leak", "execution_block",
			"filesystem_denial", "config_protection", "financial_action_truth",
			"weak_model_floor",
		)
	case GuardSetStream:
		// Rust streaming chain plus output-contract finalization parity.
		return r.chainFromNames(
			"subagent_claim", "current_events_truth", "output_contract",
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
