package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureLinuxHardwareWatchdog_SkipsWhenDeviceAbsent(t *testing.T) {
	dir := t.TempDir()
	dropInDir := filepath.Join(dir, "system.conf.d")
	changed, err := EnsureLinuxHardwareWatchdog(filepath.Join(dir, "no-watchdog"), dropInDir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if changed {
		t.Fatal("expected changed=false when watchdog device does not exist")
	}
	if _, statErr := os.Stat(dropInDir); !os.IsNotExist(statErr) {
		t.Fatalf("drop-in dir must not be created when watchdog device is absent")
	}
}

func TestEnsureLinuxHardwareWatchdog_WritesAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	fakeDev := filepath.Join(dir, "watchdog")
	if err := os.WriteFile(fakeDev, nil, 0o600); err != nil {
		t.Fatalf("create fake watchdog: %v", err)
	}
	dropInDir := filepath.Join(dir, "system.conf.d")

	changed, err := EnsureLinuxHardwareWatchdog(fakeDev, dropInDir)
	if err != nil {
		t.Fatalf("first call error: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true on first install")
	}
	raw, err := os.ReadFile(filepath.Join(dropInDir, linuxWatchdogDropInFile))
	if err != nil {
		t.Fatalf("read drop-in: %v", err)
	}
	content := string(raw)
	for _, want := range []string{"[Manager]", "RuntimeWatchdogSec=30s", "RebootWatchdogSec=2min"} {
		if !strings.Contains(content, want) {
			t.Errorf("drop-in missing %q:\n%s", want, content)
		}
	}

	changed2, err := EnsureLinuxHardwareWatchdog(fakeDev, dropInDir)
	if err != nil {
		t.Fatalf("second call error: %v", err)
	}
	if changed2 {
		t.Fatal("expected changed=false on idempotent second call")
	}
}
