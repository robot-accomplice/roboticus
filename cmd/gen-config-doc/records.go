package main

import (
	"os"
	"reflect"
	"strings"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/selfknowledge"
)

// FieldRecord is one leaf config field: its identity, source location, and everything needed to
// render a doc row. This is the SINGLE traversal product: the markdown generator and the
// -fields-json manifest are both projections of it, so the two consumers cannot drift (a real
// hazard: a completeness fix previously had to be applied to two parallel walks in lockstep).
type FieldRecord struct {
	TOMLPath   string `json:"toml_path"`   // full dotted path incl. section (enum-registry key)
	DisplayKey string `json:"display_key"` // key as shown in the table (may carry <name> / [])
	Section    string `json:"section"`     // owning section tag, e.g. "agent"
	Struct     string `json:"struct"`      // declaring struct type name
	GoField    string `json:"go_field"`    // Go field name
	File       string `json:"file"`        // declaration file (base name)
	Line       int    `json:"line"`        // declaration line
	HasDoc     bool   `json:"has_doc"`     // a usable doc/inline comment is present
	Purpose    string `json:"purpose"`     // rendered purpose text (field-name prefix stripped)
	TypeStr    string `json:"type"`        // Go type as displayed
	DefaultStr string `json:"default"`     // rendered default
	Permitted  string `json:"permitted"`   // enum values, or "n/a"
	// DefaultIsAuto marks a `0` default that means "use the code default" rather than literally zero,
	// so a consumer does not treat it as an authoritative value. Detected from a structural signal (the
	// declaring type exposes an Effective* resolver) OR the authored purpose stating the convention.
	// Without it, 18 fields in one sweep were graded as contradicting a default they resolve away from
	// (KOP-160 (#397)).
	DefaultIsAuto bool `json:"default_is_auto,omitempty"`
}

// sectionRec is one top-level config section (a `## [tag]` block) plus its fields.
type sectionRec struct {
	Tag       string // toml tag, e.g. "agent", "providers"
	KeySuffix string // "" normally; ".<name>" for a map-of-struct section
	Struct    string // struct type rendered
	Anchor    fieldComment
	Note      string // optional caveat under the header (e.g. per-entry defaults)
	Fields    []FieldRecord
	Scalar    *scalarRec // set instead of Fields for a non-struct top-level field
}

type scalarRec struct {
	TypeStr    string
	DefaultStr string
	Purpose    string
}

// walkConfig is the ONE traversal of core.Config. Nested structs flatten with dotted keys;
// map-of-struct, POINTER-to-struct, and SLICE-of-struct all recurse into the element type so no
// config subtree is left undocumented (KOP-92 (#325): the agent must be able to explain every field).
func walkConfig(coreDir string) ([]sectionRec, error) {
	comments, err := harvestComments(coreDir)
	if err != nil {
		return nil, err
	}
	// Symbolize machine-specific path prefixes so generation is DETERMINISTIC across machines
	// (a raw $HOME baked into the committed + go:embed'd doc would leak the builder's path and
	// break the drift gate). dataDir first: it lives under home.
	symbolDataDir = core.ConfigDir()
	if h, herr := os.UserHomeDir(); herr == nil {
		symbolHome = h
	}
	cfg := core.DefaultConfig()
	t := reflect.TypeOf(cfg)
	v := reflect.ValueOf(cfg)

	var sections []sectionRec
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		tag := tomlTag(field)
		if tag == "" || tag == "-" {
			continue
		}
		ft := field.Type
		switch {
		case ft.Kind() == reflect.Struct:
			sec := sectionRec{Tag: tag, Struct: ft.Name(), Anchor: comments[ft.Name()][""]}
			collect(&sec, comments, "", tag, tag, ft, v.Field(i))
			sections = append(sections, sec)
		case elemStruct(ft) != nil:
			// Top-level map/slice/pointer of config structs (providers). Document the ELEMENT
			// struct's fields; there is no single default instance, so defaults are zero values.
			et := elemStruct(ft)
			sec := sectionRec{
				Tag: tag, KeySuffix: dynamicSuffix(ft), Struct: et.Name(),
				Anchor: comments[et.Name()][""],
				Note:   "Defaults below are zero values: each entry is populated per-entry (operator config or the bundled pack), not from a single default instance.",
			}
			collect(&sec, comments, "", tag, tag, et, reflect.New(et).Elem())
			sections = append(sections, sec)
		default:
			anchor := comments["Config"][field.Name]
			sections = append(sections, sectionRec{
				Tag: tag, Anchor: anchor,
				Scalar: &scalarRec{
					TypeStr:    typeString(ft),
					DefaultStr: formatDefault(v.Field(i)),
					Purpose:    purposeText(anchor.doc, field.Name),
				},
			})
		}
	}
	return sections, nil
}

// collect appends leaf-field records for st, recursing through nested structs and through the
// element type of map/slice/pointer-of-struct fields.
func collect(sec *sectionRec, comments structComments, displayPrefix, enumPrefix, section string, st reflect.Type, sv reflect.Value) {
	for i := 0; i < st.NumField(); i++ {
		field := st.Field(i)
		if !field.IsExported() {
			continue
		}
		tag := tomlTag(field)
		if tag == "" || tag == "-" {
			continue
		}
		displayKey := joinKey(displayPrefix, tag)
		enumPath := enumPrefix + "." + tag
		ft := field.Type
		fv := fieldValue(sv, i)

		if ft.Kind() == reflect.Struct && !isLeafStruct(ft) {
			collect(sec, comments, displayKey, enumPath, section, ft, fv)
			continue
		}
		if et := elemStruct(ft); et != nil {
			// map[string]T / []T / *T where T is a config struct: document T's fields under a
			// dynamic key. The container itself has no useful default, so recurse on a zero T.
			collect(sec, comments, joinKey(displayKey, dynamicKey(ft)), enumPath, section, et, reflect.New(et).Elem())
			continue
		}

		permitted := "n/a"
		if vals, ok := configstate.PermittedValuesFor(enumPath); ok {
			permitted = joinEnum(vals)
		}
		fc := comments[st.Name()][field.Name]
		purpose := purposeText(fc.doc, field.Name)
		defaultStr := formatDefault(fv)
		sec.Fields = append(sec.Fields, FieldRecord{
			TOMLPath: enumPath, DisplayKey: displayKey, Section: section,
			Struct: st.Name(), GoField: field.Name,
			File: fc.file, Line: fc.line, HasDoc: fc.doc != "",
			Purpose:    purpose,
			TypeStr:    typeString(ft),
			DefaultStr: defaultStr,
			Permitted:  permitted,
			DefaultIsAuto: selfknowledge.DefaultIsAutoSentinel(
				defaultStr, purpose, hasEffectiveResolver(st, field.Name)),
		})
	}
}

// elemStruct returns the config-struct element type behind a map/slice/pointer field, or nil if
// the field is not a container of config structs.
func elemStruct(ft reflect.Type) reflect.Type {
	// Unwrap NESTED container layers, not just one: a []*T or map[string]*T field is still a
	// container of config structs, and stopping after a single layer would render it as an opaque
	// leaf, silently dropping T's fields from both the doc and the completeness lint.
	const maxDepth = 8 // guards a pathological/recursive type
	unwrapped := false
	for i := 0; i < maxDepth; i++ {
		switch ft.Kind() {
		case reflect.Map, reflect.Slice, reflect.Pointer:
			ft = ft.Elem()
			unwrapped = true
		default:
			// Require at least one container layer: a PLAIN config struct is handled by the
			// caller's own struct branch, and returning it here would mean "container element"
			// for something that is not in a container.
			if unwrapped && ft.Kind() == reflect.Struct && !isLeafStruct(ft) {
				return ft
			}
			return nil
		}
	}
	return nil
}

// dynamicKey is the key segment shown for a container's entries.
func dynamicKey(ft reflect.Type) string {
	switch ft.Kind() {
	case reflect.Map:
		return "<name>"
	case reflect.Slice:
		return "[]"
	default: // pointer: the field itself is the table, no extra segment
		return ""
	}
}

func dynamicSuffix(ft reflect.Type) string {
	if k := dynamicKey(ft); k != "" {
		return "." + k
	}
	return ""
}

// fieldValue returns sv's i-th field, or an invalid Value when sv itself is invalid/nil.
func fieldValue(sv reflect.Value, i int) reflect.Value {
	if !sv.IsValid() || sv.Kind() != reflect.Struct {
		return reflect.Value{}
	}
	return sv.Field(i)
}

// collectFieldRecords flattens the walk to the field manifest used by -fields-json.
func collectFieldRecords(coreDir string) ([]FieldRecord, error) {
	sections, err := walkConfig(coreDir)
	if err != nil {
		return nil, err
	}
	var recs []FieldRecord
	for _, s := range sections {
		recs = append(recs, s.Fields...)
	}
	return recs, nil
}

// hasEffectiveResolver reports whether the declaring type exposes an Effective* method for this
// field, which is how MechanicConfig and ListenConfig express the `0 = auto` convention structurally
// rather than in prose.
//
// Prefix match rather than exact Effective<FieldName>, because the resolvers drop a unit suffix the
// field carries: DiskCaptureStrayMaxAgeHours is resolved by EffectiveDiskCaptureStrayMaxAge, and
// DiskOrphanProfileMinIdleHours by EffectiveDiskOrphanProfileMinIdle. Requiring an exact match would
// miss both, which is the half of the signal prose does not cover.
func hasEffectiveResolver(st reflect.Type, fieldName string) bool {
	for _, t := range []reflect.Type{st, reflect.PointerTo(st)} {
		for i := 0; i < t.NumMethod(); i++ {
			name := t.Method(i).Name
			if !strings.HasPrefix(name, "Effective") {
				continue
			}
			if strings.HasPrefix(fieldName, strings.TrimPrefix(name, "Effective")) {
				return true
			}
		}
	}
	return false
}
