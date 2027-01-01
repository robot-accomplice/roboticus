package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestConfigWrite_IsOwnerOnly pins that a written config is not readable by other local users.
//
// WHY: the config carries inline provider api_key values. It was written 0o644, so every
// credential in it was readable by any other account on the machine -- a world-readable secrets
// file, created by the framework itself, with no indication to the operator. The daemon and CLI
// run as the config's owner, so owner-only costs nothing and closes the leak.
func TestConfigWrite_IsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows (ACL-based); an owner-only config is a Unix multi-user-host concern")
	}
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("agent.name = \"x\"\nagent.id = \"y\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := ApplyConfigPatchAtPathWithOptions(context.Background(), nil, path,
		map[string]any{"agent": map[string]any{"name": "patched"}}, ConfigPatchOptions{}); err != nil {
		t.Fatalf("patch: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		t.Fatalf("a config holding inline api_key values must not be group/world readable: mode %04o", mode)
	}
}
