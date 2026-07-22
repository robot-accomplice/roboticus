package main

import (
	"fmt"
	"os"
	"reflect"
	"strings"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
)

// generate produces the full CONFIG.md text from source: reflection over core.DefaultConfig()
// enumerates every section + field and its default; go/ast (coreDir) supplies each field's doc
// comment + source anchor; the configstate enum registry supplies permitted values. Enumeration
// is STRUCTURAL — every field of core.Config appears — so the doc cannot be incomplete (#325).
func generate(coreDir string) (string, error) {
	comments, err := harvestComments(coreDir)
	if err != nil {
		return "", err
	}
	// Symbolize machine-specific path prefixes so generation is DETERMINISTIC across machines/users
	// (a raw $HOME baked into the committed + go:embed'd doc would leak the builder's path and break
	// the drift gate). DefaultConfig() derives path defaults from these. Order matters: dataDir first
	// (it is under home), then home.
	symbolDataDir = core.ConfigDir()
	if h, err := os.UserHomeDir(); err == nil {
		symbolHome = h
	}

	cfg := core.DefaultConfig()
	t := reflect.TypeOf(cfg)
	v := reflect.ValueOf(cfg)

	var b strings.Builder
	b.WriteString(docHeader)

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
			writeSection(&b, tag, ft, v.Field(i), comments)
		case ft.Kind() == reflect.Map && ft.Elem().Kind() == reflect.Struct && !isLeafStruct(ft.Elem()):
			// Top-level map of config structs (e.g. providers = map[string]ProviderConfig).
			// Document the VALUE struct's fields under the dynamic <name> key, exactly as nested
			// map-of-struct fields are handled -- otherwise the whole providers.<name>.* surface
			// would be undocumented, which #325's completeness bar forbids.
			writeMapSection(&b, tag, ft.Elem(), comments)
		default:
			// Scalar/slice top-level field (ProvidersFile, DisabledBundledProviders).
			anchor := comments["Config"][field.Name]
			b.WriteString(fmt.Sprintf("## `%s`%s\n\n", tag, anchorSuffix(anchor)))
			b.WriteString(fmt.Sprintf("- Type: `%s`; Default: %s. %s\n\n",
				typeString(ft), formatDefault(v.Field(i)), purposeText(anchor.doc, field.Name)))
		}
	}
	return b.String(), nil
}

// writeSection emits a section header + a field table for a struct-typed section. Nested structs
// are flattened with dotted TOML keys (e.g. `routing.mode`) so one table covers the section.
func writeSection(b *strings.Builder, sectionTag string, st reflect.Type, sv reflect.Value, comments structComments) {
	anchor := comments[st.Name()][""]
	b.WriteString(fmt.Sprintf("## `[%s]` — %s%s\n\n", sectionTag, st.Name(), anchorSuffix(anchor)))
	b.WriteString("| Key | Type | Default | Permitted | Purpose | Source |\n|---|---|---|---|---|---|\n")
	// displayPrefix is what the reader sees (may carry a <name> for map keys); enumPrefix is the
	// dotted path used for the enum-registry lookup (the registry keys map fields WITHOUT the
	// dynamic <name>, e.g. "models.policy.state").
	writeFields(b, "", sectionTag, st, sv, comments)
	b.WriteString("\n")
}

// writeMapSection documents a top-level map-of-config-structs (providers) by rendering the VALUE
// struct's fields under the dynamic <name> table key. There is no default instance for a map
// value, so defaults render from the type's zero value.
func writeMapSection(b *strings.Builder, sectionTag string, st reflect.Type, comments structComments) {
	anchor := comments[st.Name()][""]
	b.WriteString(fmt.Sprintf("## `[%s.<name>]` — %s%s\n\n", sectionTag, st.Name(), anchorSuffix(anchor)))
	b.WriteString("| Key | Type | Default | Permitted | Purpose | Source |\n|---|---|---|---|---|---|\n")
	writeFields(b, "", sectionTag, st, reflect.New(st).Elem(), comments)
	b.WriteString("\n")
}

// writeFields recursively emits table rows. displayPrefix is the reader-facing dotted key prefix
// within the section (empty at the top); enumPrefix is the section-rooted path for enum lookup
// (e.g. "agent" -> "agent.composition_policy"). They diverge only across a dynamic map key, where
// the display gets a "<name>" segment the enum path omits.
func writeFields(b *strings.Builder, displayPrefix, enumPrefix string, st reflect.Type, sv reflect.Value, comments structComments) {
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
		fv := sv.Field(i)
		ft := field.Type

		// Nested config struct: flatten with dotted keys.
		if ft.Kind() == reflect.Struct && !isLeafStruct(ft) {
			writeFields(b, displayKey, enumPath, ft, fv, comments)
			continue
		}
		// Map of config structs (e.g. models.policy = map[string]ModelPolicyConfig): document the
		// VALUE struct's fields under a "<name>" dynamic key; the enum path omits the <name>.
		if ft.Kind() == reflect.Map && ft.Elem().Kind() == reflect.Struct && !isLeafStruct(ft.Elem()) {
			zero := reflect.New(ft.Elem()).Elem()
			writeFields(b, joinKey(displayKey, "<name>"), enumPath, ft.Elem(), zero, comments)
			continue
		}

		permitted := "—"
		if vals, ok := configstate.PermittedValuesFor(enumPath); ok {
			permitted = strings.Join(vals, " \\| ")
		}
		anchor := comments[st.Name()][field.Name]
		b.WriteString(fmt.Sprintf("| `%s` | %s | %s | %s | %s | %s |\n",
			displayKey, typeString(ft), formatDefault(fv), permitted, cellOr(purposeText(anchor.doc, field.Name), "—"), sourceCell(anchor)))
	}
}

func joinKey(prefix, tag string) string {
	if prefix == "" {
		return tag
	}
	return prefix + "." + tag
}

func tomlTag(f reflect.StructField) string {
	tag := f.Tag.Get("toml")
	if idx := strings.IndexByte(tag, ','); idx >= 0 {
		tag = tag[:idx]
	}
	return strings.TrimSpace(tag)
}

func typeString(t reflect.Type) string {
	// Trim the internal package qualifier for readability (core.FooConfig -> FooConfig).
	s := t.String()
	return strings.TrimPrefix(s, "core.")
}

// symbolDataDir / symbolHome are the machine-specific prefixes replaced with <dataDir> / <home> in
// string path defaults, set once by generate(), so the generated doc is byte-identical everywhere.
var symbolDataDir, symbolHome string

func symbolizePath(s string) string {
	if symbolDataDir != "" && strings.HasPrefix(s, symbolDataDir) {
		return "<dataDir>" + s[len(symbolDataDir):]
	}
	if symbolHome != "" && strings.HasPrefix(s, symbolHome) {
		return "<home>" + s[len(symbolHome):]
	}
	return s
}

func formatDefault(v reflect.Value) string {
	switch v.Kind() {
	case reflect.String:
		if v.String() == "" {
			return "`unset`"
		}
		return fmt.Sprintf("`%q`", symbolizePath(v.String()))
	case reflect.Bool:
		return fmt.Sprintf("`%t`", v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprintf("`%d`", v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return fmt.Sprintf("`%d`", v.Uint())
	case reflect.Float32, reflect.Float64:
		return fmt.Sprintf("`%g`", v.Float())
	case reflect.Slice, reflect.Map:
		if v.Len() == 0 {
			return "`[]`"
		}
		return fmt.Sprintf("`%d entries`", v.Len())
	case reflect.Ptr:
		if v.IsNil() {
			return "`unset`"
		}
		return formatDefault(v.Elem())
	default:
		return "—"
	}
}

// isLeafStruct reports whether a struct type should be rendered as a single value rather than
// recursed into (time.Time and other opaque value types). Config's own nested config structs are
// NOT leaves — they flatten. Heuristic: a struct from outside internal/core is opaque.
func isLeafStruct(t reflect.Type) bool {
	return t.PkgPath() != "roboticus/internal/core"
}

func anchorSuffix(fc fieldComment) string {
	if fc.file == "" {
		return ""
	}
	return fmt.Sprintf(" (`%s:%d`)", fc.file, fc.line)
}

func sourceCell(fc fieldComment) string {
	if fc.file == "" {
		return "—"
	}
	return fmt.Sprintf("`%s:%d`", fc.file, fc.line)
}

// purposeText renders a field's doc-comment for the Purpose cell. Comments stay idiomatic Go
// doc-comments (they start with the Go field name, per go vet/golint), but the Key column already
// shows the field, so a leading "<FieldName> is/are [the|a|an] " is redundant in the table and is
// stripped here (not in the source comments). Swarm tick-2 finding F-1.
func purposeText(doc, goFieldName string) string {
	s := strings.TrimSpace(doc)
	for _, verb := range []string{" is ", " are "} {
		prefix := goFieldName + verb
		if !strings.HasPrefix(s, prefix) {
			continue
		}
		rest := s[len(prefix):]
		for _, art := range []string{"the ", "a ", "an "} {
			if strings.HasPrefix(rest, art) {
				rest = rest[len(art):]
				break
			}
		}
		if rest != "" {
			rest = strings.ToUpper(rest[:1]) + rest[1:]
		}
		return rest
	}
	return s
}

func cellOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

const docHeader = "# Roboticus Configuration Reference\n\n" +
	"GENERATED from the Go config structs in `internal/core` by `cmd/gen-config-doc` " +
	"(`just gen-config-doc`). Do not edit by hand — edit the field doc-comments and regenerate. " +
	"Enumeration is structural, so every `core.Config` field appears here. (Once this doc is cut " +
	"over to generated output, a byte-diff drift test fails the build on any un-regenerated change.)\n\n" +
	"The TOML path is each field's `toml:` tag; nested structs flatten with dotted keys. " +
	"Sections appear in top-level `Config` struct order. Defaults are from `DefaultConfig()`; " +
	"permitted values come from the config enum registry; the Source column anchors each field to " +
	"its declaration.\n\n---\n\n"
