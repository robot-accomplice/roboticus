package configstate

import (
	"fmt"
	"regexp"
)

// Setting value types a persona manifest may declare.
const (
	SettingTypeString = "string"
	SettingTypeInt    = "int"
	SettingTypeBool   = "bool"
	// SettingTypeSecret values live in the keystore, never in the database or the audit trail.
	SettingTypeSecret = "secret"
)

// PersonaSettingDecl is one [[settings]] entry of a persona manifest: a value the operator must supply
// before the named feature may run. There is deliberately no default field. An app package never
// ships a value, and the manifest decode is strict, so a `default` key is refused.
type PersonaSettingDecl struct {
	Key         string `toml:"key"`
	Type        string `toml:"type"`
	Description string `toml:"description"`
	Feature     string `toml:"feature"`
}

var personaSettingKeyRE = regexp.MustCompile(`^[a-z0-9_.]+$`)

// ValidatePersonaSettingDecls checks a manifest's declarations: unique well-formed keys, a known
// type, and a non-empty description and feature.
func ValidatePersonaSettingDecls(decls []PersonaSettingDecl) error {
	seen := make(map[string]bool, len(decls))
	for i, d := range decls {
		if !personaSettingKeyRE.MatchString(d.Key) {
			return fmt.Errorf("settings[%d]: key %q must match [a-z0-9_.]+", i, d.Key)
		}
		if seen[d.Key] {
			return fmt.Errorf("settings[%d]: duplicate key %q", i, d.Key)
		}
		seen[d.Key] = true
		switch d.Type {
		case SettingTypeString, SettingTypeInt, SettingTypeBool, SettingTypeSecret:
		default:
			return fmt.Errorf("settings %q: unknown type %q (want string, int, bool or secret)", d.Key, d.Type)
		}
		if d.Description == "" {
			return fmt.Errorf("settings %q: description is required", d.Key)
		}
		if d.Feature == "" {
			return fmt.Errorf("settings %q: feature is required", d.Key)
		}
	}
	return nil
}
