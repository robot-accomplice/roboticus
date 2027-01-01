package appstate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
)

// writeSubagentManifest writes one subagent TOML into a fresh subagents dir and returns the dir.
func writeSubagentManifest(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "scoped.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func onlyKnownTools(known ...string) func(string) error {
	return func(name string) error {
		for _, k := range known {
			if k == name {
				return nil
			}
		}
		return errors.New("not a registered tool")
	}
}

const scopedManifestHead = "[subagent]\nname = \"scoped\"\nmodel = \"m\"\nrole = \"subagent\"\n"

// A manifest naming a tool that does not exist fails to load, and the error names the file and
// the tool so the author can fix it.
func TestInstallSubagents_UnknownToolNameIsALoadError(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	dir := writeSubagentManifest(t, scopedManifestHead+"allowed_tools = [\"read_file\", \"mail_sned\"]\n")

	_, err = installSubagents(context.Background(), store, dir, onlyKnownTools("read_file", "mail_send"))
	if err == nil {
		t.Fatal("an unknown tool name must fail the load")
	}
	if !strings.Contains(err.Error(), "scoped.toml") || !strings.Contains(err.Error(), "mail_sned") {
		t.Errorf("error %q must name the file and the unknown tool", err)
	}
	if spec, _ := db.NewSubagentCompositionRepository(store).GetByName(context.Background(), "scoped"); spec != nil {
		t.Error("a rejected manifest must leave nothing installed")
	}
}

// Known names load, and the list reaches the stored spec.
func TestInstallSubagents_KnownToolNamesLoadAndPersist(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	dir := writeSubagentManifest(t, scopedManifestHead+"allowed_tools = [\"read_file\"]\n")

	if _, err := installSubagents(context.Background(), store, dir, onlyKnownTools("read_file")); err != nil {
		t.Fatalf("install: %v", err)
	}
	spec, err := db.NewSubagentCompositionRepository(store).GetByName(context.Background(), "scoped")
	if err != nil || spec == nil {
		t.Fatalf("GetByName: %v %v", spec, err)
	}
	if len(spec.AllowedTools) != 1 || spec.AllowedTools[0] != "read_file" {
		t.Errorf("AllowedTools = %v, want [read_file]", spec.AllowedTools)
	}
}

// Fail closed: with no validator, a manifest that sets allowed_tools is rejected; the same
// manifest without allowed_tools loads and stays unscoped (nil).
func TestInstallSubagents_NilValidatorFailsClosedOnlyWhenListSet(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	withList := writeSubagentManifest(t, scopedManifestHead+"allowed_tools = [\"read_file\"]\n")
	if _, err := installSubagents(ctx, store, withList, nil); !errors.Is(err, db.ErrNoToolNameValidator) {
		t.Fatalf("err = %v, want ErrNoToolNameValidator", err)
	}

	without := writeSubagentManifest(t, scopedManifestHead)
	if _, err := installSubagents(ctx, store, without, nil); err != nil {
		t.Fatalf("manifest without allowed_tools must load with a nil validator: %v", err)
	}
	spec, _ := db.NewSubagentCompositionRepository(store).GetByName(ctx, "scoped")
	if spec == nil || spec.AllowedTools != nil {
		t.Fatalf("spec = %+v, want AllowedTools nil (unscoped)", spec)
	}
}

// TOML distinguishes an absent key (nil, unscoped) from an explicit empty array (set, no tools).
func TestInstallSubagents_EmptyArrayIsSetNotUnset(t *testing.T) {
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	dir := writeSubagentManifest(t, scopedManifestHead+"allowed_tools = []\n")
	if _, err := installSubagents(context.Background(), store, dir, onlyKnownTools()); err != nil {
		t.Fatalf("install: %v", err)
	}
	spec, _ := db.NewSubagentCompositionRepository(store).GetByName(context.Background(), "scoped")
	if spec == nil || spec.AllowedTools == nil || len(spec.AllowedTools) != 0 {
		t.Fatalf("AllowedTools = %#v, want non-nil empty", spec.AllowedTools)
	}
}
