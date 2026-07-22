package main

import (
	"reflect"

	"roboticus/internal/core"
)

// FieldRecord is one config field's identity + source location, keyed by its full dotted TOML
// path. It is the JOIN KEY for the one-time CONFIG.md -> doc-comment migration (#325 Task 4):
// the migration tool matches each hand-authored CONFIG.md row (by TOMLPath) to the Go field to
// enrich, using Struct/GoField/File/Line. HasDoc marks fields that already carry a comment.
type FieldRecord struct {
	TOMLPath string `json:"toml_path"` // full dotted path incl. section, e.g. "agent.composition_policy", "models.policy.<name>.state"
	Struct   string `json:"struct"`    // declaring struct type name, e.g. "AgentConfig"
	GoField  string `json:"go_field"`  // Go field name, e.g. "CompositionPolicy"
	File     string `json:"file"`      // declaration file (base name)
	Line     int    `json:"line"`      // declaration line (1-based)
	HasDoc   bool   `json:"has_doc"`   // a non-empty doc/inline comment already present
}

// collectFieldRecords walks core.Config exactly like the doc generator (same nested-struct and
// map-of-struct flattening, same enum-path semantics) and returns one record per leaf field.
func collectFieldRecords(coreDir string) ([]FieldRecord, error) {
	comments, err := harvestComments(coreDir)
	if err != nil {
		return nil, err
	}
	t := reflect.TypeOf(core.DefaultConfig())
	var recs []FieldRecord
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
			collectRecords(&recs, "", tag, ft, comments)
		case ft.Kind() == reflect.Map && ft.Elem().Kind() == reflect.Struct && !isLeafStruct(ft.Elem()):
			// Mirrors the doc generator: a top-level map of config structs documents the VALUE
			// struct's fields. Both walks must agree or the migration join loses fields.
			collectRecords(&recs, "", tag, ft.Elem(), comments)
		default:
			recs = append(recs, recordFor(tag, tag, "Config", field, comments))
		}
	}
	return recs, nil
}

func collectRecords(recs *[]FieldRecord, displayPrefix, enumPrefix string, st reflect.Type, comments structComments) {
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
		if ft.Kind() == reflect.Struct && !isLeafStruct(ft) {
			collectRecords(recs, displayKey, enumPath, ft, comments)
			continue
		}
		if ft.Kind() == reflect.Map && ft.Elem().Kind() == reflect.Struct && !isLeafStruct(ft.Elem()) {
			collectRecords(recs, joinKey(displayKey, "<name>"), enumPath, ft.Elem(), comments)
			continue
		}
		*recs = append(*recs, recordFor(enumPath, displayKey, st.Name(), field, comments))
	}
}

func recordFor(fullPath, _ string, structName string, field reflect.StructField, comments structComments) FieldRecord {
	fc := comments[structName][field.Name]
	return FieldRecord{
		TOMLPath: fullPath,
		Struct:   structName,
		GoField:  field.Name,
		File:     fc.file,
		Line:     fc.line,
		HasDoc:   fc.doc != "",
	}
}
