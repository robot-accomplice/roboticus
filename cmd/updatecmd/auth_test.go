package updatecmd

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

func TestAuthCmd_DoesNotUseProviderKeyAPILoopback(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("auth command hit daemon API loopback: %s %s", r.Method, r.URL.Path)
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer cleanup()

	if err := storeProviderKey("openai", "sk-test-loopback"); err != nil {
		t.Fatalf("storeProviderKey: %v", err)
	}
	if err := authStatusCmd.RunE(authStatusCmd, nil); err != nil {
		t.Fatalf("auth status: %v", err)
	}
	if err := authLogoutCmd.RunE(authLogoutCmd, []string{"openai"}); err != nil {
		t.Fatalf("auth logout: %v", err)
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
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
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

	ks2, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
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

// A secret typed at `roboticus auth login` or `roboticus keystore set` must not appear on screen, in
// scrollback, or in a terminal recording. fmt.Scanln and a plain bufio.Scanner echo every character,
// so both prompts read through cmdutil.ReadSecretLine, which uses term.ReadPassword on a terminal
// (KOP-388). Rust has no API-key login (its auth login is OAuth only), so this is a Roboticus safeguard.
func TestSecretPrompts_ReadWithoutEcho(t *testing.T) {
	for _, file := range []string{"auth.go", "keystore.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		text := string(src)
		if strings.Contains(text, "fmt.Scanln") {
			t.Errorf("%s reads a secret with fmt.Scanln, which echoes it to the terminal", file)
		}
		if !strings.Contains(text, "cmdutil.ReadSecretLine") {
			t.Errorf("%s does not read its secret with cmdutil.ReadSecretLine", file)
		}
	}
}

// The login stores the key it read and never writes it back to the operator's output.
func TestRunAPIKeyLogin_StoresKeyAndNeverPrintsIt(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	const secret = "sk-test-do-not-print"
	var out bytes.Buffer
	if err := runAPIKeyLogin("openai", func() (string, error) { return secret + "\n", nil }, &out); err != nil {
		t.Fatalf("login: %v", err)
	}
	if strings.Contains(out.String(), secret) {
		t.Fatalf("login output contains the API key: %q", out.String())
	}
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(home, ".roboticus", "keystore.enc"), Passphrase: "test-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ks.GetOrEmpty(providerKeystoreName("openai")); got != secret {
		t.Fatalf("stored key = %q, want %q", got, secret)
	}
}
