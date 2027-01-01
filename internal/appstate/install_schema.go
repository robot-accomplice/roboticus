// Code organization: part of package appstate, split from install.go (~500-line cap).
package appstate

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// SchemaDirName is the app package directory that holds record schemas, and the
// profile directory they are installed to. One file per record kind.
const SchemaDirName = "schema"

// recordFieldTypes are the field types a record schema may declare. The set is
// deliberately the same scalar set app settings allow, minus "secret": a record
// is durable app data that a person reads back, and a secret belongs in the
// keystore, not in app_records.body.
var recordFieldTypes = map[string]bool{
	"string": true,
	"int":    true,
	"bool":   true,
	"list":   true,
}

// recordKindPattern is the allowed form of a record kind. It becomes app_records.kind,
// which an operator reads and a query filters on, so keep it to lower-case words.
var recordKindPattern = regexp.MustCompile(`^[a-z0-9_]+$`)

// RecordField is one declared field of a record kind.
type RecordField struct {
	Name        string `toml:"name"`
	Type        string `toml:"type"`
	Required    bool   `toml:"required"`
	Description string `toml:"description"`
}

// RecordSchema declares one record kind an app writes to app_records (KOP-333).
// The package ships it; the installer validates it and copies it into the profile.
//
// It is declared, not inferred. An app that writes a record kind the operator never
// saw at install time gives the operator no way to know what the agent is storing,
// and no way to refuse it before the agent runs.
type RecordSchema struct {
	Kind        string        `toml:"kind"`
	Description string        `toml:"description"`
	Statuses    []string      `toml:"statuses"`
	Fields      []RecordField `toml:"fields"`
}

// installSchemas validates every schema/<kind>.toml in the package and copies the
// validated files into the profile's own schema dir. A bad schema fails the install:
// the operator finds out while installing, not when the agent first writes a record.
func installSchemas(srcRoot *os.Root, schemaDst string) (int, error) {
	schemaRoot, err := srcRoot.OpenRoot(SchemaDirName)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read schema dir: %w", err)
	}
	defer func() { _ = schemaRoot.Close() }()
	entries, err := fs.ReadDir(schemaRoot.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("read schema dir: %w", err)
	}
	seen := make(map[string]bool)
	count := 0
	var dstRoot *os.Root
	defer func() {
		if dstRoot != nil {
			_ = dstRoot.Close()
		}
	}()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		data, err := schemaRoot.ReadFile(e.Name())
		if err != nil {
			return count, fmt.Errorf("schema %s: read: %w", e.Name(), err)
		}
		schema, err := parseRecordSchema(data)
		if err != nil {
			return count, fmt.Errorf("schema %s: %w", e.Name(), err)
		}
		if seen[schema.Kind] {
			return count, fmt.Errorf("schema %s: kind %q is declared twice", e.Name(), schema.Kind)
		}
		seen[schema.Kind] = true
		if dstRoot == nil {
			if err := os.MkdirAll(schemaDst, 0o755); err != nil {
				return count, fmt.Errorf("create schema dir: %w", err)
			}
			dstRoot, err = os.OpenRoot(schemaDst)
			if err != nil {
				return count, fmt.Errorf("open schema dir: %w", err)
			}
		}
		if err := dstRoot.WriteFile(e.Name(), data, 0o644); err != nil {
			return count, fmt.Errorf("schema %s: write: %w", e.Name(), err)
		}
		count++
	}
	return count, nil
}

// LoadRecordSchema reads and validates one record schema file. It is exported so a
// caller that reads an installed profile back (a check, the CLI) parses it the same
// way the installer did, rather than carrying a second copy of the rules.
func LoadRecordSchema(path string) (RecordSchema, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return RecordSchema{}, fmt.Errorf("read: %w", err)
	}
	return parseRecordSchema(data)
}

func parseRecordSchema(data []byte) (RecordSchema, error) {
	var schema RecordSchema
	dec := toml.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&schema); err != nil {
		return schema, fmt.Errorf("parse: %w", err)
	}
	if err := schema.validate(); err != nil {
		return schema, err
	}
	return schema, nil
}

func (s RecordSchema) validate() error {
	if !recordKindPattern.MatchString(s.Kind) {
		return fmt.Errorf("kind %q must match %s", s.Kind, recordKindPattern)
	}
	if strings.TrimSpace(s.Description) == "" {
		return fmt.Errorf("kind %q: description is required", s.Kind)
	}
	if len(s.Statuses) == 0 {
		return fmt.Errorf("kind %q: at least one status is required", s.Kind)
	}
	if len(s.Fields) == 0 {
		return fmt.Errorf("kind %q: at least one field is required", s.Kind)
	}
	seen := make(map[string]bool, len(s.Fields))
	for _, f := range s.Fields {
		if !recordKindPattern.MatchString(f.Name) {
			return fmt.Errorf("kind %q: field name %q must match %s", s.Kind, f.Name, recordKindPattern)
		}
		if seen[f.Name] {
			return fmt.Errorf("kind %q: field %q is declared twice", s.Kind, f.Name)
		}
		seen[f.Name] = true
		if !recordFieldTypes[f.Type] {
			return fmt.Errorf("kind %q: field %q has type %q, want one of string, int, bool, list", s.Kind, f.Name, f.Type)
		}
	}
	return nil
}
