package keystore

import (
	"roboticus/internal/core"
	"os"
	"path/filepath"
	"testing"
)

func TestKeystore_SetGetDelete(t *testing.T) {
	ks, err := OpenKeystore(KeystoreConfig{Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}

	// Set and get.
	_ = ks.Set("api_key", "sk-test-123")
	val, err := ks.Get("api_key")
	if err != nil {
		t.Fatal(err)
	}
	if val != "sk-test-123" {
		t.Errorf("got %q, want %q", val, "sk-test-123")
	}

	// List.
	names := ks.List()
	if len(names) != 1 || names[0] != "api_key" {
		t.Errorf("list = %v, want [api_key]", names)
	}

	// Delete.
	if err := ks.Delete("api_key"); err != nil {
		t.Fatal(err)
	}
	_, err = ks.Get("api_key")
	if err == nil {
		t.Error("expected error after delete")
	}

	// Delete nonexistent.
	if err := ks.Delete("nope"); err == nil {
		t.Error("expected error for nonexistent key")
	}
}

func TestKeystore_EnvFallback(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{})

	_ = os.Setenv("TEST_KOPOS_KEY", "from-env")
	defer func() { _ = os.Unsetenv("TEST_KOPOS_KEY") }()

	val, err := ks.Get("TEST_KOPOS_KEY")
	if err != nil {
		t.Fatal(err)
	}
	if val != "from-env" {
		t.Errorf("got %q, want %q", val, "from-env")
	}

	// v1.2.0 audit M-4: the env fallback is a weaker path than the encrypted
	// keystore, so it must be surfaced (once per name) instead of silent.
	_, _ = ks.Get("TEST_KOPOS_KEY") // second read must not re-warn
	if _, warned := ks.envWarned.Load("TEST_KOPOS_KEY"); !warned {
		t.Error("env-fallback should record a one-time warning for the secret name")
	}
}

func TestKeystore_SaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc")

	// Create and save.
	ks1, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "master-key"})
	if err != nil {
		t.Fatal(err)
	}
	_ = ks1.Set("secret1", "value1")
	_ = ks1.Set("secret2", "value2")
	if err := ks1.Save(); err != nil {
		t.Fatal(err)
	}

	// File should exist.
	if _, err := os.Stat(path); err != nil {
		t.Fatal("keystore file not created")
	}

	// Reload with same passphrase.
	ks2, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "master-key"})
	if err != nil {
		t.Fatal(err)
	}
	val, err := ks2.Get("secret1")
	if err != nil || val != "value1" {
		t.Errorf("reload: got %q, want %q", val, "value1")
	}
	if ks2.Count() != 2 {
		t.Errorf("reload: count = %d, want 2", ks2.Count())
	}

	// Wrong passphrase should fail.
	_, err = OpenKeystore(KeystoreConfig{Path: path, Passphrase: "wrong"})
	if err == nil {
		t.Error("expected error with wrong passphrase")
	}
}

func TestOpenKeystoreMachineForConfigUsesInstanceRoot(t *testing.T) {
	instance := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(instance, "state.db")

	ks, err := OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("deepseek_api_key", "sk-test"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(instance, "keystore.enc")); err != nil {
		t.Fatalf("expected instance keystore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(instance, "machine-id")); err != nil {
		t.Fatalf("expected instance machine-id: %v", err)
	}
	if _, err := os.Stat(filepath.Join(instance, ".roboticus", "keystore.enc")); !os.IsNotExist(err) {
		t.Fatalf("nested HOME keystore should not exist, err=%v", err)
	}

	ks2, err := OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := ks2.GetOrEmpty("deepseek_api_key"); got != "sk-test" {
		t.Fatalf("deepseek_api_key = %q, want sk-test", got)
	}
}

func TestKeystore_EmptyName(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	if err := ks.Set("", "value"); err == nil {
		t.Error("expected error for empty name")
	}
}

func TestKeystore_SaveWithoutMasterKey(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{})
	_ = ks.Set("key", "val")
	if err := ks.Save(); err == nil {
		t.Error("expected error when saving without master key")
	}
}

func TestKeystore_HasUnsavedChanges(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	if ks.HasUnsavedChanges() {
		t.Error("fresh keystore should not have unsaved changes")
	}
	_ = ks.Set("key", "val")
	if !ks.HasUnsavedChanges() {
		t.Error("should have unsaved changes after Set")
	}
}

func TestResolveSecret(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	_ = ks.Set("MY_KEY", "from-keystore")

	_ = os.Setenv("MY_OTHER_KEY", "from-env")
	defer func() { _ = os.Unsetenv("MY_OTHER_KEY") }()

	// Keystore takes precedence.
	if got := ResolveSecret(ks, "MY_KEY"); got != "from-keystore" {
		t.Errorf("got %q, want from-keystore", got)
	}

	// Falls back to env.
	if got := ResolveSecret(ks, "MY_OTHER_KEY"); got != "from-env" {
		t.Errorf("got %q, want from-env", got)
	}

	// Nil keystore falls back to env.
	if got := ResolveSecret(nil, "MY_OTHER_KEY"); got != "from-env" {
		t.Errorf("got %q, want from-env", got)
	}
}

func TestKeystore_GetOrEmpty(t *testing.T) {
	ks, _ := OpenKeystore(KeystoreConfig{Passphrase: "test"})
	if got := ks.GetOrEmpty("nonexistent"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
	_ = ks.Set("key", "val")
	if got := ks.GetOrEmpty("key"); got != "val" {
		t.Errorf("got %q, want val", got)
	}
}

func TestKeystore_Rekey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc")

	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "old-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("secret", "value"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}
	if err := ks.Rekey("new-pass"); err != nil {
		t.Fatalf("Rekey: %v", err)
	}

	if _, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "old-pass"}); err == nil {
		t.Fatal("expected old passphrase to fail after rekey")
	}
	ks2, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "new-pass"})
	if err != nil {
		t.Fatalf("open with new passphrase: %v", err)
	}
	got, err := ks2.Get("secret")
	if err != nil {
		t.Fatalf("Get after rekey: %v", err)
	}
	if got != "value" {
		t.Fatalf("secret after rekey = %q", got)
	}
}

func TestKeystore_RekeyRejectsEmptyPassphrase(t *testing.T) {
	ks, err := OpenKeystore(KeystoreConfig{Passphrase: "old-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Rekey(""); err == nil {
		t.Fatal("expected error for empty passphrase")
	}
}
