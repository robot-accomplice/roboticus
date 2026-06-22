package core

// config_enums.go holds the single-source enum value sets for config fields whose
// settable values are an enumeration, plus their membership validators. Each
// Valid*() accessor is THE authoritative ordered set for its field: the config
// validator checks membership against it, the config-enum registry
// (ConfigEnumValidators) exposes it, and the UI/API schema (configstate
// knownEnums) references it. One accessor per field means the validator, the
// registry, and the UI schema cannot drift — the configstate coherency test
// asserts all three agree for every enum field. Adding a new config enum without
// wiring an accessor + validator + registry entry fails that test.

// containsString reports exact (case-sensitive) membership. Config enum values
// are canonical lowercase/snake tokens persisted verbatim, so exact match is the
// correct contract (mirrors the pre-registry validators' switch behavior).
func containsString(values []string, needle string) bool {
	for _, v := range values {
		if v == needle {
			return true
		}
	}
	return false
}

// Session scope-mode single source. Previously triplicated as literals in
// configstate/schema.go (knownEnums), core/config_validation.go (validateSession),
// and internal/operator/candidates.go (scopeModes). All three now reference this.
const (
	SessionScopeAgent = "agent"
	SessionScopePeer  = "peer"
	SessionScopeGroup = "group"
)

func ValidSessionScopeModes() []string {
	return []string{SessionScopeAgent, SessionScopePeer, SessionScopeGroup}
}

func ValidSessionScopeMode(v string) bool { return containsString(ValidSessionScopeModes(), v) }

// Context-budget channel-minimum single source. The same L0..L3 set is mirrored
// by a SQL CHECK on captured_turns.complexity_level (internal/db schema_ddl.go);
// a DB-CHECK<->Go-enum test (configstate) guards that mirror.
const (
	ChannelMinimumL0 = "L0"
	ChannelMinimumL1 = "L1"
	ChannelMinimumL2 = "L2"
	ChannelMinimumL3 = "L3"
)

func ValidChannelMinimums() []string {
	return []string{ChannelMinimumL0, ChannelMinimumL1, ChannelMinimumL2, ChannelMinimumL3}
}

func ValidChannelMinimum(v string) bool { return containsString(ValidChannelMinimums(), v) }

// Models routing-mode single source. The validator additionally tolerates the
// empty string (unset -> resolves to the default strategy); the settable,
// UI-offered set is the non-empty modes below.
const (
	RoutingModePrimary   = "primary"
	RoutingModeFallback  = "fallback"
	RoutingModeAuto      = "auto"
	RoutingModeRouted    = "routed"
	RoutingModeMetascore = "metascore"
)

func ValidRoutingModes() []string {
	return []string{RoutingModePrimary, RoutingModeFallback, RoutingModeAuto, RoutingModeRouted, RoutingModeMetascore}
}

func ValidRoutingMode(v string) bool { return containsString(ValidRoutingModes(), v) }

// Agent composition-policy single source (multi-agent orchestration strategy).
const (
	CompositionPolicyPropose    = "propose"
	CompositionPolicySequential = "sequential"
	CompositionPolicyParallel   = "parallel"
	CompositionPolicyAdaptive   = "adaptive"
)

func ValidCompositionPolicies() []string {
	return []string{CompositionPolicyPropose, CompositionPolicySequential, CompositionPolicyParallel, CompositionPolicyAdaptive}
}

func ValidCompositionPolicy(v string) bool { return containsString(ValidCompositionPolicies(), v) }

// Agent skill-creation-rigor single source (Rust parity: generate|validate|full).
const (
	SkillCreationRigorGenerate = "generate"
	SkillCreationRigorValidate = "validate"
	SkillCreationRigorFull     = "full"
)

func ValidSkillCreationRigors() []string {
	return []string{SkillCreationRigorGenerate, SkillCreationRigorValidate, SkillCreationRigorFull}
}

func ValidSkillCreationRigor(v string) bool { return containsString(ValidSkillCreationRigors(), v) }

// Agent output-validation-policy single source (Rust parity: strict|sample|off).
const (
	OutputValidationStrict = "strict"
	OutputValidationSample = "sample"
	OutputValidationOff    = "off"
)

func ValidOutputValidationPolicies() []string {
	return []string{OutputValidationStrict, OutputValidationSample, OutputValidationOff}
}

func ValidOutputValidationPolicy(v string) bool {
	return containsString(ValidOutputValidationPolicies(), v)
}

// Yield protocol/chain single source, scoped to the IMPLEMENTED values only. The
// yield subsystem (internal/wallet/yield.go) hardcodes Aave V3 IPool selectors on
// the Base chain; "compound"/"ethereum"/"polygon" had no implementation and were
// previously offered as non-functional config (Rule 16: do not offer config that
// does nothing). The accessors below are the single source for both the UI schema
// (configstate knownEnums) and the config validator; the unimplemented
// protocols/chains are roadmapped (docs/architext/data/roadmap.json
// yield-multi-protocol-chain-support), to be added here when implemented.
const (
	YieldProtocolAave = "aave"
	YieldChainBase    = "base"
)

func ValidYieldProtocols() []string { return []string{YieldProtocolAave} }

func ValidYieldProtocol(v string) bool { return containsString(ValidYieldProtocols(), v) }

func ValidYieldChains() []string { return []string{YieldChainBase} }

func ValidYieldChain(v string) bool { return containsString(ValidYieldChains(), v) }
