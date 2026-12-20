package configstate

import (
	"reflect"
	"strings"

	"kopos/internal/core"
	"kopos/internal/llm"
)

// SchemaField describes a single config field for the settings UI.
type SchemaField struct {
	Name        string                 `json:"name"`
	Type        string                 `json:"type"`
	Default     any                    `json:"default"`
	Current     any                    `json:"current"`
	Section     string                 `json:"section"`
	Description string                 `json:"description,omitempty"`
	Enum        []string               `json:"enum,omitempty"`
	ItemEnum    []string               `json:"item_enum,omitempty"`
	Properties  map[string]SchemaField `json:"properties,omitempty"`
	Immutable   bool                   `json:"immutable,omitempty"`
	Critical    bool                   `json:"critical,omitempty"`
	Essential   bool                   `json:"essential,omitempty"`
}

// essentialFields are the settings an operator sets up or changes in normal use. The
// settings UI shows them in each section; every other field (tuning knobs, budgets, row
// limits, worker parameters) sits in the section's Advanced expander. A critical field is
// always shown, so it is not repeated here. Keep this list short: it is the approachable
// face of each section, not a ranking of importance.
var essentialFields = map[string]bool{
	"agent.name":                             true,
	"agent.workspace":                        true,
	"agent.delegation_enabled":               true,
	"models.primary":                         true,
	"models.fallbacks":                       true,
	"models.routing.mode":                    true,
	"models.stream_by_default":               true,
	"server.port":                            true,
	"server.bind":                            true,
	"server.api_key":                         true,
	"security.trusted_sender_ids":            true,
	"security.operator_sender_ids":           true,
	"security.filesystem.workspace_only":     true,
	"security.filesystem.tool_allowed_paths": true,
	"session.scope_mode":                     true,
	"session.ttl_seconds":                    true,
	"cache.prompt_compression":               true,
	"treasury.daily_cap":                     true,
	"treasury.per_payment_cap":               true,
	"treasury.daily_inference_budget":        true,
}

// criticalFields marks config fields whose correct value is foundational to the
// framework, so the settings UI can elevate them above ordinary knobs. The
// embedding selection determines whether behavioral correction runs at semantic
// strength or silently degrades to the n-gram floor.
var criticalFields = map[string]bool{
	"memory.embedding_provider": true,
	"memory.embedding_model":    true,
}

// essentialProviderKeys are the provider settings (core.ProviderConfig JSON keys) that a
// provider card shows; the card puts every other key (paths, headers, wire format,
// behavior flags) in its Advanced expander. Providers are a map, not schema fields, so
// they have this list instead of entries in essentialFields.
var essentialProviderKeys = []string{"url", "is_local"}

// immutableSections lists top-level config sections that require a restart.
var immutableSections = map[string]bool{
	"server":   true,
	"a2a":      true,
	"wallet":   true,
	"database": true,
}

// knownEnums maps dotted field paths to valid enum values.
// knownEnums maps dotted field paths to valid enum values. Every entry MUST come
// from a single-source core/llm accessor that the field's validator also consults
// (registered in configEnumRegistry); the configstate coherency test asserts the
// UI set, the registry, and the validator agree for every field, so a UI enum can
// never offer a value the validator rejects (or omit one it accepts). log_level is
// the lone non-validated display-only enum (no Config-level validator).
var knownEnums = map[string][]string{
	"agent.log_level":                {"trace", "debug", "info", "warn", "error"},
	"agent.composition_policy":       core.ValidCompositionPolicies(),
	"agent.skill_creation_rigor":     core.ValidSkillCreationRigors(),
	"agent.output_validation_policy": core.ValidOutputValidationPolicies(),
	"agency.agency_level":            core.ValidAgencyLevels(),
	"agency.autonomy_level":          core.ValidAutonomyLevels(),
	"agency.notification_policy":     core.ValidAgencyNotificationPolicies(),
	"models.routing.mode":            core.ValidRoutingModes(),
	"session.scope_mode":             core.ValidSessionScopeModes(),
	// Settable threat_caution_ceiling values come from core's single source so
	// the UI can never offer a value core's validator rejects (the dual-schema
	// brick this replaced: the UI used to offer low/medium/high/critical while
	// core accepted authority names). Coherency enforced by a configstate test.
	"security.threat_caution_ceiling": core.ValidThreatCautionCeilings(),
	// OFFERED authority names come from core's single source for the SETTABLE set
	// (SettableAuthorityNames(): the recognized names minus legacy aliases) so the
	// UI/API schema never offers a retired alias. The validator still ACCEPTS the
	// alias (IsValidAuthorityName) for back-compat, so existing configs keep loading;
	// the dashboard authority dropdowns are pinned to this same source. This replaces
	// the old hand-typed {None, Peer, Operator, Creator} set (phantom "None", missing
	// External/SelfGenerated) and stops offering "Creator" post-rename. Coherency
	// enforced by configstate + api tests.
	"security.allowlist_authority":   core.SettableAuthorityNames(),
	"security.trusted_authority":     core.SettableAuthorityNames(),
	"security.api_authority":         core.SettableAuthorityNames(),
	"context_budget.channel_minimum": core.ValidChannelMinimums(),
}

// modelPolicyReasonCodes / modelPolicySources come from the llm runtime single
// source (model_policy.go): the reason codes the router actually honors and the
// policy sources the runtime actually writes. Referencing them here (rather than
// re-typing literals) is what made C2/C3 shippable-divergence impossible; the
// objectFieldSchemas coherency test asserts these still equal the llm sets.
var modelPolicyReasonCodes = llm.ValidModelPolicyReasonCodes()

var modelPolicySources = llm.ValidModelPolicySources()

var objectFieldSchemas = map[string]map[string]SchemaField{
	"models.policy": {
		"state": {
			Name:        "state",
			Type:        "string",
			Description: "Lifecycle state for this model in routing decisions.",
			Enum:        llm.ValidModelStates(),
		},
		"primary_reason_code": {
			Name:        "primary_reason_code",
			Type:        "string",
			Description: "Primary machine-readable reason explaining the model policy.",
			Enum:        modelPolicyReasonCodes,
		},
		"reason_codes": {
			Name:        "reason_codes",
			Type:        "array",
			Description: "Additional machine-readable reasons supporting the policy.",
			ItemEnum:    modelPolicyReasonCodes,
		},
		"human_reason": {
			Name:        "human_reason",
			Type:        "string",
			Description: "Operator-facing explanation for the policy decision.",
		},
		"evidence_refs": {
			Name:        "evidence_refs",
			Type:        "array",
			Description: "Trace, benchmark, incident, or release evidence supporting this policy.",
		},
		"source": {
			Name:        "source",
			Type:        "string",
			Description: "Authority that produced this policy entry.",
			Enum:        modelPolicySources,
		},
	},
	"models.role_eligibility": {
		"orchestrator": {
			Name:        "orchestrator",
			Type:        "boolean",
			Description: "Whether this model may serve operator-facing orchestration turns.",
		},
		"subagent": {
			Name:        "subagent",
			Type:        "boolean",
			Description: "Whether this model may serve bounded subagent execution turns.",
		},
		"reason": {
			Name:        "reason",
			Type:        "string",
			Description: "Operator-facing explanation for the role eligibility rule.",
		},
	},
}

// fieldDescriptions maps dotted field paths to human-readable descriptions.
// Falls back to the fieldTooltips map in the dashboard for anything not covered here.
var fieldDescriptions = map[string]string{
	"agent.name":                     "The agent's display name.",
	"agent.id":                       "Unique identifier for this agent instance.",
	"agent.workspace":                "Root directory for agent file operations.",
	"agent.log_level":                "Logging verbosity: trace, debug, info, warn, error.",
	"agent.autonomy_max_react_turns": "Max consecutive ReAct turns the agent can take autonomously.",
	"agent.autonomy_max_turn_duration_seconds":    "Max seconds per autonomous turn before timeout.",
	"agent.delegation_enabled":                    "Allow this agent to delegate sub-tasks to specialists.",
	"agent.delegation_min_complexity":             "Minimum task complexity score (0-1) for delegation.",
	"agent.delegation_min_utility_margin":         "Minimum expected utility gain to justify delegation.",
	"agent.specialist_creation_requires_approval": "Require human approval before spawning a specialist.",
	"agent.composition_policy":                    "Multi-agent orchestration: propose, sequential, parallel, adaptive.",
	"agent.skill_creation_rigor":                  "Rigor for auto-generated skills: generate, validate, full.",
	"agent.output_validation_policy":              "Output quality checking: strict, sample, or off.",
	"agent.output_validation_sample_rate":         "Fraction of outputs to validate when policy is sample.",
	"agent.max_output_retries":                    "Maximum retries when output validation fails.",
	"agent.retirement_success_threshold":          "Success rate below which a specialist is retired.",
	"agent.retirement_min_delegations":            "Minimum delegations before retirement evaluation applies.",
	"agency.enabled":                              "Enable runtime-owned proactive work discovery.",
	"agency.agency_level":                         "How broadly the runtime searches for useful work.",
	"agency.autonomy_level":                       "How much confirmation the runtime requires before executing approved work.",
	"agency.cadence_minutes":                      "Minutes between scheduled agency evaluations.",
	"agency.max_concurrent_tasks":                 "Maximum concurrent autonomous tasks.",
	"agency.cloud_token_daily_limit":              "Daily cloud-token ceiling for agency-initiated work. 0 blocks unattended cloud inference.",
	"agency.cloud_cost_daily_limit":               "Per-window paid-cloud USD ceiling for agency-initiated work. 0 sets no separate USD ceiling.",
	"agency.cloud_budget_window_hours":            "Rolling window in hours for agency paid-cloud token and cost caps. 0 defaults to 24.",
	"agency.allowed_scopes":                       "Runtime state scopes the agency service may inspect.",
	"agency.allowed_action_classes":               "Action classes the agency policy may consider.",
	"agency.quiet_hours_start":                    "Optional local quiet-hours start time in HH:MM.",
	"agency.quiet_hours_end":                      "Optional local quiet-hours end time in HH:MM.",
	"agency.earned_autonomy.enabled":              "Let the agent ask to act alone in an action class you often confirm.",
	"agency.earned_autonomy.min_decisions":        "Confirm or decline answers in one class before the agent may ask.",
	"agency.earned_autonomy.min_acceptance_rate":  "Share of those answers that must be confirmations (0-1).",
	"agency.earned_autonomy.window_days":          "Days the answers count, and days a refused request blocks a new one.",
	"agency.outreach.enabled":                     "Let the agent message the operator unasked with ideas it generated.",
	"agency.outreach.max_per_day":                 "Most unasked messages in one local day.",
	"agency.outreach.min_interval_minutes":        "Shortest time between two unasked messages.",
	"agency.outreach.platforms":                   "Channels for unasked messages; empty means every operator channel.",
	"agency.notification_policy":                  "How agency outcomes are reported to the operator.",
	"server.port":                                 "HTTP server port. Requires restart.",
	"server.bind":                                 "Network interface to bind. Requires restart.",
	"server.api_key":                              "API key for authenticating dashboard and API requests.",
	"server.log_dir":                              "Directory for server log files.",
	"server.cron_max_concurrency":                 "Max concurrent cron jobs.",
	"server.log_max_days":                         "Days to retain log files before rotation.",
	"models.primary":                              "Primary LLM model (e.g. openai/gpt-4o).",
	"models.policy":                               "Per-model lifecycle policy map controlling whether each model is enabled, niche-only, disabled, or benchmark-only, together with operator-visible reasons and evidence.",
	"models.role_eligibility":                     "Per-model role eligibility map controlling whether each model may be used by the orchestrator, subagents, or both.",
	"mechanic.quarantine_retention_days":          "Days to retain mechanic-quarantined rows before permanent purge eligibility.",
	"models.stream_by_default":                    "Stream LLM responses by default.",
	"models.routing.mode":                         "Routing strategy: primary, fallback, auto, metascore, etc.",
	"models.routing.confidence_threshold":         "Minimum confidence to accept a model's response.",
	"models.routing.local_first":                  "Prefer locally-hosted models when available.",
	"models.routing.cost_aware":                   "Factor inference cost into routing decisions.",
	"models.routing.per_provider_timeout_seconds": "Max seconds to wait for a single provider.",
	"models.routing.max_fallback_attempts":        "Max fallback models to try before giving up.",
	"memory.working_budget":                       "Percentage of memory budget for working memory.",
	"memory.episodic_budget":                      "Percentage for episodic (conversation) memory.",
	"memory.semantic_budget":                      "Percentage for semantic (knowledge) memory.",
	"memory.procedural_budget":                    "Percentage for procedural (skill) memory.",
	"memory.relationship_budget":                  "Percentage for relationship memory.",
	"memory.hybrid_weight_override":               "Manual override for hybrid search weight (0=adaptive, >0=fixed blend). Default: 0 (adaptive based on corpus size).",
	"memory.decay_half_life_days":                 "Half-life in days for memory recency decay.",
	"session.scope_mode":                          "Session scoping: agent, peer, or group.",
	"session.ttl_seconds":                         "Session time-to-live in seconds. 0 = no expiry.",
	"security.workspace_only":                     "Restrict all file operations to the workspace.",
	"security.filesystem.deny_on_empty_allowlist": "When true (default), deny all when allowlist is empty. When false, fail-open and requires explicit confirmation when saving.",
	"wallet.chain_id":                             "Blockchain chain ID. Requires restart.",
	"wallet.rpc_url":                              "RPC endpoint URL for blockchain. Requires restart.",
	"wallet.balance_poll_seconds":                 "Seconds between wallet balance checks.",
	"wallet.payment_confirmations":                "Blocks that must hold a service payment before it counts as paid.",
	"cache.enabled":                               "Enable semantic cache.",
	"cache.ttl_seconds":                           "Cache entry time-to-live in seconds.",
	"cache.similarity_threshold":                  "Minimum similarity for cache hits.",
	"cache.max_entries":                           "Max cached entries before eviction.",
	"treasury.daily_cap":                          "Max total spend per day.",
	"treasury.per_payment_cap":                    "Max amount for a single payment.",
	"treasury.daily_inference_budget":             "Max daily spend on LLM inference.",
}

// BuildSchema returns a JSON-schema-like projection derived from Config.
func BuildSchema(cfg *core.Config) map[string]any {
	if cfg == nil {
		defaults := core.DefaultConfig()
		cfg = &defaults
	}
	defaults := core.DefaultConfig()
	fields := walkStruct(reflect.ValueOf(defaults), reflect.ValueOf(*cfg), "", "")
	return map[string]any{
		"fields":                  fields,
		"essential_provider_keys": essentialProviderKeys,
	}
}

// walkStruct recursively walks a struct and produces SchemaField entries.
func walkStruct(defaultVal, currentVal reflect.Value, prefix, section string) []SchemaField {
	var fields []SchemaField

	defaultType := defaultVal.Type()
	for i := 0; i < defaultType.NumField(); i++ {
		field := defaultType.Field(i)
		if !field.IsExported() {
			continue
		}

		jsonTag := field.Tag.Get("json")
		if jsonTag == "" || jsonTag == "-" {
			continue
		}
		// Strip omitempty and other options.
		jsonName := strings.Split(jsonTag, ",")[0]
		if jsonName == "" {
			continue
		}

		dottedPath := jsonName
		if prefix != "" {
			dottedPath = prefix + "." + jsonName
		}

		fieldSection := section
		if fieldSection == "" {
			fieldSection = jsonName
		}

		defField := defaultVal.Field(i)
		curField := currentVal.Field(i)

		fieldType := field.Type
		// Dereference pointers.
		if fieldType.Kind() == reflect.Pointer {
			// For pointer fields, unwrap if non-nil, otherwise use zero value.
			if !defField.IsNil() {
				defField = defField.Elem()
			} else {
				defField = reflect.Zero(fieldType.Elem())
			}
			if !curField.IsNil() {
				curField = curField.Elem()
			} else {
				curField = reflect.Zero(fieldType.Elem())
			}
			fieldType = fieldType.Elem()
		}

		// Skip most maps (providers is a map — handled separately by existing UI).
		// models.policy and models.role_eligibility are intentionally surfaced
		// because routing lifecycle and role policy need to be operator-visible
		// and tuneable.
		if fieldType.Kind() == reflect.Map {
			if dottedPath == "models.policy" || dottedPath == "models.role_eligibility" {
				sf := SchemaField{
					Name:        dottedPath,
					Type:        "object",
					Default:     valueToInterface(defField),
					Current:     valueToInterface(curField),
					Section:     fieldSection,
					Description: fieldDescriptions[dottedPath],
					Properties:  objectFieldSchemas[dottedPath],
				}
				fields = append(fields, sf)
			}
			continue
		}

		// Recurse into structs.
		if fieldType.Kind() == reflect.Struct {
			nested := walkStruct(defField, curField, dottedPath, fieldSection)
			fields = append(fields, nested...)
			continue
		}

		// Handle slices of structs (like MCP servers, knowledge sources) — skip.
		if fieldType.Kind() == reflect.Slice && fieldType.Elem().Kind() == reflect.Struct {
			continue
		}

		sf := SchemaField{
			Name:    dottedPath,
			Type:    goTypeToSchemaType(fieldType),
			Default: valueToInterface(defField),
			Current: valueToInterface(curField),
			Section: fieldSection,
		}

		if desc, ok := fieldDescriptions[dottedPath]; ok {
			sf.Description = desc
		}
		if enums, ok := knownEnums[dottedPath]; ok {
			sf.Enum = enums
		}

		// Mark immutable if the top-level section requires restart.
		topSection := fieldSection
		if idx := strings.IndexByte(topSection, '.'); idx > 0 {
			topSection = topSection[:idx]
		}
		if immutableSections[topSection] {
			sf.Immutable = true
		}
		if criticalFields[dottedPath] {
			sf.Critical = true
		}
		if essentialFields[dottedPath] {
			sf.Essential = true
		}

		fields = append(fields, sf)
	}

	return fields
}

// goTypeToSchemaType maps Go reflect.Kind to a schema type string.
func goTypeToSchemaType(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "integer"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "float"
	case reflect.Slice:
		return "array"
	default:
		return "string"
	}
}

// valueToInterface converts a reflect.Value to a Go interface for JSON marshaling.
func valueToInterface(v reflect.Value) any {
	if !v.IsValid() {
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		return valueToInterface(v.Elem())
	case reflect.Slice:
		if v.IsNil() {
			return []any{}
		}
		result := make([]any, v.Len())
		for i := 0; i < v.Len(); i++ {
			result[i] = valueToInterface(v.Index(i))
		}
		return result
	case reflect.Map:
		if v.IsNil() {
			return map[string]any{}
		}
		result := make(map[string]any)
		for _, k := range v.MapKeys() {
			result[k.String()] = valueToInterface(v.MapIndex(k))
		}
		return result
	default:
		return v.Interface()
	}
}
