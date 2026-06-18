package configstate

import (
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// config_enum_registry.go is the single assembly point that ties each config enum
// field to its canonical value set AND its runtime validator. configstate is the
// right home: it already owns the UI/API schema (knownEnums + objectFieldSchemas)
// and is the only config-facing package that may import BOTH core (which owns the
// config validators) and llm (which owns the model-policy runtime enums). core
// must not import llm, so the registry cannot live there.
//
// The coherency test (config_enum_coherency_test.go) asserts, for every enum the
// UI offers, that THREE things agree: the UI set (knownEnums / objectFieldSchemas),
// the registry's canonical set, and the validator's accepted set. That makes the
// dual-schema class of bug (the UI offering a value the validator rejects, or
// omitting one it accepts) impossible to ship: adding a new config enum without
// wiring all three breaks the build.

// configEnumEntry binds a dotted config path to its canonical settable values and
// the predicate that the config validator uses to accept/reject a value.
type configEnumEntry struct {
	// canonical is the single-source ordered set for the field (a core/llm Valid*
	// accessor result). The UI set must equal this exactly.
	canonical []string
	// accepts reports whether the config validator would accept v. The test
	// asserts accepts(x) is true for every x in canonical and false for a value
	// known to be outside it, so a validator that silently accepts extras (or
	// rejects a canonical value) fails the build.
	accepts func(string) bool
}

// configEnumRegistry maps every VALIDATED config enum field to its canonical set
// and validator. Keys are dotted paths matching knownEnums / objectFieldSchemas.
// Every entry's canonical slice is a single-source accessor; every accepts func is
// the same predicate the runtime validator consults (config_validation.go for core
// fields, the runtime honor/produce contract for the llm model-policy fields).
var configEnumRegistry = map[string]configEnumEntry{
	"agent.composition_policy": {
		canonical: core.ValidCompositionPolicies(),
		accepts:   core.ValidCompositionPolicy,
	},
	"agent.skill_creation_rigor": {
		canonical: core.ValidSkillCreationRigors(),
		accepts:   core.ValidSkillCreationRigor,
	},
	"agent.output_validation_policy": {
		canonical: core.ValidOutputValidationPolicies(),
		accepts:   core.ValidOutputValidationPolicy,
	},
	"agency.agency_level": {
		canonical: core.ValidAgencyLevels(),
		accepts:   core.ValidAgencyLevel,
	},
	"agency.autonomy_level": {
		canonical: core.ValidAutonomyLevels(),
		accepts:   core.ValidAutonomyLevel,
	},
	"agency.notification_policy": {
		canonical: core.ValidAgencyNotificationPolicies(),
		accepts:   core.ValidAgencyNotificationPolicy,
	},
	"models.routing.mode": {
		canonical: core.ValidRoutingModes(),
		accepts:   core.ValidRoutingMode,
	},
	"session.scope_mode": {
		canonical: core.ValidSessionScopeModes(),
		accepts:   core.ValidSessionScopeMode,
	},
	"yield.protocol": {
		canonical: core.ValidYieldProtocols(),
		accepts:   core.ValidYieldProtocol,
	},
	"yield.chain": {
		canonical: core.ValidYieldChains(),
		accepts:   core.ValidYieldChain,
	},
	"context_budget.channel_minimum": {
		canonical: core.ValidChannelMinimums(),
		accepts:   core.ValidChannelMinimum,
	},
	"security.threat_caution_ceiling": {
		canonical: core.ValidThreatCautionCeilings(),
		accepts:   core.IsSettableThreatCautionCeiling,
	},
	// canonical = the OFFERED (settable) set; accepts = the RECOGNIZED set (incl the
	// legacy "Creator" alias) so existing configs keep validating. The generic
	// coherency test requires accepts(every canonical) but not the reverse, so an
	// accepted-but-not-offered alias is correct here.
	"security.allowlist_authority": {
		canonical: core.SettableAuthorityNames(),
		accepts:   core.IsValidAuthorityName,
	},
	"security.trusted_authority": {
		canonical: core.SettableAuthorityNames(),
		accepts:   core.IsValidAuthorityName,
	},
	"security.api_authority": {
		canonical: core.SettableAuthorityNames(),
		accepts:   core.IsValidAuthorityName,
	},
	// models.policy.* are object-field enums (objectFieldSchemas), single-sourced
	// to the llm runtime contract: the codes the router honors and the sources the
	// runtime produces. accepts == membership in that single-source set.
	"models.policy.state": {
		canonical: llm.ValidModelStates(),
		accepts:   llm.IsValidModelState,
	},
	"models.policy.primary_reason_code": {
		canonical: llm.ValidModelPolicyReasonCodes(),
		accepts:   llm.IsValidModelPolicyReasonCode,
	},
	"models.policy.reason_codes": {
		canonical: llm.ValidModelPolicyReasonCodes(),
		accepts:   llm.IsValidModelPolicyReasonCode,
	},
	"models.policy.source": {
		canonical: llm.ValidModelPolicySources(),
		accepts:   llm.IsValidModelPolicySource,
	},
}

// enumCoherencyExemptions lists knownEnums fields intentionally NOT in the
// registry, each with a justification (Rule 16: every deferral is justified). The
// coherency test ignores these but FAILS if a NEW knownEnums field appears that is
// neither registered nor exempt — so the forcing function still catches unwired
// enums; only these explicitly-reasoned fields are allowed to lack a registry
// validator.
var enumCoherencyExemptions = map[string]string{
	// log_level is display-only: core.ParseLogLevel maps any value and DEFAULTS
	// unknowns to info (zerolog), so there is no rejecting Config validator to
	// register against. Tolerant-by-design, not a divergence.
	"agent.log_level": "tolerant-by-design: ParseLogLevel defaults unknown levels to info; no rejecting validator",
}
