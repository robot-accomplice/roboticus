//go:build !windows

// This test makes os.ReadFile block via a POSIX FIFO (syscall.Mkfifo), which is
// undefined on Windows — so the file is constrained off Windows. The vault-scan
// boot-timeout logic it exercises is platform-agnostic and is covered on the
// macOS + Ubuntu CI runners.
package daemon

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// wedgedVaultDir returns a vault directory containing a FIFO named like a markdown note.
// ObsidianVault.Scan() filepath.Walk's the dir and os.ReadFile's each *.md file, so opening this
// FIFO for read blocks indefinitely — standing in for the TCC/iCloud/hung-mount path that hung
// prod at `~/Desktop/My Vault`. A FIFO AS the vault ROOT would instead be skipped (it is not a
// .md file), so the scan would succeed instantly and the timeout would go untested.
func wedgedVaultDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "blocking.md"), 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	return dir
}

// TestNewAgencyService_VaultScanDoesNotHangBoot pins the boot-hang fix: a vault whose note read
// blocks (a FIFO note, standing in for the TCC/iCloud/hung-mount path that hung prod) must NOT
// hang newAgencyService — the bounded scan times out and the boot continues with the optional
// vault provider skipped.
func TestNewAgencyService_VaultScanDoesNotHangBoot(t *testing.T) {
	orig := vaultScanBootTimeout
	vaultScanBootTimeout = 200 * time.Millisecond
	defer func() { vaultScanBootTimeout = orig }()

	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Obsidian.Enabled = true
	cfg.Obsidian.VaultPath = wedgedVaultDir(t) // a *.md FIFO inside blocks Scan's os.ReadFile

	done := make(chan struct{})
	go func() { _ = newAgencyService(&cfg, store, nil, nil); close(done) }()
	select {
	case <-done:
		// returned within the bound — the boot is not held hostage by the bad vault path
	case <-time.After(5 * time.Second):
		t.Fatal("newAgencyService hung on a blocking vault path — the boot timeout did not fire")
	}
}

// TestScanVaultBounded_ReconfigReusesAndBoundsLeak pins the re-entrancy fix the Swarm surfaced:
// rebuilding the agency service on every agency-config-apply must NOT re-walk the vault. WHY it
// matters: without memoization a HEALTHY path re-walks the whole filesystem on each reconfig, and
// a WEDGED path abandons another goroutine on the un-cancelable open per reconfig — turning the
// bounded one-per-boot residual into an unbounded per-reconfig leak. The shared cache makes a
// successful scan reusable, and its in-flight guard caps a wedged path at one abandoned scan
// regardless of how many reconfigs occur.
func TestScanVaultBounded_ReconfigReusesAndBoundsLeak(t *testing.T) {
	// Healthy path: a successful scan is reused across rebuilds (no redundant re-walk).
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte("# note\n"), 0o600); err != nil {
		t.Fatalf("seed vault note: %v", err)
	}
	cache := &vaultScanCache{}
	v1 := scanVaultBounded(cache, dir)
	if v1 == nil {
		t.Fatal("a healthy vault path must scan and return a vault")
	}
	if v2 := scanVaultBounded(cache, dir); v2 != v1 {
		t.Fatal("an agency-config rebuild must REUSE the cached scan (same *ObsidianVault), not re-walk the filesystem")
	}

	// Wedged path: a *.md FIFO blocks Scan's read-open. The first rebuild times out and abandons
	// one scan; every subsequent rebuild must hit the in-flight guard and return well within the
	// timeout (no new scan goroutine), so the leak stays bounded to one regardless of reconfig count.
	orig := vaultScanBootTimeout
	vaultScanBootTimeout = 150 * time.Millisecond
	defer func() { vaultScanBootTimeout = orig }()

	wedgedDir := wedgedVaultDir(t)
	wedged := &vaultScanCache{}
	if got := scanVaultBounded(wedged, wedgedDir); got != nil {
		t.Fatal("a wedged vault path must return nil (provider skipped)")
	}
	for i := 0; i < 4; i++ {
		start := time.Now()
		if got := scanVaultBounded(wedged, wedgedDir); got != nil {
			t.Fatalf("rebuild %d: wedged path must return nil", i)
		}
		if waited := time.Since(start); waited > vaultScanBootTimeout/2 {
			t.Fatalf("rebuild %d re-ran the scan (waited %s, ~the full timeout) instead of hitting the in-flight guard; the wedged-path leak is NOT bounded across reconfigs", i, waited)
		}
	}
}
