package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// agentProtectedConfigSections are top-level config sections the agent may NEVER mutate,
// even at the operator's request through this tool: fund-moving (wallet, plus the
// treasury spend caps and the yield/revenue/self_funding fund-destination addresses),
// infrastructure
// / transport secrets (server, a2a), the authority/trust model (security), and the
// tool-gating allow/deny lists (approvals — a self-unblock vector). These stay
// operator-CLI-only by design, the same absence-of-capability guarantee that keeps
// fund-moving and secret-writing tools out of the agent surface entirely. The core
// write path ALSO refuses agency/authority mutations (AllowAuthorityMutation=false); this
// is the belt to that suspenders, refusing whole sections before the write is attempted.
var agentProtectedConfigSections = map[string]bool{
	// --- fund / secret / authority (the original threat model) ---
	"wallet":       true,
	"treasury":     true, // autonomous-spend caps (daily/per-payment/transfer limits) — enforced in internal/wallet/treasury.go
	"yield":        true, // pool_address is a live fund-destination the wallet supplies USDC to (internal/wallet/yield.go)
	"revenue":      true, // destination_wallet — fund-destination class (defense-in-depth; unwired this cycle)
	"self_funding": true, // destination_wallet — fund-destination class (defense-in-depth; unwired this cycle)
	"server":       true,
	"a2a":          true,
	"security":     true,
	"approvals":    true,

	// --- CONTAINMENT, CAPABILITY and AUDIT-EVIDENCE boundaries ---
	//
	// Added v1.7.0 after an ABORT premortem found the dealbreaker: this map was authored
	// against a FUND-SAFETY threat model, so a section that contains no money but does
	// contain the agent's own restraints fell outside it. `browser` was unprotected, and
	// browser.mode is what internal/browser/browser_mode.go calls a "CODE-ENFORCED safety
	// boundary ... so a prompt-injection or a model slip cannot perform an irreversible
	// real-world action" -- named there as the fix for the v1.6.0 premortem's convergent
	// dealbreaker. The release shipped that fix in a form the contained actor could switch
	// off, with one call, needing no injection leg: the shadow-mode refusal message hands
	// the model the escape verbatim.
	//
	// The test is not "does this section move money". It is: does it define what the agent
	// may DO, or what record survives of what it did. A contained actor must not hold the
	// pen on its own containment, nor on the evidence.
	"browser":   true, // actuation containment (mode), read-first contract, receipt retention
	"camera":    true, // physical-world capture capability
	"listen":    true, // ambient microphone capability
	"sandbox":   true, // execution containment
	"workspace": true, // filesystem path confinement
	"plugins":   true, // code-execution surface
	// skills holds the VALUES the script/plugin containment is actually built from, even though
	// the sections NAMED after that boundary are the ones above. skills.sandbox_env feeds
	// core.buildScriptEnvironment, where !sandbox returns os.Environ() VERBATIM to the script
	// child instead of the PATH/HOME/LANG/TERM allowlist -- so one set_config call hands a
	// model-authored script every provider API key the daemon holds. skills.workspace_dir
	// replaces the script sandbox's writable root (core/config_sandbox.go), and
	// skills.allowed_interpreters + script_max_memory_bytes are the rest of the same policy
	// (pluginstate/registry.go reads them for plugin scripts). Protecting `sandbox`/`plugins` by
	// NAME while leaving their values one section over is the same drift this map was amended to
	// close for `browser`; the classification test below now makes the omission impossible rather
	// than merely fixed.
	"skills":    true,
	"mcp":       true, // external tool surface
	"devices":   true, // pairing, i.e. which principals are trusted
	"update":    true, // self-update is code replacement
	"retention": true, // the audit-evidence window
}

// agentMapTypedSections are top-level config sections backed by a Go map (not a struct).
// The core write path deliberately REPLACES such a map when a patch names it (so a
// full-object caller like the dashboard can delete entries) — but this tool sends only the
// single dotted leaf, which would wipe every sibling entry AND the target entry's other
// fields (e.g. setting providers.deepseek.tier would delete every other provider and blank
// deepseek's api_key_ref). Rather than silently destroy config, refuse a dotted key into a
// map-typed section and point the operator at the full-object CLI/dashboard editor. (Fail
// loud; a partial-map merge could be added later if per-entry agent editing is wanted.)
var agentMapTypedSections = map[string]bool{
	"providers": true,
}

// agentRefusedConfigKeys are individual fail-OPEN security toggles the agent may not flip
// through this tool: setting them true is an active security downgrade, not a normal
// setting. channels.whatsapp.allow_unsigned_webhooks disables inbound WhatsApp webhook
// signature verification, letting anyone who reaches the endpoint inject messages. Such
// toggles stay operator-CLI-only (a deliberate operator act), like the authority/unsafe
// gates. Full dotted paths; extend as new fail-open toggles are added.
var agentRefusedConfigKeys = map[string]bool{
	"channels.whatsapp.allow_unsigned_webhooks": true,
}

// ConfigSetTool lets the agent update a SAFE operational config value at the operator's
// request — the agent-side analog of `roboticus config set`, minus the danger surface.
// It routes through the same validated core write path (load -> type-enforce -> validate
// -> audit) with AllowAuthorityMutation and ConfirmUnsafe hardwired false, so authority/
// agency changes and unsafe filesystem changes are refused, and it additionally refuses
// the fund/secret/authority sections outright. RiskDangerous, so the policy engine gates
// invocation to >= SelfGenerated authority.
type ConfigSetTool struct {
	store *db.Store
}

// NewConfigSetTool builds the tool. The store receives the config-patch audit record.
func NewConfigSetTool(store *db.Store) *ConfigSetTool { return &ConfigSetTool{store: store} }

func (t *ConfigSetTool) Name() string { return "set_config" }

func (t *ConfigSetTool) Description() string {
	return "Update a SAFE operational configuration value at the operator's request (the agent-side " +
		"equivalent of `roboticus config set`). Pass key (a dotted path, e.g. " +
		"\"context_budget.slow_route_budget\") and value. The change is validated before it is written and " +
		"an audit record is kept; some keys take effect only after a restart (say so). Refused (operator must " +
		"use the CLI): the fund-config sections wallet, treasury, yield, revenue, self_funding; the " +
		"infrastructure/secret sections server, a2a, security, approvals; any authority/agency or " +
		"unsafe-filesystem change; keyed/map sections like providers (they would drop siblings). An unknown " +
		"section reports 'no change' (nothing is written). Only call this when the operator asks to change a " +
		"setting; report the refusal or no-change reason if it is blocked."
}

func (t *ConfigSetTool) Risk() RiskLevel { return RiskDangerous }

func (t *ConfigSetTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"key": {
				"type": "string",
				"description": "Dotted config path to set, e.g. \"context_budget.slow_route_budget\" or \"tool_search.top_k\"."
			},
			"value": {
				"type": "string",
				"description": "The value to set. Numbers and true/false are coerced to their config types; everything else is a string."
			}
		},
		"required": ["key", "value"]
	}`)
}

func (t *ConfigSetTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	args := struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}{}
	if params != "" {
		if err := json.Unmarshal([]byte(params), &args); err != nil {
			return nil, fmt.Errorf("invalid parameters: %w", err)
		}
	}
	key := strings.TrimSpace(args.Key)
	if key == "" {
		return &Result{Output: "Provide a config key (dotted path) and value.", Source: "builtin"}, nil
	}
	parts := strings.Split(key, ".")
	section := parts[0]
	if agentProtectedConfigSections[section] {
		return &Result{Output: fmt.Sprintf(
			"Refused: the %q section stays operator-CLI-only (fund, secret, authority, or a containment/capability boundary). Ask the operator to run `roboticus config set %s %s`.",
			section, key, args.Value), Source: "builtin"}, nil
	}
	if agentMapTypedSections[section] {
		return &Result{Output: fmt.Sprintf(
			"Refused: %q is a keyed section (e.g. per-provider entries); setting a single field through this tool would replace the whole section and drop the others. Ask the operator to edit it via `roboticus config` or the dashboard, which send the full object.",
			section), Source: "builtin"}, nil
	}
	if agentRefusedConfigKeys[key] {
		return &Result{Output: fmt.Sprintf(
			"Refused: %q is a fail-open security toggle (an active downgrade, not a normal setting); it stays operator-CLI-only.", key), Source: "builtin"}, nil
	}

	// Reject an unknown top-level section rather than report a misleading success:
	// a section that is not a real config tag (e.g. a case/whitespace/homoglyph variant
	// of a real one) becomes an inert phantom key the typed unmarshal silently discards,
	// so the write "succeeds" while changing nothing — a fund-adjacent fail-loud gap
	// (an agent could believe it lowered a treasury cap it never touched). Fail loud.
	if !core.IsKnownConfigSection(section) {
		return &Result{Output: fmt.Sprintf(
			"No change: %q is not a known config section, so nothing was written. Check the key's top-level section name.", section), Source: "builtin"}, nil
	}

	// Build the nested patch {section: {sub: {... : value}}} from the dotted key so
	// json-merge preserves the section's other fields (partial struct patch).
	patch := map[string]any{section: buildNested(parts[1:], coerceConfigValue(args.Value))}

	// Both gates hardwired false: the agent can never authorize an authority/agency
	// mutation or an unsafe filesystem change — those are refused here and reported.
	if _, err := core.ApplyConfigPatchWithOptions(ctx, t.store, patch, core.ConfigPatchOptions{}); err != nil {
		var authErr *core.AuthorityConfigChangeError
		var unsafeErr *core.UnsafeConfigChangeError
		var valErr *core.ConfigValidationError
		switch {
		case errors.As(err, &authErr):
			return &Result{Output: "Refused: that changes the authority/agency model, which stays operator-CLI-only (`roboticus config set ... --confirm-authority`).", Source: "builtin"}, nil
		case errors.As(err, &unsafeErr):
			return &Result{Output: "Refused: that is an unsafe filesystem change; the operator must apply it via the CLI.", Source: "builtin"}, nil
		case errors.As(err, &valErr):
			return &Result{Output: "Rejected (config left unchanged): " + valErr.Message, Source: "builtin"}, nil
		default:
			return nil, fmt.Errorf("set config %s: %w", key, err)
		}
	}
	return &Result{Output: fmt.Sprintf("Set %s = %s (validated; audit recorded). Some keys take effect after roboticus restarts.", key, args.Value), Source: "builtin"}, nil
}

// buildNested wraps value in nested maps for each remaining path segment, so a dotted
// key becomes a partial-object patch. An empty path returns the value itself.
func buildNested(rest []string, value any) any {
	if len(rest) == 0 {
		return value
	}
	return map[string]any{rest[0]: buildNested(rest[1:], value)}
}

// coerceConfigValue maps a string to its natural config scalar type (int, then bool, then
// float, else the raw string), matching the CLI's autoType so "12288" sets an int field.
func coerceConfigValue(s string) any {
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	if b, err := strconv.ParseBool(s); err == nil {
		return b
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return s
}
