package core

import "github.com/rs/zerolog/log"

// applyDeprecatedToolResultBytes carries agent.tool_result_context_bytes (replaced by
// agent.tool_result_context_tokens, KOP-174) into the new field, so an operator's setting keeps its
// meaning. It reads the old key once at load, warns, and never overrides an explicit new key.
func applyDeprecatedToolResultBytes(data []byte, unmarshal func([]byte, any) error, cfg *Config, source string) {
	var old struct {
		Agent struct {
			Bytes int `toml:"tool_result_context_bytes"`
		} `toml:"agent"`
	}
	if err := unmarshal(data, &old); err != nil || old.Agent.Bytes == 0 {
		return
	}
	log.Warn().Str("config", source).Int("bytes", old.Agent.Bytes).
		Msg("agent.tool_result_context_bytes is deprecated; use agent.tool_result_context_tokens (0 = auto, negative disables)")
	if cfg.Agent.ToolResultContextTokens != 0 {
		return
	}
	if old.Agent.Bytes < 0 {
		cfg.Agent.ToolResultContextTokens = -1
		return
	}
	cfg.Agent.ToolResultContextTokens = max(1, old.Agent.Bytes/ToolResultBytesPerToken)
}
