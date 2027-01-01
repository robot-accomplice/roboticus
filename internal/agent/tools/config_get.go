package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
)

// ConfigGetTool lets the agent inspect its own live, redacted configuration so it can explain
// how the instance is configured and facilitate changes without requiring the user to read TOML.
type ConfigGetTool struct {
	fallbackCfg *core.Config
	cfgHolder   *core.ConfigHolder
}

// NewConfigGetTool creates a read-only config inspection tool backed by an optional ConfigHolder.
func NewConfigGetTool(fallback *core.Config, holder *core.ConfigHolder) *ConfigGetTool {
	return &ConfigGetTool{fallbackCfg: fallback, cfgHolder: holder}
}

// SetConfigHolder attaches the live atomic ConfigHolder after boot wiring.
func (t *ConfigGetTool) SetConfigHolder(h *core.ConfigHolder) { t.cfgHolder = h }

func (t *ConfigGetTool) Name() string { return "get_config" }

func (t *ConfigGetTool) Risk() RiskLevel { return RiskSafe }

func (t *ConfigGetTool) Description() string {
	return "Inspect the instance's own live redacted configuration (read-only). Pass a section name (e.g. \"agency\", \"memory\", \"compaction\", \"models\", \"channels\", \"approvals\", \"browser\") or a dotted key (e.g. \"agency.outreach.max_per_day\"). Omit both to list available sections. Secrets are always redacted."
}

func (t *ConfigGetTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"section": {
				"type": "string",
				"description": "Optional top-level config section to inspect (e.g. \"agency\", \"memory\", \"compaction\", \"approvals\")."
			},
			"key": {
				"type": "string",
				"description": "Optional dotted config key to inspect (e.g. \"agency.outreach.max_per_day\")."
			}
		}
	}`)
}

func (t *ConfigGetTool) currentConfig() *core.Config {
	if t.cfgHolder != nil {
		if cur := t.cfgHolder.Current(); cur != nil {
			return cur
		}
	}
	if loaded, err := core.LoadConfigFromFile(core.ConfigFilePath()); err == nil {
		return &loaded
	}
	return t.fallbackCfg
}

func (t *ConfigGetTool) Execute(_ context.Context, params string, _ *Context) (*Result, error) {
	var in struct {
		Section string `json:"section"`
		Key     string `json:"key"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &in); err != nil {
			return nil, fmt.Errorf("invalid parameters: %w", err)
		}
	}
	cfg := t.currentConfig()
	if cfg == nil {
		return &Result{Output: "Configuration is unavailable.", Source: "builtin"}, nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("decode config map: %w", err)
	}
	redacted := redactConfigValue(root).(map[string]any)

	key := strings.TrimSpace(in.Key)
	section := strings.TrimSpace(in.Section)
	if key != "" {
		val, ok := lookupDottedKey(redacted, key)
		if !ok {
			return &Result{Output: fmt.Sprintf("Config key %q was not found.", key), Source: "builtin"}, nil
		}
		out, _ := json.MarshalIndent(map[string]any{key: val}, "", "  ")
		return &Result{Output: string(out), Source: "builtin"}, nil
	}
	if section != "" {
		val, ok := redacted[section]
		if !ok {
			return &Result{Output: fmt.Sprintf("Config section %q was not found.", section), Source: "builtin"}, nil
		}
		out, _ := json.MarshalIndent(map[string]any{section: val}, "", "  ")
		return &Result{Output: string(out), Source: "builtin"}, nil
	}

	sections := make([]string, 0, len(redacted))
	for k := range redacted {
		sections = append(sections, k)
	}
	sort.Strings(sections)
	out, _ := json.MarshalIndent(map[string]any{"sections": sections}, "", "  ")
	return &Result{Output: string(out), Source: "builtin"}, nil
}

func lookupDottedKey(root map[string]any, dotted string) (any, bool) {
	parts := strings.Split(dotted, ".")
	var cur any = root
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[p]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func isSecretConfigField(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, marker := range []string{"api_key", "secret", "password", "passphrase", "private_key", "auth_token", "access_token", "bot_token", "app_token"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return lower == "token" || lower == "key"
}

func redactConfigValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSecretConfigField(k) {
				if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
					out[k] = "[REDACTED]"
				} else {
					out[k] = ""
				}
				continue
			}
			out[k] = redactConfigValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = redactConfigValue(item)
		}
		return out
	default:
		return v
	}
}
