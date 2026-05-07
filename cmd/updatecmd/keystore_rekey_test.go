package updatecmd

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

func TestKeystoreRekeyCmd_RekeysFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "old-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY", "new-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY_CONFIRM", "new-pass")

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "old-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("provider_key:openai", "sk-test"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}

	if err := keystoreRekeyCmd.RunE(keystoreRekeyCmd, nil); err != nil {
		t.Fatalf("keystore rekey: %v", err)
	}

	if _, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "old-pass"}); err == nil {
		t.Fatal("expected old passphrase to fail")
	}
	ks2, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "new-pass"})
	if err != nil {
		t.Fatalf("open with new passphrase: %v", err)
	}
	got, err := ks2.Get("provider_key:openai")
	if err != nil {
		t.Fatalf("get after rekey: %v", err)
	}
	if got != "sk-test" {
		t.Fatalf("got %q, want sk-test", got)
	}
}

func TestKeystoreRekeyCmd_RejectsMismatchedConfirmation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "old-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY", "new-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY_CONFIRM", "wrong-pass")

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "old-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("provider_key:openai", "sk-test"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}

	if err := keystoreRekeyCmd.RunE(keystoreRekeyCmd, nil); err == nil {
		t.Fatal("expected mismatch error")
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("keystore file should still exist: %v", err)
	}
}

func TestKeystoreSetCmd_WritesLocalKeystoreWithoutDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	if err := keystoreSetCmd.RunE(keystoreSetCmd, []string{"deepseek", "sk-test"}); err != nil {
		t.Fatalf("keystore set: %v", err)
	}

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	got, err := ks.Get("deepseek_api_key")
	if err != nil {
		t.Fatalf("get deepseek_api_key: %v", err)
	}
	if got != "sk-test" {
		t.Fatalf("deepseek_api_key = %q, want sk-test", got)
	}
}

func TestKeystoreSetCmd_NormalizesEnvironmentStyleProviderAlias(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	if err := keystoreSetCmd.RunE(keystoreSetCmd, []string{"VENICE_API_KEY", "sk-venice"}); err != nil {
		t.Fatalf("keystore set: %v", err)
	}

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if got := ks.GetOrEmpty("venice_api_key"); got != "sk-venice" {
		t.Fatalf("venice_api_key = %q, want sk-venice", got)
	}
	if localKeystoreHasProviderKey(ks, "VENICE_API_KEY") != true {
		t.Fatal("env-style alias should resolve through canonical provider key")
	}
}

func TestKeystoreRemoveCmd_RemovesConventionalAndLegacyProviderKeys(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("deepseek_api_key", "new"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("provider_key:deepseek", "legacy"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}

	if err := keystoreRemoveCmd.RunE(keystoreRemoveCmd, []string{"deepseek"}); err != nil {
		t.Fatalf("keystore remove: %v", err)
	}

	ks2, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if ks2.GetOrEmpty("deepseek_api_key") != "" {
		t.Fatal("deepseek_api_key should have been removed")
	}
	if ks2.GetOrEmpty("provider_key:deepseek") != "" {
		t.Fatal("legacy provider_key:deepseek should have been removed")
	}
}
