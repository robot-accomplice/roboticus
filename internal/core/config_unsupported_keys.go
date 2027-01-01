package core

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog/log"
)

// UnsupportedConfigKeys reports the dotted paths in a TOML config that the runtime CANNOT read.
//
// THE DEFECT THIS CLOSES (KOP-91 (#324)): toml.Unmarshal silently drops any key that matches no struct
// field. A typo, a key removed in an earlier version, or one renamed under a new name therefore sits
// in the operator's roboticus.toml looking configured while doing nothing, and nothing anywhere says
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
	var old deprecatedToolResultBytes
	if err := unmarshal(data, &old); err != nil || old.Agent.Bytes == 0 {
		return
	}
	log.Warn().Str("config", source).Int("bytes", old.Agent.Bytes).
		Msg("agent.tool_result_context_bytes is deprecated; use agent.tool_result_context_tokens (0 = auto, negative disables)")
	if cfg.Agent.ToolResultContextTokens != 0 {
		return
	}
	cfg.Agent.ToolResultContextTokens = toolResultTokensFromBytes(old.Agent.Bytes)
}

// deprecatedToolResultBytes is the old key, with the new one beside it so a migration can tell
// whether the operator already set the replacement.
type deprecatedToolResultBytes struct {
	Agent struct {
		Bytes  int `toml:"tool_result_context_bytes"`
		Tokens int `toml:"tool_result_context_tokens"`
	} `toml:"agent"`
}

// toolResultTokensFromBytes is the ONE bytes-to-tokens conversion, shared by the loader's carry and
// the repair's migration so the two cannot disagree. Negative keeps its meaning (disabled).
func toolResultTokensFromBytes(bytes int) int {
	if bytes < 0 {
		return -1
	}
	return max(1, bytes/ToolResultBytesPerToken)
}

// UnsupportedEffect is what an unsupported key ACTUALLY does when the config loads. Every text shown
// to the operator about such a key is derived from this, so no text can claim an effect the loader
// does not have.
type UnsupportedEffect int

const (
	// EffectNone: nothing reads the key (a typo, or a key or section an earlier version used).
	EffectNone UnsupportedEffect = iota
	// EffectCarried: a deprecated key the loader still converts into its replacement.
	EffectCarried
	// EffectOverridden: a deprecated key whose replacement is also set and wins.
	EffectOverridden
	// EffectSameAsUnset: a deprecated key whose value has the same effect as leaving it out.
	EffectSameAsUnset
)

// MarshalText records the effect by name, so a stored repair report reads as what it means.
func (e UnsupportedEffect) MarshalText() ([]byte, error) {
	switch e {
	case EffectCarried:
		return []byte("carried"), nil
	case EffectOverridden:
		return []byte("overridden"), nil
	case EffectSameAsUnset:
		return []byte("same_as_unset"), nil
	}
	return []byte("none"), nil
}

// UnsupportedKey is one key or section the config structs cannot read, with what it really does.
type UnsupportedKey struct {
	Key string `json:"key"`
	// Table is true for a whole section ([revenue]) rather than one key.
	Table  bool              `json:"table,omitempty"`
	Effect UnsupportedEffect `json:"effect"`
	// Replacement is the key a deprecated key was replaced by.
	Replacement string `json:"replacement,omitempty"`
	// CarriedRHS is, for EffectCarried, the value the loader applies to Replacement and the
	// repair writes there.
	CarriedRHS string `json:"carried_rhs,omitempty"`
}

// deprecatedKeys maps a deprecated key the loader still reads to its replacement and to a
// function that says what it does in a given file.
var deprecatedKeys = map[string]struct {
	replacement string
	classify    func(raw []byte) (UnsupportedEffect, string)
}{
	"agent.tool_result_context_bytes": {
		replacement: "agent.tool_result_context_tokens",
		classify: func(raw []byte) (UnsupportedEffect, string) {
			var old deprecatedToolResultBytes
			if err := toml.Unmarshal(raw, &old); err != nil || old.Agent.Bytes == 0 {
				return EffectSameAsUnset, ""
			}
			if old.Agent.Tokens != 0 {
				return EffectOverridden, ""
			}
			return EffectCarried, strconv.Itoa(toolResultTokensFromBytes(old.Agent.Bytes))
		},
	},
}

// ClassifyUnsupportedKeys reports each unsupported key in a config with what it actually does.
func ClassifyUnsupportedKeys(raw []byte) ([]UnsupportedKey, error) {
	keys, err := UnsupportedConfigKeys(raw)
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	var tree map[string]any
	_ = toml.Unmarshal(raw, &tree) // UnsupportedConfigKeys already parsed it
	out := make([]UnsupportedKey, 0, len(keys))
	for _, k := range keys {
		u := UnsupportedKey{Key: k, Table: isTablePath(tree, k)}
		if d, ok := deprecatedKeys[k]; ok {
			u.Replacement = d.replacement
			u.Effect, u.CarriedRHS = d.classify(raw)
		}
		out = append(out, u)
	}
	return out, nil
}

// isTablePath reports whether a dotted path names a table in the parsed document.
func isTablePath(tree map[string]any, dotted string) bool {
	var node any = tree
	for _, part := range strings.Split(dotted, ".") {
		m, ok := node.(map[string]any)
		if !ok {
			return false
		}
		node = m[part]
	}
	_, ok := node.(map[string]any)
	return ok
}

// Found says what the key does now.
func (u UnsupportedKey) Found() string {
	switch u.Effect {
	case EffectCarried:
		return fmt.Sprintf("%s is deprecated; the loader converts it and applies %s = %s", u.Key, u.Replacement, u.CarriedRHS)
	case EffectOverridden:
		return fmt.Sprintf("%s is deprecated and has no effect: %s is also set and takes precedence", u.Key, u.Replacement)
	case EffectSameAsUnset:
		return fmt.Sprintf("%s is deprecated (replaced by %s); its value has the same effect as leaving it out", u.Key, u.Replacement)
	}
	if u.Table {
		return fmt.Sprintf("[%s] is a section this version does not have, so it and all its keys have no effect (a typo, or a section an earlier version used)", u.Key)
	}
	return fmt.Sprintf("%s is a setting this version does not have, so it has no effect (a typo, or a key an earlier version used)", u.Key)
}

// Plan says what the repair will do.
func (u UnsupportedKey) Plan() string {
	if u.Effect == EffectCarried {
		return fmt.Sprintf("the repair writes %s = %s, then comments out %s; the effective value does not change", u.Replacement, u.CarriedRHS, u.Key)
	}
	return "the repair comments it out; no effective value changes"
}

// Done says what the repair did.
func (u UnsupportedKey) Done() string {
	switch u.Effect {
	case EffectCarried:
		return fmt.Sprintf("wrote %s = %s and commented out deprecated %s; the effective value is unchanged", u.Replacement, u.CarriedRHS, u.Key)
	case EffectOverridden:
		return fmt.Sprintf("commented out deprecated %s; %s is set and still applies", u.Key, u.Replacement)
	case EffectSameAsUnset:
		return fmt.Sprintf("commented out deprecated %s; it had the same effect as leaving it out", u.Key)
	}
	if u.Table {
		return fmt.Sprintf("commented out section [%s] (no such section in this version)", u.Key)
	}
	return fmt.Sprintf("commented out %s (no such setting in this version)", u.Key)
}

// Marker is the comment appended to the commented-out line.
func (u UnsupportedKey) Marker() string {
	switch {
	case u.Replacement != "":
		return commentedMarkerPrefix + "replaced by " + u.Replacement
	case u.Table:
		return commentedMarkerPrefix + "this version has no such section"
	}
	return unsupportedKeyMarker
}
