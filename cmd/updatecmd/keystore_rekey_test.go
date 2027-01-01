package updatecmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

func TestKeystoreRekeyCmd_RekeysFile(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "old-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY", "new-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY_CONFIRM", "new-pass")

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "old-pass"})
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

	if _, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "old-pass"}); err == nil {
		t.Fatal("expected old passphrase to fail")
	}
	ks2, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "new-pass"})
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
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "old-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY", "new-pass")
	t.Setenv("ROBOTICUS_NEW_MASTER_KEY_CONFIRM", "wrong-pass")

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "old-pass"})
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
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	if err := keystoreSetCmd.RunE(keystoreSetCmd, []string{"deepseek", "sk-test"}); err != nil {
		t.Fatalf("keystore set: %v", err)
	}

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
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

func TestProviderKeystoreStatusRows_UsesRuntimeLookupCascade(t *testing.T) {
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("deepseek_api_key", "sk-test"); err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{
		"deepseek": {URL: "https://api.deepseek.com", Format: "openai"},
		"venice":   {URL: "https://api.venice.ai/api/v1", Format: "openai", APIKeyRef: "venice_api_key"},
		"ollama":   {URL: "http://localhost:11434", Format: "openai", IsLocal: true},
	}

	rows, configured, total := providerKeystoreStatusRows(cfg, ks)
	if configured != 1 || total != 2 {
		t.Fatalf("configured,total = %d,%d; want 1,2", configured, total)
	}
	foundDeepSeek := false
	for _, row := range rows {
		if row[0] != "deepseek" {
			continue
		}
		foundDeepSeek = true
		if row[1] != "configured" {
			t.Fatalf("deepseek status = %q, want configured", row[1])
		}
		if row[2] != "deepseek_api_key, provider_key:deepseek" {
			t.Fatalf("deepseek lookup = %q, want runtime lookup cascade", row[2])
		}
	}
	if !foundDeepSeek {
		t.Fatal("deepseek row missing")
	}
}

func TestVerifyProviderAccess_UsesRuntimeLookupCascade(t *testing.T) {
	const secret = "sk-runtime-secret"
	var gotAuth string
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		gotModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"verify","model":"deepseek-v4-pro","choices":[{"message":{"content":"OK"},"finish_reason":"stop"}],"usage":{}}`)
	}))
	defer srv.Close()

	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "keystore.enc"),
		Passphrase: "test-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("deepseek_api_key", secret); err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	cfg.Models.Primary = "deepseek/deepseek-v4-pro"
	cfg.Providers = map[string]core.ProviderConfig{
		"deepseek": {URL: srv.URL, Format: "openai", ChatPath: "/chat/completions"},
	}

	result, err := verifyProviderAccess(t.Context(), cfg, ks, "deepseek", "", time.Second)
	if err != nil {
		t.Fatalf("verify provider: %v", err)
	}
	if result.Status != "ok" || result.Provider != "deepseek" || result.Model != "deepseek-v4-pro" {
		t.Fatalf("result = %+v, want deepseek/deepseek-v4-pro ok", result)
	}
	if gotAuth != "Bearer "+secret {
		t.Fatalf("Authorization = %q, want bearer from runtime lookup cascade", gotAuth)
	}
	if gotModel != "deepseek-v4-pro" {
		t.Fatalf("model = %q, want provider-local model name", gotModel)
	}
}

func TestKeystoreGetCmd_StatusOnlyDoesNotExposeSecret(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	const secret = "sk-do-not-print"
	if err := keystoreSetCmd.RunE(keystoreSetCmd, []string{"deepseek", secret}); err != nil {
		t.Fatalf("keystore set: %v", err)
	}

	output := captureStdout(t, func() {
		if err := keystoreGetCmd.RunE(keystoreGetCmd, []string{"deepseek_api_key"}); err != nil {
			t.Fatalf("keystore get: %v", err)
		}
	})
	if strings.Contains(output, secret) {
		t.Fatalf("keystore get exposed secret in output %q", output)
	}
	if !strings.Contains(output, "deepseek_api_key: configured") {
		t.Fatalf("keystore get output = %q, want status-only configured output", output)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	fn()
	_ = w.Close()
	os.Stdout = orig
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestKeystoreSetCmd_NormalizesEnvironmentStyleProviderAlias(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	if err := keystoreSetCmd.RunE(keystoreSetCmd, []string{"VENICE_API_KEY", "sk-venice"}); err != nil {
		t.Fatalf("keystore set: %v", err)
	}

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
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

func TestKeystoreSetGetRemoveCmd_SupportsExactNamedSecrets(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	if err := keystoreSetCmd.RunE(keystoreSetCmd, []string{"telegram_bot_token", "123:token"}); err != nil {
		t.Fatalf("keystore set exact secret: %v", err)
	}

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if got := ks.GetOrEmpty("telegram_bot_token"); got != "123:token" {
		t.Fatalf("telegram_bot_token = %q, want exact stored secret", got)
	}
	if got := ks.GetOrEmpty("telegram_bot_token_api_key"); got != "" {
		t.Fatalf("telegram_bot_token_api_key = %q, want no provider-style alias", got)
	}
	if !localKeystoreHasKey(ks, "telegram_bot_token") {
		t.Fatal("exact named secret should be visible to keystore status lookup")
	}

	if err := keystoreGetCmd.RunE(keystoreGetCmd, []string{"telegram_bot_token"}); err != nil {
		t.Fatalf("keystore get exact secret: %v", err)
	}
	if err := keystoreRemoveCmd.RunE(keystoreRemoveCmd, []string{"telegram_bot_token"}); err != nil {
		t.Fatalf("keystore remove exact secret: %v", err)
	}

	ks2, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
	if err != nil {
		t.Fatalf("reopen keystore: %v", err)
	}
	if got := ks2.GetOrEmpty("telegram_bot_token"); got != "" {
		t.Fatalf("telegram_bot_token should be removed, got %q", got)
	}
}

func TestKeystoreRemoveCmd_RemovesConventionalAndLegacyProviderKeys(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Setenv("ROBOTICUS_MASTER_KEY", "test-pass")

	path := filepath.Join(home, ".roboticus", "keystore.enc")
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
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

	ks2, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: path, Passphrase: "test-pass"})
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
