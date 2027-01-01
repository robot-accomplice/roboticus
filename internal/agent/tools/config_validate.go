package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"roboticus/internal/core"
)

// ConfigValidateTool lets the agent validate the instance's live configuration
// (schema validation, unsupported/typo TOML keys, and populated-but-disabled
// sections), matching `roboticus config validate` (KOP-73).
type ConfigValidateTool struct {
	fallbackCfg *core.Config
	cfgHolder   *core.ConfigHolder
	configPath  string
}

// NewConfigValidateTool creates a read-only config validation tool.
func NewConfigValidateTool(fallback *core.Config, holder *core.ConfigHolder) *ConfigValidateTool {
	return &ConfigValidateTool{fallbackCfg: fallback, cfgHolder: holder}
}

// SetConfigHolder attaches the live atomic ConfigHolder after boot wiring.
func (t *ConfigValidateTool) SetConfigHolder(h *core.ConfigHolder) { t.cfgHolder = h }

func (t *ConfigValidateTool) Name() string { return "validate_config" }

func (t *ConfigValidateTool) Risk() RiskLevel { return RiskSafe }

func (t *ConfigValidateTool) Description() string {
	return "Validate the instance's own configuration (read-only). Reports schema validation errors, unsupported or removed TOML keys on disk, and configured-but-disabled sections. Takes no arguments."
}

func (t *ConfigValidateTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

func (t *ConfigValidateTool) currentConfig() *core.Config {
	if t.cfgHolder != nil {
		if cur := t.cfgHolder.Current(); cur != nil {
			return cur
		}
	}
	path := t.effectiveConfigPath()
	if loaded, err := core.LoadConfigFromFile(path); err == nil {
		return &loaded
	}
	return t.fallbackCfg
}

func (t *ConfigValidateTool) effectiveConfigPath() string {
	if strings.TrimSpace(t.configPath) != "" {
		return t.configPath
	}
	return core.ConfigFilePath()
}

func (t *ConfigValidateTool) Execute(_ context.Context, _ string, _ *Context) (*Result, error) {
	cfg := t.currentConfig()
	if cfg == nil {
		return &Result{Output: "Configuration is unavailable.", Source: "builtin"}, nil
	}

	var b strings.Builder
	issues := 0

	if err := cfg.Validate(); err != nil {
		issues++
		fmt.Fprintf(&b, "Schema validation: FAILED (%v)\n", err)
	} else {
		b.WriteString("Schema validation: OK\n")
	}

	path := t.effectiveConfigPath()
	if raw, err := os.ReadFile(path); err == nil {
		unknown, uerr := core.UnsupportedConfigKeys(raw)
		if uerr != nil {
			issues++
			fmt.Fprintf(&b, "TOML parse (%s): FAILED (%v)\n", path, uerr)
		} else if len(unknown) > 0 {
			issues++
			fmt.Fprintf(&b, "Unsupported or unknown keys (%d): %s\n", len(unknown), strings.Join(unknown, ", "))
		} else {
			b.WriteString("Unsupported keys: none\n")
		}
	}

	inert := core.PopulatedButDisabledSections(*cfg)
	if len(inert) > 0 {
		issues++
		names := make([]string, 0, len(inert))
		for _, sec := range inert {
			names = append(names, sec.Section)
		}
		fmt.Fprintf(&b, "Populated but disabled sections (%d): %s\n", len(inert), strings.Join(names, ", "))
	} else {
		b.WriteString("Populated but disabled sections: none\n")
	}

	if issues == 0 {
		b.WriteString("Result: configuration is valid with no warnings.")
	} else {
		fmt.Fprintf(&b, "Result: %d issue category(ies) reported.", issues)
	}

	return &Result{
		Output: b.String(),
		Source: "builtin",
	}, nil
}
