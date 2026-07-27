package admin

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/testutil"
)

const handTunedConfig = "[agent]\nname = \"hand-tuned\"\n\n[security]\nprotected_paths = [\"/etc\"]\n"

// `admin migrate import <SOURCE> --areas config` installs an operator-supplied file as the LIVE
// config. It used to do that with a raw truncate-copy: os.OpenFile(O_CREATE|O_TRUNC|O_WRONLY) +
// io.Copy, straight onto the running instance's config.
//
// That skipped every protection the canonical writer provides. The one this asserts is the one that
// loses data: no backup. A wholesale replacement of a hand-tuned config with no snapshot is
// unrecoverable, which is the same failure that cost a real config earlier in this work.
func TestImportConfigFile_BacksUpTheConfigItReplaces(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	if err := os.MkdirAll(core.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	live := core.ConfigFilePath()
	if err := os.WriteFile(live, []byte(handTunedConfig), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(src, []byte("[agent]\nname = \"imported\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := importConfigFile(src, true); err != nil {
		t.Fatalf("import: %v", err)
	}

	got, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "imported") {
		t.Errorf("import did not take effect: %q", got)
	}

	var backedUp bool
	err = filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || p == live {
			return nil //nolint:nilerr // a walk error on one entry must not fail the search
		}
		if b, rerr := os.ReadFile(p); rerr == nil && string(b) == handTunedConfig {
			backedUp = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !backedUp {
		t.Error("the replaced config exists nowhere under home: importing a config is a WHOLESALE " +
			"overwrite of a possibly hand-tuned file, and it is unrecoverable without a snapshot")
	}
}

// The import must not install a config that cannot be parsed. A truncate-copy writes arbitrary
// bytes exit-0, so an invalid TOML would land on the live path and brick the next load; the
// canonical writer validates before writing.
func TestImportConfigFile_RejectsInvalidTOMLBeforeWriting(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	if err := os.MkdirAll(core.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	live := core.ConfigFilePath()
	if err := os.WriteFile(live, []byte(handTunedConfig), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(src, []byte("{{ this is not toml"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := importConfigFile(src, true); err == nil {
		t.Error("importing invalid TOML succeeded: it would be written exit-0 onto the live path")
	}
	got, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != handTunedConfig {
		t.Errorf("the live config was modified by a REJECTED import: %q", got)
	}
}

// Secret-bearing files must land at 0600 regardless of the source's mode. An export that passed
// through a shared drive, a zip, or a Windows filesystem can easily arrive 0644; inheriting that
// would install a world-readable keystore/config/db. Verified against production, where all three
// are 0600.
func TestMigrationCopyFile_ForcedPermDoesNotInheritASourceThatIsTooOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "keystore.enc")
	if err := os.WriteFile(src, []byte("ciphertext"), 0o644); err != nil { // world-readable source
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "imported-keystore.enc")

	if err := migrationCopyFile(src, dst, true, core.ConfigFilePerm); err != nil {
		t.Fatalf("copy: %v", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != core.ConfigFilePerm {
		t.Errorf("imported secret file mode = %#o, want %#o: a 0644 source would otherwise install "+
			"a world-readable keystore", perm, core.ConfigFilePerm)
	}
}
