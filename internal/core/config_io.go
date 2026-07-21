package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// safeUnmarshalConfig parses raw TOML into a Config over defaults, recovering any
// decoder panic (e.g. a table where a scalar is expected) into an error. It is the
// only safe way to turn untrusted raw config bytes into a Config: a malformed or
// type-invalid file is rejected, never crashing the process or being written blind.
func safeUnmarshalConfig(content []byte) (cfg Config, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("config parse error: %v", r)
		}
	}()
	cfg = DefaultConfig()
	if e := tomlUnmarshal(content, &cfg); e != nil {
		return cfg, e
	}
	return cfg, nil
}

// ConfigFilePerm is the mode every config write uses: OWNER-ONLY.
//
// The config carries inline provider api_key values, so writing it 0o644 leaked every credential
// to any other local user on the machine — a world-readable secrets file. 0o600 costs nothing: the
// daemon and CLI run as the config's owner, which is the only party with any business reading it.
const ConfigFilePerm = 0o600

// atomicWriteFile writes content to path atomically via a sibling temp file +
// os.Rename, so a crash / disk-full / SIGKILL mid-write can never truncate the live
// config: a reader sees either the complete old file or the complete new one.
func atomicWriteFile(path string, content []byte, perm os.FileMode) error {
	panicIfTestWritingRealUserFile(path)
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op once the rename succeeds
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return renameAtomic(tmpName, path)
}

// realUserHomeAtStartup is the actual user's home, captured at package init -- BEFORE any test can
// redirect it. It must be a package var, not a call: testutil.SetHome exports HOME/USERPROFILE (so
// child processes inherit the redirect), so reading the env later would return the TEST's temp home
// and the guard below would compare the real path against itself and never fire -- or worse, fire
// on a legitimate temp write.
var realUserHomeAtStartup = realUserHomeFromEnv()

// realUserHomeFromEnv resolves the home directory IGNORING homeDirOverride.
func realUserHomeFromEnv() string {
	if runtime.GOOS == "windows" {
		if h := os.Getenv("USERPROFILE"); h != "" {
			return h
		}
	}
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	return ""
}

// panicIfTestWritingRealUserFile makes it IMPOSSIBLE for a test to write the developer's real
// ~/.roboticus, rather than merely discouraged.
//
// A test that fails to redirect home does not fail -- it silently writes the developer's live
// config, wallet, keystore, or state.db and passes green. That is not theoretical: on 2026-07-16
// `go test ./internal/core/` destroyed an operator's 21KB config, and a first fix aimed at the
// isolation idiom missed seven test files that never isolated at all. Discipline had already been
// tried; the test suite is where a destructive default belongs least.
//
// So the check is on the WRITE, keyed to the real path, and only under test:
//   - production is unaffected (testing.Testing() is false; writing that path is the whole job),
//   - a test writing its own t.TempDir() is unaffected (the path is not the real one),
//   - a test that forgot to redirect home dies loudly, naming the remedy, before it destroys data.
//
// It panics rather than returns an error because it reports a defect in the TEST, not a runtime
// condition the caller can handle: an error here would just be asserted on and the write skipped.
func panicIfTestWritingRealUserFile(path string) {
	if !testing.Testing() {
		return
	}
	if realUserHomeAtStartup == "" {
		return
	}
	realDir := filepath.Join(realUserHomeAtStartup, ".roboticus")
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}
	rel, err := filepath.Rel(realDir, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return // outside the real ~/.roboticus: a temp path, which is what tests should use
	}
	panic("test attempted to write the REAL user file " + abs + "\n" +
		"This would destroy the developer's live roboticus state (config/wallet/keystore/db).\n" +
		"Redirect home first: testutil.SetHome(t, t.TempDir()), or setHome(t, t.TempDir()) inside package core.")
}
