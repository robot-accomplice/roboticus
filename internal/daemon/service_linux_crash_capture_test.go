package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureLinuxCrashCapture_WritesAndIsIdempotent(t *testing.T) {
	sysctlDir := filepath.Join(t.TempDir(), "sysctl.d")

	changed, err := EnsureLinuxCrashCapture(sysctlDir)
	if err != nil {
		t.Fatalf("first call error: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true on first install")
	}

	raw, err := os.ReadFile(filepath.Join(sysctlDir, linuxCrashCaptureDropInFile))
	if err != nil {
		t.Fatalf("read drop-in: %v", err)
	}
	content := string(raw)
	for _, want := range []string{
		"kernel.panic_on_oops = 1",
		"kernel.softlockup_panic = 1",
		"kernel.hung_task_panic = 1",
		"kernel.panic = 10",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("drop-in missing %q:\n%s", want, content)
		}
	}

	changed2, err := EnsureLinuxCrashCapture(sysctlDir)
	if err != nil {
		t.Fatalf("second call error: %v", err)
	}
	if changed2 {
		t.Fatal("expected changed=false on idempotent second call")
	}
}

func TestEnsureLinuxCrashCapture_UpdatesDriftedDropIn(t *testing.T) {
	sysctlDir := filepath.Join(t.TempDir(), "sysctl.d")
	if err := os.MkdirAll(sysctlDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := filepath.Join(sysctlDir, linuxCrashCaptureDropInFile)
	if err := os.WriteFile(target, []byte("kernel.panic = 0\n"), 0o644); err != nil {
		t.Fatalf("seed drifted file: %v", err)
	}

	changed, err := EnsureLinuxCrashCapture(sysctlDir)
	if err != nil {
		t.Fatalf("update error: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true when existing drop-in drifted")
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read updated drop-in: %v", err)
	}
	if string(raw) != linuxCrashCaptureDropInContent {
		t.Fatalf("updated drop-in mismatch:\ngot:\n%s\nwant:\n%s", string(raw), linuxCrashCaptureDropInContent)
	}
}

func TestLinuxPstoreAvailable(t *testing.T) {
	dir := t.TempDir()
	if !LinuxPstoreAvailable(dir) {
		t.Fatal("expected true for existing directory")
	}
	if LinuxPstoreAvailable(filepath.Join(dir, "missing")) {
		t.Fatal("expected false for missing directory")
	}
	filePath := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(filePath, nil, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if LinuxPstoreAvailable(filePath) {
		t.Fatal("expected false for regular file")
	}
}
