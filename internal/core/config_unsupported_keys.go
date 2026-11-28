package core

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog/log"
)

// UnsupportedConfigKeys reports the dotted paths in a TOML config that the runtime CANNOT read.
//
// THE DEFECT THIS CLOSES (KOP-91 (#324)): toml.Unmarshal silently drops any key that matches no struct
// field. A typo, a key removed in an earlier version, or one renamed under a new name therefore sits
// in the operator's kopos.toml looking configured while doing nothing, and nothing anywhere says
// so. That is the "configured-looking but functionally inert" class that produced KOP-148 (#385), where a
// fully populated [browser] section missing its `enabled` key registered zero browser tools.
//
// The authoritative supported set is go-toml's own strict decode against Config, so it is derived
// from the SAME struct tags the real loader decodes through and cannot drift from what the runtime
// reads. KOP-91 (#324)'s design requires that explicitly ("derived from the config structs, never a
// hand-maintained list that drifts"). A reflection walk written here would be a SECOND enumeration
// of the config surface and therefore a second thing to keep in step; strict decode has one.
//
// A parse failure is returned as an error rather than as findings. Reporting a syntax mistake as a
// list of retired knobs would send an operator to delete configuration that is actually valid.
//
// This DETECTS only. Commenting out or stripping the keys is deliberately not done here: mutating an
// operator's config is their decision to confirm, not a repair to apply silently, and it needs a
// backup, a BOM-free TOML-valid write and a config-load re-check to be safe.
func UnsupportedConfigKeys(data []byte) ([]string, error) {
	// Decode into a FRESH zero Config rather than DefaultConfig(): the result is thrown away and only
	// the strict-mode complaints are read, so seeding defaults would buy nothing and risks implying
	// the parsed values matter here.
	var probe Config
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	err := dec.Decode(&probe)
	if err == nil {
		return nil, nil
	}

	var strict *toml.StrictMissingError
	if !asStrictMissing(err, &strict) {
		// Not a strict-mode complaint, so the document itself did not parse.
		return nil, fmt.Errorf("parse config: %w", err)
	}

	seen := map[string]bool{}
	keys := make([]string, 0, len(strict.Errors))
	for i := range strict.Errors {
		k := strings.Join(strict.Errors[i].Key(), ".")
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

// asStrictMissing unwraps to go-toml's strict-mode error. It is a named helper rather than an
// inline errors.As so the distinction it draws -- "unknown key" versus "did not parse" -- is stated
// once and cannot be quietly inverted at a call site.
func asStrictMissing(err error, target **toml.StrictMissingError) bool {
	return errors.As(err, target)
}

// --- Keys the runtime no longer reads under their old name (KOP-174) ---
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
