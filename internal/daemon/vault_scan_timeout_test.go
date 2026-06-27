//go:build !windows

// This test makes os.OpenFile block via a POSIX FIFO (syscall.Mkfifo), which is
// undefined on Windows — so the file is constrained off Windows. The vault-scan
// boot-timeout logic it exercises is platform-agnostic and is covered on the
// macOS + Ubuntu CI runners.
package daemon

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/testutil"
)

// TestNewAgencyService_VaultScanDoesNotHangBoot pins the boot-hang fix: a vault path whose
// open() blocks (here a FIFO, standing in for the TCC/iCloud/hung-mount path that hung prod at
// `/Users/.../Desktop/My Vault`) must NOT hang newAgencyService — the bounded scan times out and
// the boot continues with the optional vault provider skipped.
func TestNewAgencyService_VaultScanDoesNotHangBoot(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "hang-vault")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}

	orig := vaultScanBootTimeout
	vaultScanBootTimeout = 200 * time.Millisecond
	defer func() { vaultScanBootTimeout = orig }()

	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Obsidian.Enabled = true
	cfg.Obsidian.VaultPath = fifo // open() on a FIFO blocks -> scan would hang without the bound

	done := make(chan struct{})
	go func() { _ = newAgencyService(&cfg, store, nil); close(done) }()
	select {
	case <-done:
		// returned within the bound — the boot is not held hostage by the bad vault path
	case <-time.After(5 * time.Second):
		t.Fatal("newAgencyService hung on a blocking vault path — the boot timeout did not fire")
	}
}
