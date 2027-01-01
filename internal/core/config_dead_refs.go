package core

import (
	"fmt"
	"sort"
	"strings"
)

// config_dead_refs.go — REPORT-ONLY detection of model references that point at a
// provider the config can never resolve (follow-up 2, 2026-06-18).
//
// models.primary and models.fallbacks hold model SPECS. A spec is either:
//   - "provider/model": the segment before "/" must name a known provider
//     (a user [providers.<name>] entry OR a bundled provider). If it names NO
//     known provider at all, the ref is UNAMBIGUOUSLY dead — it can never route.
//   - "model" (no slash): a bare model resolved at runtime against whatever
//     provider serves it. This CANNOT be classified dead from config alone, so it
//     is never flagged here.
//
// CLASSIFICATION CHOICE (conservative, report-only): every dead ref is surfaced
// as a finding for the operator, NOT auto-removed. A "dead" ref can become live
// the moment the operator adds the missing provider/credential, so removing it
// would silently discard their intent. Even the unambiguous case (unknown
// provider name) is left as report-only here rather than offered as a
// confirm-removal: the operator decision was "propose-only stays" on the
// heartbeat, and a model spec is cheap to fix by hand once surfaced. We therefore
// do NOT fold dead refs into the auto-applied heal set (ProposedConfigRepairs)
// and do NOT auto-remove them. If a confirm-removal flow is wanted later it would
// reuse the surgical array editor, but it is intentionally out of scope now to
// avoid losing operator intent (justified deferral per Rule 16).
type DeadModelRef struct {
	// Field is the dotted location of the reference, e.g. "models.primary" or
	// "models.fallbacks[2]".
	Field string `json:"field"`
	// Reference is the full model spec as configured (e.g. "ghostprovider/x").
	Reference string `json:"reference"`
	// Provider is the unknown provider segment that does not resolve.
	Provider string `json:"provider"`
	// Reason explains, in operator terms, why the ref cannot resolve.
	Reason string `json:"reason"`
}

// DeadModelReferences inspects the config persisted at path and returns the
// model references (primary + fallbacks) whose provider segment names a provider
// absent from the known set. It is pure detection (no mutation) and report-only
// by contract — the caller surfaces these for operator review and never
// auto-removes them.
func DeadModelReferences(path string) ([]DeadModelRef, error) {
	cfg, ok, err := rawPersistedConfig(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return deadModelReferencesFor(cfg), nil
}

// deadModelReferencesFor computes dead-ref findings for an already-loaded (raw)
// Config. Split out so the apply/report paths and tests reuse one detector.
func deadModelReferencesFor(cfg Config) []DeadModelRef {
	known := knownProviderNames(cfg)

	var findings []DeadModelRef
	if f, dead := deadRef("models.primary", cfg.Models.Primary, known); dead {
		findings = append(findings, f)
	}
	for i, fb := range cfg.Models.Fallback {
		if f, dead := deadRef(fmt.Sprintf("models.fallbacks[%d]", i), fb, known); dead {
			findings = append(findings, f)
		}
	}
	return findings
}

// deadRef classifies a single model spec. It returns a finding only when the
// spec is "provider/model" AND provider is not in the known set. Bare specs (no
// slash) and empty specs are never dead from config alone.
func deadRef(field, spec string, known map[string]struct{}) (DeadModelRef, bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return DeadModelRef{}, false
	}
	i := strings.Index(spec, "/")
	if i < 0 {
		// Bare model: resolved at runtime, not classifiable as dead here.
		return DeadModelRef{}, false
	}
	provider := spec[:i]
	if _, ok := known[provider]; ok {
		return DeadModelRef{}, false
	}
	return DeadModelRef{
		Field:     field,
		Reference: spec,
		Provider:  provider,
		Reason:    fmt.Sprintf("provider %q is not configured and is not a known bundled provider", provider),
	}, true
}

// knownProviderNames returns the set of provider names the config can resolve: a
// configured user/pack [providers.<name>] entry OR a bundled provider. This is
// the same union the llm.Service builds its provider map from, so a name present
// here is one inference can actually route to.
func knownProviderNames(cfg Config) map[string]struct{} {
	known := make(map[string]struct{})
	for name := range cfg.Providers {
		known[name] = struct{}{}
	}
	for name := range parseBundledProviders() {
		known[name] = struct{}{}
	}
	// The bundled chat host is a DAEMON-SYNTHESIZED runtime route, not a
	// cfg.Providers entry and not in bundled_providers.toml. Setup writes the local
	// primary as "bundled-llama.cpp/<gguf>" and migrateLegacyBundledChatModelID
	// actively renames stale refs ONTO that same provider — so a config-only scan
	// that did not know it would mislabel the live local primary as a dead
	// reference (the false positive this guards against). When the local chat host
	// is enabled the daemon registers that provider (llm.EffectiveChatHost gates on
	// the same Enable flag), so the ref IS resolvable and must count as known.
	// Gated on Enable: a spec pointing at the bundled host while the host is OFF
	// genuinely cannot route and still surfaces.
	if cfg.Models.LocalChatHost.Enable {
		known[strings.TrimSuffix(currentBundledChatProvider, "/")] = struct{}{}
	}
	return known
}

// ProviderDriftFinding records a user-configured [providers.<name>] field that has
// drifted from its shipped default in bundled_providers.toml (KOP-188). Drift is
// reported rather than auto-reverted because operators may intentionally override
// a provider's URL or tier, while a drifted metered provider with cost=0 or a
// stale 404 endpoint is a silent routing/accounting defect.
type ProviderDriftFinding struct {
	Provider string `json:"provider"`
	Field    string `json:"field"`
	Current  string `json:"current"`
	Bundled  string `json:"bundled"`
	Reason   string `json:"reason"`
}

// ProviderConfigDrift compares persisted [providers.<name>] entries at path against
// bundled_providers.toml and reports drifted URLs, tiers, and zeroed token costs on
// metered providers (KOP-188).
func ProviderConfigDrift(path string) ([]ProviderDriftFinding, error) {
	cfg, ok, err := rawPersistedConfig(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return providerConfigDriftFor(cfg), nil
}

func providerConfigDriftFor(cfg Config) []ProviderDriftFinding {
	bundled := parseBundledProviders()
	if len(cfg.Providers) == 0 || len(bundled) == 0 {
		return nil
	}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)

	var findings []ProviderDriftFinding
	for _, name := range names {
		def, ok := bundled[name]
		if !ok {
			continue
		}
		cur := cfg.Providers[name]
		curURL := strings.TrimRight(strings.TrimSpace(cur.URL), "/")
		defURL := strings.TrimRight(strings.TrimSpace(def.URL), "/")
		if curURL != "" && defURL != "" && curURL != defURL {
			findings = append(findings, ProviderDriftFinding{
				Provider: name,
				Field:    "url",
				Current:  cur.URL,
				Bundled:  def.URL,
				Reason:   "endpoint URL differs from bundled default; verify with `roboticus models check --live` that it can serve your key",
			})
		}
		if curChatPath := strings.TrimSpace(cur.ChatPath); curChatPath != "" && strings.TrimSpace(def.ChatPath) != "" && curChatPath != strings.TrimSpace(def.ChatPath) {
			findings = append(findings, ProviderDriftFinding{
				Provider: name,
				Field:    "chat_path",
				Current:  curChatPath,
				Bundled:  strings.TrimSpace(def.ChatPath),
				Reason:   "chat endpoint path differs from bundled default; verify with `roboticus models check --live`",
			})
		}
		if curFormat := strings.TrimSpace(cur.Format); curFormat != "" && strings.TrimSpace(def.Format) != "" && !strings.EqualFold(curFormat, strings.TrimSpace(def.Format)) {
			findings = append(findings, ProviderDriftFinding{
				Provider: name,
				Field:    "format",
				Current:  curFormat,
				Bundled:  strings.TrimSpace(def.Format),
				Reason:   "wire format differs from bundled default",
			})
		}
		if curTier := strings.TrimSpace(cur.Tier); curTier != "" && strings.TrimSpace(def.Tier) != "" && !strings.EqualFold(curTier, strings.TrimSpace(def.Tier)) {
			findings = append(findings, ProviderDriftFinding{
				Provider: name,
				Field:    "tier",
				Current:  curTier,
				Bundled:  strings.TrimSpace(def.Tier),
				Reason:   "provider tier differs from bundled default",
			})
		}
		if !def.IsLocal && cur.IsLocal {
			findings = append(findings, ProviderDriftFinding{
				Provider: name,
				Field:    "is_local",
				Current:  "true",
				Bundled:  "false",
				Reason:   "metered remote provider is marked is_local=true while bundled default is false; cost accounting and routing will treat billed calls as free local inference",
			})
		}
		if !def.IsLocal && strings.TrimSpace(def.UnmeteredReason) == "" && strings.TrimSpace(cur.UnmeteredReason) != "" {
			findings = append(findings, ProviderDriftFinding{
				Provider: name,
				Field:    "unmetered_reason",
				Current:  strings.TrimSpace(cur.UnmeteredReason),
				Bundled:  "",
				Reason:   "metered provider has unmetered_reason set locally while bundled default is metered; verify spend accounting is not bypassed",
			})
		}
	}
	return findings
}
