package core

import (
	"reflect"
	"strings"
)

// knownConfigSections is the set of real top-level [section] names, derived by
// reflection over the Config struct's toml tags so it can never drift from the
// struct definition. It is broader than isMutableConfigSection (which gates the
// dashboard section API): this is every section that exists at all.
var knownConfigSections = func() map[string]bool {
	m := map[string]bool{}
	t := reflect.TypeOf(Config{})
	for i := 0; i < t.NumField(); i++ {
		if tag := t.Field(i).Tag.Get("toml"); tag != "" {
			if name := strings.Split(tag, ",")[0]; name != "" && name != "-" {
				m[name] = true
			}
		}
	}
	return m
}()

// IsKnownConfigSection reports whether name is a real top-level config section.
// A config-set for an unknown section (e.g. a case/whitespace/homoglyph variant of
// a real one) writes an inert phantom key the typed unmarshal silently discards, so
// callers use this to refuse rather than report a misleading success.
func IsKnownConfigSection(name string) bool { return knownConfigSections[name] }
