package core

import (
	"reflect"
	"strings"
	"time"
)

// config_watcher_leaves.go — leaf-granular config diffing for honest hot-reload reporting.
// Split from config_watcher.go by responsibility (~500-line cap).

// changedLeafPaths returns the dotted paths of every individual config knob that differs
// between old and new (e.g. "agent.log_level", "cors.allowed_origins").
//
// It exists because changedFields reports SECTIONS, which is too coarse to answer the only
// question that matters on a reload: "did anything actually apply this?" The one registered
// reloader applies agent.log_level alone, so section granularity would let it claim "agent" and
// silently cover agent.workspace beside it. Leaf paths make an ownership claim checkable.
//
// Paths use the toml tag (the name the operator actually types in roboticus.toml), so a
// restart-required path can be pasted straight back into the config file.
func changedLeafPaths(old, next *Config) []string {
	if old == nil || next == nil {
		return nil
	}
	return diffStructLeaves(reflect.ValueOf(*old), reflect.ValueOf(*next), "")
}

// leafKinds are values compared whole rather than descended into: a map, slice, or
// time.Duration has no meaningful sub-path an operator could set independently.
func isLeafValue(v reflect.Value) bool {
	if v.Kind() != reflect.Struct {
		return true
	}
	switch v.Interface().(type) {
	case time.Time, time.Duration:
		return true
	}
	return false
}

func diffStructLeaves(o, n reflect.Value, prefix string) []string {
	var out []string
	t := o.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue // unexported: not operator-settable
		}
		name := tomlFieldName(f)
		if name == "" || name == "-" {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		ov, nv := o.Field(i), n.Field(i)
		if !isLeafValue(ov) {
			out = append(out, diffStructLeaves(ov, nv, path)...)
			continue
		}
		if !reflect.DeepEqual(ov.Interface(), nv.Interface()) {
			out = append(out, path)
		}
	}
	return out
}

// tomlFieldName resolves the name an operator writes in roboticus.toml, falling back to the
// lowercased Go field name when a struct predates the tag convention.
func tomlFieldName(f reflect.StructField) string {
	tag := f.Tag.Get("toml")
	if tag == "" {
		tag = f.Tag.Get("mapstructure")
	}
	if tag == "" {
		return strings.ToLower(f.Name)
	}
	if idx := strings.Index(tag, ","); idx >= 0 {
		tag = tag[:idx]
	}
	return strings.TrimSpace(tag)
}

// partitionByOwnership splits the changed leaf paths into those a registered reloader genuinely
// live-applies and those that need a restart to take effect.
//
// A reloader owning "agent.log_level" covers exactly that knob. A reloader may also declare a
// section prefix (e.g. "channels") when it truly reconstructs the whole section; anything under
// that prefix then counts as owned.
func partitionByOwnership(changed []string, owned []string) (applied, restartRequired []string) {
	for _, path := range changed {
		if ownsPath(owned, path) {
			applied = append(applied, path)
			continue
		}
		restartRequired = append(restartRequired, path)
	}
	return applied, restartRequired
}

func ownsPath(owned []string, path string) bool {
	for _, o := range owned {
		if o == path || strings.HasPrefix(path, o+".") {
			return true
		}
	}
	return false
}
