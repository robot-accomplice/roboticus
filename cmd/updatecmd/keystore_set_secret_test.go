package updatecmd

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

// runKeystoreSet runs keystore set with in as stdin and returns what it wrote to stdout and stderr.
func runKeystoreSet(t *testing.T, in string, args ...string) (string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	keystoreSetCmd.SetIn(strings.NewReader(in))
	keystoreSetCmd.SetOut(&out)
	keystoreSetCmd.SetErr(&errOut)
	t.Cleanup(func() {
		keystoreSetCmd.SetIn(nil)
		keystoreSetCmd.SetOut(nil)
		keystoreSetCmd.SetErr(nil)
	})
	if err := keystoreSetCmd.RunE(keystoreSetCmd, args); err != nil {
		t.Fatalf("keystore set: %v", err)
	}
	return out.String(), errOut.String()
}

func storedSecret(t *testing.T, home, name string) string {
	t.Helper()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(home, ".roboticus", "keystore.enc"), Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	got, err := ks.Get(name)
	if err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return got
}

// A script pipes the secret on stdin, so it never enters argv or shell history. The value must be
// stored and must not appear in the output (KOP-388).
func TestKeystoreSetCmd_ReadsSecretFromStdinWithoutPrintingIt(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	out, errOut := runKeystoreSet(t, "sk-piped-secret\n", "deepseek")

	if got := storedSecret(t, home, "deepseek_api_key"); got != "sk-piped-secret" {
		t.Fatalf("deepseek_api_key = %q, want sk-piped-secret", got)
	}
	if strings.Contains(out+errOut, "sk-piped-secret") {
		t.Fatalf("output shows the secret:\n%s%s", out, errOut)
	}
	if errOut != "" {
		t.Fatalf("stdin input must not warn, got %q", errOut)
	}
}

// A value given as an argument stays in shell history and is visible in the process list, so the
// command warns and names the safe form.
func TestKeystoreSetCmd_WarnsWhenSecretIsAnArgument(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	_, errOut := runKeystoreSet(t, "", "deepseek", "sk-arg-secret")

	if got := storedSecret(t, home, "deepseek_api_key"); got != "sk-arg-secret" {
		t.Fatalf("deepseek_api_key = %q, want sk-arg-secret", got)
	}
	if !strings.Contains(errOut, "shell history") || !strings.Contains(errOut, "roboticus keystore set deepseek") {
		t.Fatalf("no argument warning, stderr = %q", errOut)
	}
	if strings.Contains(errOut, "sk-arg-secret") {
		t.Fatalf("warning repeats the secret: %q", errOut)
	}
}
