package configstate

import (
	"reflect"
	"testing"
)

// TestConfigEnumCoherency is the reusable forcing function for the whole config
// enum class: for EVERY enum the settings UI offers (knownEnums scalar fields and
// the models.policy object-field enums), it asserts the UI set, the registry's
// canonical single-source set, and the runtime validator all agree. This is the
// test that "should have found" the DRY divergences: the UI offering a value the
// validator rejects (or omitting one it accepts) can no longer ship, because a new
// enum that is not wired into all three (or explicitly exempt-with-reason) fails
// here.
//
// Concretely, per registered field it checks:
//   - knownEnums[path] (or the object-field Enum/ItemEnum) == registry canonical,
//   - the validator ACCEPTS every canonical value (no UI value the validator rejects),
//   - the validator REJECTS a value known to be outside the set (no silent extra).
//
// And globally:
//   - every knownEnums field is registered or in enumCoherencyExemptions,
//   - every models.policy enum field is registered,
//   - every registry key actually corresponds to a UI-offered enum (no stale entry).
func TestConfigEnumCoherency(t *testing.T) {
	// uiEnumSets collects every UI-offered enum: scalar knownEnums plus the
	// models.policy object-field enums (Enum / ItemEnum). The path is the dotted
	// field the registry keys on.
	uiEnumSets := map[string][]string{}
	for path, set := range knownEnums {
		uiEnumSets[path] = set
	}
	for objPath, props := range objectFieldSchemas {
		for name, field := range props {
			set := field.Enum
			if set == nil {
				set = field.ItemEnum
			}
			if set == nil {
				continue // non-enum object field (e.g. human_reason, evidence_refs)
			}
			uiEnumSets[objPath+"."+name] = set
		}
	}

	// 1. Every UI enum field is registered or explicitly exempt.
	for path := range uiEnumSets {
		_, registered := configEnumRegistry[path]
		_, exempt := enumCoherencyExemptions[path]
		if !registered && !exempt {
			t.Errorf("config enum %q is offered in the UI but has no registry entry and no documented exemption; "+
				"wire a single-source accessor + validator into configEnumRegistry (or add a justified entry to enumCoherencyExemptions)", path)
		}
	}

	// 2. Every registry entry corresponds to a real UI enum (no stale registry key).
	for path := range configEnumRegistry {
		if _, ok := uiEnumSets[path]; !ok {
			t.Errorf("config enum registry has entry %q but no UI enum offers that field; remove the stale registry entry", path)
		}
	}

	// 3. For every registered field: UI set == canonical, validator accepts all
	//    canonical values and rejects a known-outside value.
	for path, entry := range configEnumRegistry {
		uiSet, ok := uiEnumSets[path]
		if !ok {
			continue // already reported as stale in step 2
		}
		if !reflect.DeepEqual(uiSet, entry.canonical) {
			t.Errorf("config enum %q: UI set must equal the single-source canonical set;\n  ui=%v\n  canonical=%v", path, uiSet, entry.canonical)
		}
		if entry.accepts == nil {
			t.Errorf("config enum %q: registry entry has no validator (accepts); every UI enum field must have a validator", path)
			continue
		}
		for _, v := range entry.canonical {
			if !entry.accepts(v) {
				t.Errorf("config enum %q: validator REJECTS canonical value %q — the UI offers a value the validator will not accept", path, v)
			}
		}
		// A value guaranteed outside any of these sets must be rejected, proving
		// the validator is a real gate (not accept-all) for this field.
		const outsider = "__definitely_not_a_valid_enum_value__"
		if entry.accepts(outsider) {
			t.Errorf("config enum %q: validator ACCEPTS the out-of-set sentinel %q — the validator is not gating this field", path, outsider)
		}
	}
}
