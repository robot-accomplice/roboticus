package llm

import (
	_ "embed"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

//go:embed model_capabilities.toml
var bundledModelCapabilitiesTOML string

type modelCapabilityEntry struct {
	Match           string `toml:"match"`
	ContextWindow   int    `toml:"context_window"`
	Tier            string `toml:"tier"`
	SilentToolCalls bool   `toml:"silent_tool_calls"`
}

type modelCapabilityCatalog struct {
	Families []modelCapabilityEntry `toml:"families"`
}

var (
	modelCapOnce   sync.Once
	modelCapLoaded []modelCapabilityEntry
)

func loadModelCapabilities() []modelCapabilityEntry {
	modelCapOnce.Do(func() {
		var cat modelCapabilityCatalog
		if err := toml.Unmarshal([]byte(bundledModelCapabilitiesTOML), &cat); err != nil {
			panic("invalid bundled model_capabilities.toml: " + err.Error())
		}
		modelCapLoaded = cat.Families
	})
	return modelCapLoaded
}

func normalizeModelForCapabilityLookup(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	if idx := strings.Index(model, "/"); idx >= 0 {
		model = model[idx+1:]
	}
	return model
}

// catalogTierForModel returns the declared tier for model from model_capabilities.toml,
// or (TierMedium, false) when no catalog entry declares a tier for it.
func catalogTierForModel(model string) (ModelTier, bool) {
	norm := normalizeModelForCapabilityLookup(model)
	if norm == "" {
		return TierMedium, false
	}
	for _, entry := range loadModelCapabilities() {
		if entry.Tier == "" || entry.Match == "" {
			continue
		}
		if strings.Contains(norm, entry.Match) {
			return ParseModelTier(entry.Tier)
		}
	}
	return TierMedium, false
}

// ModelHasSilentToolCalls reports whether the declared family profile in
// model_capabilities.toml marks model as emitting empty assistant content alongside
// structured tool calls (e.g. Gemma 4, which keeps thoughts in reasoning_content) (#447).
func ModelHasSilentToolCalls(model string) bool {
	norm := normalizeModelForCapabilityLookup(model)
	if norm == "" {
		return false
	}
	for _, entry := range loadModelCapabilities() {
		if entry.Match == "" {
			continue
		}
		if strings.Contains(norm, entry.Match) {
			return entry.SilentToolCalls
		}
	}
	return false
}
