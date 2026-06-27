package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// TestWalletConfigured pins F13: a walletless install (empty path or no file) is the
// expected default (not configured -> caller logs INFO, not ERROR); an existing
// wallet file is configured (a missing passphrase there is a real error).
func TestWalletConfigured(t *testing.T) {
	if walletConfigured("") {
		t.Error("empty path must be not-configured")
	}
	if walletConfigured(filepath.Join(t.TempDir(), "absent.enc")) {
		t.Error("missing wallet file must be not-configured (walletless install is expected)")
	}
	p := filepath.Join(t.TempDir(), "wallet.enc")
	if err := os.WriteFile(p, []byte("enc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !walletConfigured(p) {
		t.Error("existing wallet file must be configured")
	}
}
