package appstate

import (
	"fmt"
	"strings"

	"roboticus/internal/version"
)

// deepMerge recursively merges override into base (override wins). Nested tables merge;
// scalars and arrays replace. Used to layer config-overrides.toml onto the default config
// without clobbering sibling keys in a shared top-level table.
//
// An array replaces because base here is always core.DefaultConfig(), never an operator's own
// file: writeProfileConfig builds a fresh profile. If this merge is ever pointed at an
// operator config, revisit approvals.gated_tools first, because replace would then let a
// package un-gate a tool the operator gated.
func deepMerge(base, override map[string]any) map[string]any {
	out := make(map[string]any, len(base))
	for k, v := range base {
		out[k] = v
	}
	for k, ov := range override {
		if bv, ok := out[k]; ok {
			if bm, ok1 := bv.(map[string]any); ok1 {
				if om, ok2 := ov.(map[string]any); ok2 {
					out[k] = deepMerge(bm, om)
					continue
				}
			}
		}
		out[k] = ov
	}
	return out
}

// engineVersion is the running engine version; tests override it.
var engineVersion = version.Version

// checkMinVersion enforces package.min_kopos_version. An empty value means no
// constraint. A source build ("dev", "dev-<sha>") has no release number to
// compare, so it always passes; otherwise every developer would be blocked from
// installing any app that declares a minimum.
func checkMinVersion(m *Manifest, running string) error {
	minVal := strings.TrimSpace(m.Package.MinVersion)
	if minVal == "" {
		return nil
	}
	if !version.Valid(minVal) {
		return fmt.Errorf("app %q: invalid min_kopos_version %q (want a version like 1.7.0)", m.Package.Name, minVal)
	}
	if version.IsDevBuild(running) {
		return nil
	}
	if version.Compare(running, minVal) < 0 {
		return fmt.Errorf("app %q requires roboticus %s or newer, but this is roboticus %s: upgrade roboticus first",
			m.Package.Name, version.Normalize(minVal), version.Normalize(running))
	}
	return nil
}
