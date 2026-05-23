package updatecmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/testutil"
)

func TestAuthCmd_DoesNotUseProviderKeyAPILoopback(t *testing.T) {
	src, err := os.ReadFile("auth.go")
	if err != nil {
		t.Fatalf("read auth.go: %v", err)
	}
	text := string(src)
	for _, banned := range []string{
		`APIGet("/api/config"`,
		`APIBaseURL()+"/api/providers/`,
		`APIDelete("/api/providers/`,
		`"/api/providers/`,
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("auth command still contains API loopback %q", banned)
		}
	}
}

func TestAuthStatusCmd_LocalConfigAndKeystore(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	if err := storeProviderKey("deepseek", "sk-test"); err != nil {
		t.Fatalf("store provider key: %v", err)
	}

	if err := authStatusCmd.RunE(authStatusCmd, nil); err != nil {
		t.Fatalf("auth status: %v", err)
	}
}

func TestAuthLogoutCmd_RemovesLocalProviderKeys(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("openai_api_key", "new"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("provider_key:openai", "legacy"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}

	if err := authLogoutCmd.RunE(authLogoutCmd, []string{"openai"}); err != nil {
		t.Fatalf("auth logout: %v", err)
	}

	ks2, err := core.OpenKeystore(core.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if ks2.GetOrEmpty("openai_api_key") != "" {
		t.Fatal("openai_api_key should have been removed")
	}
	if ks2.GetOrEmpty("provider_key:openai") != "" {
		t.Fatal("legacy provider_key:openai should have been removed")
	}
}

func TestAuthLogoutCmd_MissingProviderKey(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	err := authLogoutCmd.RunE(authLogoutCmd, []string{"nonexistent"})
	if err == nil {
		t.Fatal("expected error for missing provider key")
	}
}
