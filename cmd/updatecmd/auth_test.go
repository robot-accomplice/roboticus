package updatecmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/testutil"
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
	t.Setenv("KOPOS_MASTER_KEY", "test-pass")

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
	t.Setenv("KOPOS_MASTER_KEY", "test-pass")

	path := filepath.Join(home, ".kopos", "keystore.enc")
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
	t.Setenv("KOPOS_MASTER_KEY", "test-pass")

	err := authLogoutCmd.RunE(authLogoutCmd, []string{"nonexistent"})
	if err == nil {
		t.Fatal("expected error for missing provider key")
	}
}

// A provider API key typed at `kopos auth login` must not appear on screen, in scrollback, or in a
// terminal recording. fmt.Scanln echoes every character, so the login reads through term.ReadPassword
// instead. Rust has no API-key login (its auth login is OAuth only), so this is a Kopos safeguard.
func TestAuthLoginCmd_ReadsKeyWithoutEcho(t *testing.T) {
	src, err := os.ReadFile("auth.go")
	if err != nil {
		t.Fatalf("read auth.go: %v", err)
	}
	text := string(src)
	if strings.Contains(text, "fmt.Scanln") {
		t.Fatal("auth.go reads the API key with fmt.Scanln, which echoes it to the terminal")
	}
	if !strings.Contains(text, "term.ReadPassword") {
		t.Fatal("auth.go does not read the API key with term.ReadPassword")
	}
}

// The login stores the key it read and never writes it back to the operator's output.
func TestRunAPIKeyLogin_StoresKeyAndNeverPrintsIt(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("KOPOS_MASTER_KEY", "test-pass")

	const secret = "sk-test-do-not-print"
	var out bytes.Buffer
	if err := runAPIKeyLogin("openai", func() (string, error) { return secret + "\n", nil }, &out); err != nil {
		t.Fatalf("login: %v", err)
	}
	if strings.Contains(out.String(), secret) {
		t.Fatalf("login output contains the API key: %q", out.String())
	}
	ks, err := core.OpenKeystore(core.KeystoreConfig{Path: filepath.Join(home, ".kopos", "keystore.enc"), Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ks.GetOrEmpty(providerKeystoreName("openai")); got != secret {
		t.Fatalf("stored key = %q, want %q", got, secret)
	}
}
