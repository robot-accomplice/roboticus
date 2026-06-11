package llm

import "strings"

// modelWindowRule maps a lowercase model-name substring to that family's input
// context window in tokens. Rules are checked in order, so more specific
// substrings must precede broader ones (e.g. "gpt-4o" before "gpt-4").
type modelWindowRule struct {
	substr string
	window int
}

// modelWindowRules is a conservative, maintainable registry of known model
// families. Values err toward under-estimating a family's advertised window so
// the derived budget cannot overflow the model. Unlisted models return 0 (see
// ContextWindowForModel) so callers fall back to their configured tier.
var modelWindowRules = []modelWindowRule{
	{"gpt-4o", 128000},
	{"gpt-4.1", 128000},
	{"gpt-4-turbo", 128000},
	{"gpt-4", 128000},
	{"gpt-3.5", 16385},
	{"o1", 128000},
	{"o3", 128000},
	{"claude", 200000},
	{"deepseek", 65536},
	{"llama", 131072},
	{"mixtral", 32768},
	{"mistral", 32768},
	{"qwen", 32768},
	{"gemma", 8192},
	{"phi", 16384},
}

// ContextWindowForModel returns the input context window (in tokens) for a known
// model family, or 0 when the model is unknown. The model spec may be a bare
// name or "provider/model"; the provider prefix is ignored. Matching is
// case-insensitive and substring-based against modelWindowRules.
//
// Returning 0 for unknown models is deliberate: the budget caller falls back to
// its configured tier rather than guessing a window that might overflow the
// model.
func ContextWindowForModel(model string) int {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return 0
	}
	if idx := strings.Index(model, "/"); idx >= 0 {
		model = model[idx+1:]
	}
	for _, rule := range modelWindowRules {
		if strings.Contains(model, rule.substr) {
			return rule.window
		}
	}
	return 0
}
