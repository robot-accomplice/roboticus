package configstate

import "sort"

// PermittedValuesFor returns the canonical settable value set for a dotted config path
// (e.g. "agent.composition_policy"), sourced from the enum registry — the same single source
// the runtime validator and UI schema agree on. The bool is false for a field with no enum
// constraint. Used by the CONFIG.md generator so documented permitted-values can never drift
// from the validator (KOP-92 (#325)).
func PermittedValuesFor(tomlPath string) ([]string, bool) {
	entry, ok := configEnumRegistry[tomlPath]
	if !ok {
		return nil, false
	}
	out := make([]string, len(entry.canonical))
	copy(out, entry.canonical)
	return out, true
}

// EnumeratedFieldPaths returns every dotted config path that has an enum constraint, sorted.
func EnumeratedFieldPaths() []string {
	paths := make([]string, 0, len(configEnumRegistry))
	for p := range configEnumRegistry {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}
