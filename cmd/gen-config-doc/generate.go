package main

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"

	"roboticus/internal/selfknowledge"
	"roboticus/internal/textutil"
)

// generate renders docs/CONFIG.md from the single config walk (records.go). Reflection over
// core.DefaultConfig() enumerates every section and field with its default; go/ast supplies each
// field's doc comment and source anchor; the configstate enum registry supplies permitted values.
// Enumeration is STRUCTURAL , nested structs, and the element types of map/slice/pointer-of-struct
// fields, are all recursed, so no config subtree is left undocumented (KOP-92 (#325)).
func generate(coreDir string) (string, error) {
	sections, err := walkConfig(coreDir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(docHeader)
	for _, sec := range sections {
		if sec.Scalar != nil {
			fmt.Fprintf(&b, "## `%s`%s\n\n", sec.Tag, anchorSuffix(sec.Anchor))
			fmt.Fprintf(&b, "- Type: `%s`; Default: %s. %s\n\n",
				sec.Scalar.TypeStr, sec.Scalar.DefaultStr, sec.Scalar.Purpose)
			continue
		}
		fmt.Fprintf(&b, "## `[%s%s]`: %s%s\n\n", sec.Tag, sec.KeySuffix, sec.Struct, anchorSuffix(sec.Anchor))
		if sec.Note != "" {
			b.WriteString(sec.Note + "\n\n")
		}
		b.WriteString("| Key | Type | Default | Permitted | Purpose | Source |\n|---|---|---|---|---|---|\n")
		for _, f := range sec.Fields {
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n",
				f.DisplayKey, f.TypeStr, f.DefaultStr, f.Permitted,
				cellOr(f.Purpose, selfknowledge.NoPermittedRendering), sourceCellOf(f.File, f.Line))
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

func tomlTag(f reflect.StructField) string {
	tag := f.Tag.Get("toml")
	if idx := strings.IndexByte(tag, ','); idx >= 0 {
		tag = tag[:idx]
	}
	return strings.TrimSpace(tag)
}

func typeString(t reflect.Type) string {
	return strings.TrimPrefix(t.String(), "core.")
}

// symbolDataDir / symbolHome are the machine-specific prefixes replaced with <dataDir> / <home> in
// string path defaults, set once by walkConfig, so generated output is byte-identical everywhere.
var symbolDataDir, symbolHome string

func symbolizePath(s string) string {
	// The suffix after a symbolized prefix keeps the host's path separator, but the committed doc
	// uses "/" everywhere. Left alone, generation differs per OS: the drift gate fails on Windows
	// and a regeneration there churns CONFIG.md with backslashes. filepath.ToSlash is a no-op
	// where the separator already is "/".
	if symbolDataDir != "" && strings.HasPrefix(s, symbolDataDir) {
		return "<dataDir>" + filepath.ToSlash(s[len(symbolDataDir):])
	}
	if symbolHome != "" && strings.HasPrefix(s, symbolHome) {
		return "<home>" + filepath.ToSlash(s[len(symbolHome):])
	}
	return s
}

// maxRenderedListEntries bounds a rendered list default. Real config lists are short (3 to 8);
// past this the manifest would bloat and a reader would skim rather than read it.
const maxRenderedListEntries = 12

// formatListEntry renders one element of a list default, quoting strings so an enum of words reads
// as values rather than prose.
func formatListEntry(v reflect.Value) string {
	if v.Kind() == reflect.String {
		return fmt.Sprintf("%q", symbolizePath(v.String()))
	}
	return fmt.Sprintf("%v", v.Interface())
}

func formatDefault(v reflect.Value) string {
	if !v.IsValid() {
		return "`" + selfknowledge.NoDefaultRendering + "`"
	}
	switch v.Kind() {
	case reflect.String:
		if v.String() == "" {
			return "`" + selfknowledge.NoDefaultRendering + "`"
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
	case reflect.Slice:
		if v.Len() == 0 {
			return "`[]`"
		}
		// The real values, never a count. "3 entries" is a SUMMARY, and the grader states the
		// default as an authoritative fact the answer must not contradict: a model that correctly
		// enumerated agency.allowed_action_classes was failed for "contradicting" the string
		// "3 entries", which is not a value and cannot be contradicted (KOP-160 (#397)). Beyond the cap the
		// field renders as unauthored, because a TRUNCATED list stated as authoritative is the
		// same defect wearing a longer coat.
		if v.Len() > maxRenderedListEntries {
			return "`" + selfknowledge.NoDefaultRendering + "`"
		}
		parts := make([]string, 0, v.Len())
		for i := 0; i < v.Len(); i++ {
			parts = append(parts, formatListEntry(v.Index(i)))
		}
		return "`[" + strings.Join(parts, ", ") + "]`"
	case reflect.Map:
		if v.Len() == 0 {
			return "`[]`"
		}
		// Map ordering is not stable across runs, and an unstable default would make the release
		// gate nondeterministic (KOP-156 (#393)). Unauthored is the honest rendering.
		return "`" + selfknowledge.NoDefaultRendering + "`"
	case reflect.Pointer:
		if v.IsNil() {
			return "`" + selfknowledge.NoDefaultRendering + "`"
		}
		return formatDefault(v.Elem())
	default:
		return selfknowledge.NoPermittedRendering
	}
}

// isLeafStruct reports whether a struct type is rendered as one opaque value rather than recursed
// into. Config's own nested structs flatten; a struct from outside internal/core (time.Time, etc.)
// is opaque.
func isLeafStruct(t reflect.Type) bool {
	return t.PkgPath() != "roboticus/internal/core"
}

func anchorSuffix(fc fieldComment) string {
	if fc.file == "" {
		return ""
	}
	return fmt.Sprintf(" (`%s:%d`)", fc.file, fc.line)
}

func sourceCellOf(file string, line int) string {
	if file == "" {
		return selfknowledge.NoPermittedRendering
	}
	return fmt.Sprintf("`%s:%d`", file, line)
}

// purposeText renders a field's doc-comment for the Purpose cell. Comments stay idiomatic Go
// doc-comments (they start with the Go field name, per go vet/golint), but the Key column already
// shows the field, so a leading "<FieldName> is/are [the|a|an] " is redundant in the table and is
// stripped here (not in the source comments).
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
			rest = textutil.UpperFirst(rest)
		}
		return rest
	}
	// General case: a comment that leads with the field name in any other form (e.g. the
	// conjugated "Enabled enables X") is still redundant with the Key column, so drop the
	// leading name and capitalize what follows.
	if strings.HasPrefix(s, goFieldName+" ") {
		rest := strings.TrimSpace(s[len(goFieldName):])
		if rest != "" {
			return textutil.UpperFirst(rest)
		}
	}
	return s
}

func joinEnum(vals []string) string { return strings.Join(vals, " \\| ") }

func joinKey(prefix, tag string) string {
	if prefix == "" {
		return tag
	}
	if tag == "" {
		return prefix
	}
	// A slice marker binds directly to its field (servers[] , not servers.[]), matching TOML
	// array-of-tables notation.
	if tag == "[]" {
		return prefix + tag
	}
	return prefix + "." + tag
}

func cellOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

const docHeader = "# Roboticus Configuration Reference\n\n" +
	"GENERATED from the Go config structs in `internal/core` by `cmd/gen-config-doc` " +
	"(`just gen-config-doc`). Do not edit by hand (edit the field doc-comments and regenerate). " +
	"Enumeration is structural: every `core.Config` field appears here, including the element types " +
	"of map, slice, and pointer-of-struct fields. (Once this doc is cut over to generated output, a " +
	"byte-diff drift test fails the build on any un-regenerated change.)\n\n" +
	"The TOML path is each field's `toml:` tag; nested structs flatten with dotted keys, dynamic map " +
	"entries show as `<name>` and slice entries as `[]`. Sections appear in top-level `Config` struct " +
	"order. Defaults are from `DefaultConfig()`; permitted values come from the config enum registry; " +
	"the Source column anchors each field to its declaration.\n\n---\n\n"
