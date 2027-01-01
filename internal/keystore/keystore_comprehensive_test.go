package keystore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKeystore_SaveWithEmptyPath(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	_ = ks.Set("key", "val")
	err := ks.Save()
	if err == nil {
		t.Error("save with empty path should fail")
	}
}

func TestKeystore_SaveCreatesDirs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "dir", "keystore.enc")

	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "test"})
	if err != nil {
		t.Fatal(err)
	}
	_ = ks.Set("key", "val")

	if err := ks.Save(); err != nil {
		t.Fatalf("save should create intermediate dirs: %v", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Error("keystore file should exist after save")
	}
}

func TestKeystore_CountEmpty(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	if ks.Count() != 0 {
		t.Errorf("empty keystore count = %d, want 0", ks.Count())
	}
}

func TestKeystore_EnvFallback_WithSetenv(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{})
	t.Setenv("TEST_KS_ENV_KEY", "env-value")

	val, err := ks.Get("TEST_KS_ENV_KEY")
	if err != nil {
		t.Fatalf("env fallback should work: %v", err)
	}
	if val != "env-value" {
		t.Errorf("got %q, want env-value", val)
	}
}

func TestKeystore_MasterKeyFromEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc")

	t.Setenv("ROBOTICUS_MASTER_KEY", "env-master-key")

	ks, err := OpenKeystore(KeystoreConfig{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	_ = ks.Set("secret", "from-env-key")

	if err := ks.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Reload with same env key.
	ks2, err := OpenKeystore(KeystoreConfig{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	val, err := ks2.Get("secret")
	if err != nil {
		t.Fatal(err)
	}
	if val != "from-env-key" {
		t.Errorf("got %q, want from-env-key", val)
	}
}

func TestKeystore_ListSorted(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	_ = ks.Set("zebra", "z")
	_ = ks.Set("apple", "a")
	_ = ks.Set("mango", "m")

	names := ks.List()
	if len(names) != 3 {
		t.Fatalf("count = %d, want 3", len(names))
	}
	if names[0] != "apple" || names[1] != "mango" || names[2] != "zebra" {
		t.Errorf("list not sorted: %v", names)
	}
}

func TestResolveSecret_NilKeystore(t *testing.T) {
	t.Setenv("RESOLVE_TEST_KEY", "from-env")
	if got := ResolveSecret(nil, "RESOLVE_TEST_KEY"); got != "from-env" {
		t.Errorf("nil keystore should fall back to env, got %q", got)
	}
}

func TestResolveSecret_NotFound(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	if got := ResolveSecret(ks, "DEFINITELY_NOT_SET_12345"); got != "" {
		t.Errorf("missing key should return empty, got %q", got)
	}
}
