package appstate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const stakeholderSchema = `
kind = "stakeholder"
description = "A person the project reports to or consults (PM-R34)"
statuses = ["active", "inactive"]

[[fields]]
name = "name"
type = "string"
required = true
description = "Full name"

[[fields]]
name = "roles"
type = "list"
required = true
description = "Roles the person holds on this project"
`

// writeAppWithSchemas writes the fixture app plus a schema dir holding the given files.
func writeAppWithSchemas(t *testing.T, files map[string]string) string {
	t.Helper()
	src := t.TempDir()
	writeFixtureApp(t, src)
	if err := os.MkdirAll(filepath.Join(src, SchemaDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, SchemaDirName, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

// TestInstallFromDir_InstallsRecordSchemas is the KOP-333 contract: an app declares the
// record kinds it writes, and the operator can read that declaration back out of the
// installed profile. A kind the operator never saw at install time is the thing this
// prevents: it would leave no way to know what the agent stores, and no way to refuse it.
func TestInstallFromDir_InstallsRecordSchemas(t *testing.T) {
	src := writeAppWithSchemas(t, map[string]string{"stakeholder.toml": stakeholderSchema})
	profilesRoot := filepath.Join(t.TempDir(), "profiles")

	res, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if res.SchemasCount != 1 {
		t.Fatalf("SchemasCount = %d, want 1", res.SchemasCount)
	}

	schema, err := LoadRecordSchema(filepath.Join(res.ProfileDir, SchemaDirName, "stakeholder.toml"))
	if err != nil {
		t.Fatalf("read installed schema: %v", err)
	}
	if schema.Kind != "stakeholder" {
		t.Errorf("kind = %q, want stakeholder", schema.Kind)
	}
	if len(schema.Fields) != 2 || schema.Fields[0].Name != "name" || schema.Fields[1].Type != "list" {
		t.Errorf("fields not round-tripped: %+v", schema.Fields)
	}
	if !schema.Fields[0].Required {
		t.Error("required flag lost on the name field")
	}
}

// TestInstallFromDir_RejectsBadRecordSchema proves a malformed schema fails the INSTALL.
// The operator must find out while installing, not when the agent first writes a record.
func TestInstallFromDir_RejectsBadRecordSchema(t *testing.T) {
	cases := map[string]string{
		"unknown field type": "kind = \"thing\"\ndescription = \"d\"\nstatuses = [\"a\"]\n[[fields]]\nname = \"f\"\ntype = \"blob\"\n",
		"no fields":          "kind = \"thing\"\ndescription = \"d\"\nstatuses = [\"a\"]\n",
		"no statuses":        "kind = \"thing\"\ndescription = \"d\"\n[[fields]]\nname = \"f\"\ntype = \"string\"\n",
		"kind with a space":  "kind = \"two words\"\ndescription = \"d\"\nstatuses = [\"a\"]\n[[fields]]\nname = \"f\"\ntype = \"string\"\n",
		"secret field type":  "kind = \"thing\"\ndescription = \"d\"\nstatuses = [\"a\"]\n[[fields]]\nname = \"f\"\ntype = \"secret\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			src := writeAppWithSchemas(t, map[string]string{"bad.toml": body})
			_, err := InstallFromDir(context.Background(), InstallOptions{
				SourceDir: src, ProfilesRoot: filepath.Join(t.TempDir(), "profiles")})
			if err == nil {
				t.Fatal("expected the install to fail")
			}
			if !strings.Contains(err.Error(), "bad.toml") {
				t.Errorf("error does not name the file: %v", err)
			}
		})
	}
}

// TestInstallFromDir_RejectsDuplicateRecordKind: two files may not declare one kind.
// Which file wins would decide what the operator is shown, and the answer is file order.
func TestInstallFromDir_RejectsDuplicateRecordKind(t *testing.T) {
	src := writeAppWithSchemas(t, map[string]string{
		"a.toml": stakeholderSchema,
		"b.toml": stakeholderSchema,
	})
	_, err := InstallFromDir(context.Background(), InstallOptions{
		SourceDir: src, ProfilesRoot: filepath.Join(t.TempDir(), "profiles")})
	if err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Fatalf("err = %v, want a duplicate-kind rejection", err)
	}
}

// TestInstallFromDir_NoSchemaDirIsFine: schema/ is optional. Four of the five shipped apps
// ship none, and an app that writes no records must still install.
func TestInstallFromDir_NoSchemaDirIsFine(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	res, err := InstallFromDir(context.Background(), InstallOptions{
		SourceDir: src, ProfilesRoot: filepath.Join(t.TempDir(), "profiles")})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if res.SchemasCount != 0 {
		t.Errorf("SchemasCount = %d, want 0", res.SchemasCount)
	}
}

// pmManifest is the shape KOP-340 requires of the project manager package: the app declares the
// one project it manages as a setting, so the operator sets it at install time.
const pmManifest = `
[package]
name = "project-manager"
version = "0.1.0"
description = "fixture pm"
[profile]
agent_name = "Fixture Agent"
agent_id = "fixture"
default_theme = "fixture-theme"

[[settings]]
key = "project.id"
type = "string"
description = "Identifier of the one project this install manages (PM-R51)"
feature = "planning"
`

// TestInstallFromDir_ReadsBackPMInputs is KOP-340 item 3: after the install, a check on the
// profile reads back BOTH inputs. The stakeholder list and the project binding are declared in
// two different places (a record schema and a setting), so one of them reading back is not
// evidence that the other did.
func TestInstallFromDir_ReadsBackPMInputs(t *testing.T) {
	src := writeAppWithSchemas(t, map[string]string{"stakeholder.toml": stakeholderSchema})
	if err := os.WriteFile(filepath.Join(src, "manifest.toml"), []byte(pmManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := InstallFromDir(context.Background(), InstallOptions{
		SourceDir: src, ProfilesRoot: filepath.Join(t.TempDir(), "profiles")})
	if err != nil {
		t.Fatalf("install: %v", err)
	}

	m, err := ReadManifest(filepath.Join(res.ProfileDir, InstalledManifestName))
	if err != nil {
		t.Fatalf("read installed manifest: %v", err)
	}
	if len(m.Settings) != 1 || m.Settings[0].Key != "project.id" {
		t.Fatalf("project binding not declared in the installed profile: %+v", m.Settings)
	}
	// The binding gates planning. An install that never sets it must not plan, so the setting
	// belongs to a feature rather than standing on its own.
	if m.Settings[0].Feature == "" {
		t.Error("project.id declares no feature, so nothing refuses to run unbound")
	}

	schema, err := LoadRecordSchema(filepath.Join(res.ProfileDir, SchemaDirName, "stakeholder.toml"))
	if err != nil {
		t.Fatalf("read installed stakeholder schema: %v", err)
	}
	if schema.Kind != "stakeholder" {
		t.Errorf("kind = %q, want stakeholder", schema.Kind)
	}
}
