package llm

import "strings"

const (
	ModelStateEnabled       = "enabled"
	ModelStateNiche         = "niche"
	ModelStateDisabled      = "disabled"
	ModelStateBenchmarkOnly = "benchmark_only"
)

// ValidModelStates is the authoritative ordered set of model lifecycle states for
// routing decisions. It is the single source for the UI/API schema (configstate
// objectFieldSchemas models.policy state) and is mirrored by a SQL CHECK on
// model_policies.state (internal/db schema_ddl.go), guarded by a configstate
// DB-CHECK coherency test. normalizeModelState additionally COERCES unknowns to
// enabled at runtime; this exact set is what the UI may offer.
func ValidModelStates() []string {
	return []string{ModelStateEnabled, ModelStateNiche, ModelStateDisabled, ModelStateBenchmarkOnly}
}

// IsValidModelState reports exact membership in the settable state set, the
// predicate the configstate registry/coherency test uses.
func IsValidModelState(v string) bool { return containsModelPolicyValue(ValidModelStates(), v) }

// Model-policy reason codes (C2 single source). These are the codes the ROUTER
// actually honors: each one changes a routing fitness modifier (profile_select.go
// routingFitnessModifier, router_config.go, service_complete.go). Reason codes are
// authored in config/operator policy (config_models.go ReasonCodes), never
// produced by code, so "honored" is the contract: a code outside this set is
// dead weight (it would validate but steer nothing). This set is the single
// source for the UI/API schema (configstate knownEnums models.policy
// primary_reason_code + reason_codes) so the UI can never offer a code the router
// ignores. It replaces the old configstate hand-typed set, which diverged
// (offered benchmark_failure/operator_policy/tool_use_regression/user_preference,
// none honored, and omitted under_scrutiny/latency_heavy/hardware_mismatch, which
// the router DOES honor).
const (
	ReasonCodeUnderScrutiny       = "under_scrutiny"
	ReasonCodeLatencyHeavy        = "latency_heavy"
	ReasonCodeLatencyNonviable    = "latency_nonviable"
	ReasonCodeProviderInstability = "provider_instability"
	ReasonCodeHardwareMismatch    = "hardware_mismatch"
)

// ValidModelPolicyReasonCodes is the authoritative ordered set of router-honored
// reason codes (see const block above).
func ValidModelPolicyReasonCodes() []string {
	return []string{
		ReasonCodeUnderScrutiny,
		ReasonCodeLatencyHeavy,
		ReasonCodeLatencyNonviable,
		ReasonCodeProviderInstability,
		ReasonCodeHardwareMismatch,
	}
}

// Model-policy source values (C3 single source). These are the sources the
// runtime actually WRITES onto a policy/decision: configured_policy (from
// roboticus.toml policy map), persisted_policy (from the DB policy repo via
// MergeModelPolicies), and default (synthesized for a model with no policy in
// EffectiveModelPolicy). This set is the single source for the UI/API schema
// (configstate knownEnums models.policy source). It replaces the old configstate
// hand-typed set, which diverged (offered benchmark/operator_policy/provider_pack/
// runtime_repair, with provider_pack having no producer, and omitted the
// persisted_policy/default the runtime actually emits).
const (
	ModelPolicySourceConfigured = "configured_policy"
	ModelPolicySourcePersisted  = "persisted_policy"
	ModelPolicySourceDefault    = "default"
)

// ValidModelPolicySources is the authoritative ordered set of runtime-produced
// policy source values (see const block above).
func ValidModelPolicySources() []string {
	return []string{ModelPolicySourceConfigured, ModelPolicySourcePersisted, ModelPolicySourceDefault}
}

// IsValidModelPolicyReasonCode / IsValidModelPolicySource are the exported
// membership predicates over the single-source sets above, consumed by the
// configstate config-enum registry/coherency test. They are exact-match: reason
// codes and sources are canonical snake_case tokens compared verbatim by the
// runtime (modelHasReasonCode lowercases, but the canonical tokens are already
// lowercase, so exact match is the registry contract).
func IsValidModelPolicyReasonCode(v string) bool {
	return containsModelPolicyValue(ValidModelPolicyReasonCodes(), v)
}

func IsValidModelPolicySource(v string) bool {
	return containsModelPolicyValue(ValidModelPolicySources(), v)
}

func containsModelPolicyValue(values []string, needle string) bool {
	for _, v := range values {
		if v == needle {
			return true
		}
	}
	return false
}

type ModelPolicy struct {
	State             string   `json:"state"`
	PrimaryReasonCode string   `json:"primary_reason_code,omitempty"`
	ReasonCodes       []string `json:"reason_codes,omitempty"`
	HumanReason       string   `json:"human_reason,omitempty"`
	EvidenceRefs      []string `json:"evidence_refs,omitempty"`
	Source            string   `json:"source,omitempty"`
	// Tier is the operator-declared routing tier, empty when undeclared. See core.ModelPolicyConfig.
	Tier string `json:"tier,omitempty"`
}

type ModelPolicyDecision struct {
	Model             string   `json:"model"`
	State             string   `json:"state"`
	LiveRoutable      bool     `json:"live_routable"`
	BenchmarkEligible bool     `json:"benchmark_eligible"`
	PrimaryReasonCode string   `json:"primary_reason_code,omitempty"`
	ReasonCodes       []string `json:"reason_codes,omitempty"`
	HumanReason       string   `json:"human_reason,omitempty"`
	EvidenceRefs      []string `json:"evidence_refs,omitempty"`
	Source            string   `json:"source"`
}

func normalizeModelState(state string) string {
	switch strings.TrimSpace(strings.ToLower(state)) {
	case ModelStateNiche:
		return ModelStateNiche
	case ModelStateDisabled:
		return ModelStateDisabled
	case ModelStateBenchmarkOnly:
		return ModelStateBenchmarkOnly
	default:
		return ModelStateEnabled
	}
}

func liveRoutingAllowedForState(state string) bool {
	switch normalizeModelState(state) {
	case ModelStateDisabled, ModelStateBenchmarkOnly:
		return false
	default:
		return true
	}
}

func lookupModelPolicy(policies map[string]ModelPolicy, model string) (ModelPolicy, bool) {
	if len(policies) == 0 {
		return ModelPolicy{}, false
	}
	normalized := normalizeEligibilityModelSpec(model)
	keys := []string{
		strings.TrimSpace(model),
		strings.ToLower(strings.TrimSpace(model)),
		normalized,
		strings.ToLower(normalized),
	}
	for _, key := range keys {
		if policy, ok := policies[key]; ok {
			policy.State = normalizeModelState(policy.State)
			return policy, true
		}
	}
	return ModelPolicy{}, false
}

func effectiveModelPolicy(model string, policies map[string]ModelPolicy) ModelPolicy {
	if policy, ok := lookupModelPolicy(policies, model); ok {
		return policy
	}
	return ModelPolicy{State: ModelStateEnabled}
}

func MergeModelPolicies(base, overrides map[string]ModelPolicy) map[string]ModelPolicy {
	out := make(map[string]ModelPolicy, len(base)+len(overrides))
	for model, policy := range base {
		cloned := policy
		cloned.State = normalizeModelState(cloned.State)
		if strings.TrimSpace(cloned.Source) == "" {
			cloned.Source = ModelPolicySourceConfigured
		}
		out[model] = cloned
	}
	for model, policy := range overrides {
		cloned := policy
		cloned.State = normalizeModelState(cloned.State)
		if strings.TrimSpace(cloned.Source) == "" {
			cloned.Source = ModelPolicySourcePersisted
		}
		out[model] = cloned
	}
	return out
}

func EffectiveModelPolicy(specs []string, policies map[string]ModelPolicy) []ModelPolicyDecision {
	decisions := make([]ModelPolicyDecision, 0, len(specs))
	for _, spec := range specs {
		model := normalizeEligibilityModelSpec(spec)
		policy, ok := lookupModelPolicy(policies, spec)
		source := ModelPolicySourceDefault
		if ok {
			source = strings.TrimSpace(policy.Source)
			if source == "" {
				source = ModelPolicySourceConfigured
			}
		} else {
			policy = ModelPolicy{State: ModelStateEnabled}
		}
		decisions = append(decisions, ModelPolicyDecision{
			Model:             model,
			State:             normalizeModelState(policy.State),
			LiveRoutable:      liveRoutingAllowedForState(policy.State),
			BenchmarkEligible: true,
			PrimaryReasonCode: policy.PrimaryReasonCode,
			ReasonCodes:       append([]string(nil), policy.ReasonCodes...),
			HumanReason:       policy.HumanReason,
			EvidenceRefs:      append([]string(nil), policy.EvidenceRefs...),
			Source:            source,
		})
	}
	return decisions
}
