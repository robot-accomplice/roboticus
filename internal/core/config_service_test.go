package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyConfigPatch_UnsafeFailOpenRequiresConfirmation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	writeDefaultConfigForServiceTest(t)

	patch := map[string]any{
		"security": map[string]any{
			"filesystem": map[string]any{
				"deny_on_empty_allowlist": false,
			},
		},
	}

	_, err := ApplyConfigPatch(context.Background(), nil, patch)
	var unsafeErr *UnsafeConfigChangeError
	if !errors.As(err, &unsafeErr) {
		t.Fatalf("err = %v, want UnsafeConfigChangeError", err)
	}
	if len(unsafeErr.Warnings) == 0 || !strings.Contains(unsafeErr.Warnings[0], "deny_on_empty_allowlist=false") {
		t.Fatalf("warnings = %#v, want fail-open warning", unsafeErr.Warnings)
	}

	path, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true})
	if err != nil {
		t.Fatalf("confirmed patch: %v", err)
	}
	loaded, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load confirmed config: %v", err)
	}
	if loaded.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatal("deny_on_empty_allowlist = true, want confirmed fail-open false")
	}
}

func TestApplyConfigPatch_LegacyFailOpenPathRequiresConfirmationAndMapsToFilesystem(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	writeDefaultConfigForServiceTest(t)

	patch := map[string]any{
		"security": map[string]any{
			"deny_on_empty_allowlist": false,
		},
	}

	_, err := ApplyConfigPatch(context.Background(), nil, patch)
	var unsafeErr *UnsafeConfigChangeError
	if !errors.As(err, &unsafeErr) {
		t.Fatalf("err = %v, want UnsafeConfigChangeError", err)
	}

	path, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true})
	if err != nil {
		t.Fatalf("confirmed legacy patch: %v", err)
	}
	loaded, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load confirmed config: %v", err)
	}
	if loaded.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatal("legacy deny_on_empty_allowlist did not map to security.filesystem")
	}
}

func TestApplyConfigSectionRejectsUnknownSection(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	writeDefaultConfigForServiceTest(t)

	_, err := ApplyConfigSection(context.Background(), nil, "unknown_section", map[string]any{}, ConfigPatchOptions{})
	var sectionErr *InvalidConfigSectionError
	if !errors.As(err, &sectionErr) {
		t.Fatalf("err = %v, want InvalidConfigSectionError", err)
	}
	if sectionErr.Section != "unknown_section" {
		t.Fatalf("section = %q, want unknown_section", sectionErr.Section)
	}
}

func TestWriteConfigRaw_UnsafeFailOpenRequiresConfirmation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	raw := []byte("[security.filesystem]\ndeny_on_empty_allowlist = false\n")
	_, err := WriteConfigRaw(raw)
	var unsafeErr *UnsafeConfigChangeError
	if !errors.As(err, &unsafeErr) {
		t.Fatalf("err = %v, want UnsafeConfigChangeError", err)
	}

	path, err := WriteConfigRawWithOptions(raw, ConfigPatchOptions{ConfirmUnsafe: true})
	if err != nil {
		t.Fatalf("confirmed raw write: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("confirmed raw config not written: %v", err)
	}
}

func writeDefaultConfigForServiceTest(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(ConfigDir(), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	data, err := MarshalTOML(ptr(DefaultConfig()))
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ConfigDir(), "roboticus.toml"), data, 0o644); err != nil {
		t.Fatalf("write default config: %v", err)
	}
}

func ptr[T any](v T) *T {
	return &v
}
