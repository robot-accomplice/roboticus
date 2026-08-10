package llm

import "strings"

// StripDefaultModelTag removes a trailing ":latest" tag. Ollama and many
// providers treat tagless names as :latest; persisted exercise evidence often
// includes the tag while routing config omits it.
func StripDefaultModelTag(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	if i := strings.LastIndex(model, ":"); i > 0 {
		if strings.EqualFold(model[i+1:], "latest") {
			return model[:i]
		}
	}
	return model
}

// ComparisonModelKey returns a deterministic merge key for model comparison
// tables. It normalizes default tags and provider-qualified aliases so
// scorecard rows like "ollama/phi4-mini:latest" collapse with routing config
// entries like "ollama/phi4-mini".
func ComparisonModelKey(spec string) string {
	spec = strings.ToLower(strings.TrimSpace(StripDefaultModelTag(spec)))
	if spec == "" {
		return ""
	}
	provider, model := splitModelSpec(spec)
	if model != "" && provider != "" {
		return provider + "/" + model
	}
	return spec
}

// ModelSpecsMatch reports whether two model specs refer to the same exercised or
// routed model across alias forms (provider prefix, bare name, :latest tag).
func ModelSpecsMatch(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(a, b) {
		return true
	}
	setA := modelIdentityKeySet(a)
	for key := range modelIdentityKeySet(b) {
		if _, ok := setA[key]; ok {
			return true
		}
	}
	return false
}

func modelIdentityKeySet(spec string) map[string]struct{} {
	spec = strings.ToLower(strings.TrimSpace(StripDefaultModelTag(spec)))
	set := make(map[string]struct{})
	if spec == "" {
		return set
	}
	provider, model := splitModelSpec(spec)
	var keys []string
	if model != "" {
		keys = modelIdentityKeys(provider, model)
	} else {
		keys = modelIdentityKeys("", spec)
	}
	for _, key := range keys {
		key = strings.ToLower(strings.TrimSpace(StripDefaultModelTag(key)))
		if key != "" {
			set[key] = struct{}{}
		}
	}
	set[spec] = struct{}{}
	return set
}

// canonicalModelKey normalizes provider-qualified model specs to the bare model
// identifier used by RouteTarget.Model. This keeps routing telemetry,
// historical performance, and live selections on the same key space.
func canonicalModelKey(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	// Only strip the first segment when the model is clearly provider-qualified,
	// e.g. "openrouter/openai/gpt-4o-mini". Single-slash model namespaces such as
	// "openai/gpt-4o-mini" are part of the model identity and must be preserved.
	if strings.Count(model, "/") >= 2 {
		if provider, bare := splitModelSpec(model); bare != "" && provider != "" {
			return bare
		}
	}
	return model
}

func historyModelKey(provider, model string) string {
	model = canonicalModelKey(model)
	provider = strings.TrimSpace(provider)
	if provider == "" || model == "" {
		return model
	}
	prefix := provider + "/"
	if strings.HasPrefix(model, prefix) {
		return strings.TrimPrefix(model, prefix)
	}
	return model
}

// executionModelSpec joins the selected outer execution provider with the
// downstream model namespace exactly once. This keeps routed execution,
// tracing, and request formatting on the same provider/model identity even
// when the downstream model name is itself provider-qualified, e.g.
// "openrouter/openai/gpt-4o-mini".
func executionModelSpec(provider, model string) string {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" {
		return model
	}
	if model == "" {
		return provider
	}
	prefix := provider + "/"
	if strings.HasPrefix(model, prefix) {
		return model
	}
	return provider + "/" + model
}

// modelIdentityKeys returns the ordered alias set that may refer to the same
// exercised model across routing, explicit benchmark specs, and direct-provider
// execution. This lets the evidence layer reconcile:
// - bare routed names like "gemma4"
// - direct provider-qualified specs like "openai/gpt-4o-mini"
// - nested execution-provider specs like "openrouter/openai/gpt-4o-mini"
//
// The first entries are the most routing-native identities; later entries are
// compatibility aliases for persisted evidence recorded before or outside the
// routed bare-name space.
func modelIdentityKeys(provider, model string) []string {
	add := func(items []string, value string) []string {
		value = strings.TrimSpace(value)
		if value == "" {
			return items
		}
		for _, existing := range items {
			if existing == value {
				return items
			}
		}
		return append(items, value)
	}

	var keys []string
	rawModel := strings.TrimSpace(model)
	rawSpec := strings.TrimSpace(executionModelSpec(provider, model))

	keys = add(keys, canonicalModelKey(rawModel))
	keys = add(keys, canonicalModelKey(rawSpec))
	keys = add(keys, rawModel)
	keys = add(keys, rawSpec)
	return keys
}

// TargetMatchesModelSpec reports whether spec names THIS routing target.
//
// One model has two legal spellings in configuration: the full execution spec
// ("bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf") and the bare model name
// ("Qwen2.5-3B-Instruct-Q4_K_M.gguf"). RouteTarget.Model always holds the bare form, while
// models.primary holds whatever the operator wrote. Comparing those two with == is what made
// models.routing.mode = 'primary' inert: the pin's loop saw the target, compared spellings rather
// than identities, and never matched. Recorded proof (turn 3c28a7a0): the 3B appears in
// request_eligible_candidates while requested_model is deepseek on all 73 attempts.
//
// This is an IDENTITY match, not a fuzzy one. A bare spec must equal the model name outright, so a
// pin naming the 3B can never select the 7B, and a provider name alone never matches a model.
func TargetMatchesModelSpec(target RouteTarget, spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return false
	}
	if spec == ModelSpecForTarget(target) {
		return true
	}
	if provider, model := splitModelSpec(spec); model == "" {
		// Bare spelling: splitModelSpec returns the whole string as `provider`.
		return provider == strings.TrimSpace(target.Model)
	}
	return false
}
