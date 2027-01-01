package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// safeUnmarshalConfig parses raw TOML into a Config over defaults, recovering any
// decoder panic (e.g. a table where a scalar is expected) into an error. It is the
// only safe way to turn untrusted raw config bytes into a Config: a malformed or
// type-invalid file is rejected, never crashing the process or being written blind.
func safeUnmarshalConfigForDir(content []byte, dir string) (cfg Config, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("config parse error: %v", r)
		}
	}()
	cfg = DefaultConfigForDir(dir)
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

// AtomicWriteFile writes content to path atomically via a sibling temp file +
// os.Rename so a crash mid-write never leaves a truncated file behind.
func AtomicWriteFile(path string, content []byte, perm os.FileMode) error {
	return atomicWriteFile(path, content, perm)
}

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

// --- Atomic rename, and the Windows retry it needs ---
// Windows refuses to rename onto a path another handle holds open, and Go's own os.Open is such a
// handle: it calls CreateFile with FILE_SHARE_READ|FILE_SHARE_WRITE and NOT FILE_SHARE_DELETE, so
// MoveFileEx returns ERROR_ACCESS_DENIED. Anything that merely READS the destination therefore
// breaks an atomic write for as long as it holds the file: our own ConfigWatcher polls the live
// config with os.ReadFile, and on a real machine an antivirus scanner or the search indexer does the
// same, unprompted.
//
// Reproduced (arrakis, Windows 11, go1.26.5), with the control that proves the open handle is the
// variable rather than the rename:
//
//	GOOS=windows  rename onto OPEN   dst -> "Access is denied."
//	GOOS=windows  rename onto CLOSED dst -> ok
//	GOOS=darwin   rename onto OPEN   dst -> nil
//
// So the swap is transiently unavailable, not wrong. A short bounded retry is the correct semantics
// for that platform, not a mask: the write is still atomic (the rename either happens or does not),
// and the alternative -- writing in place -- is what atomicWriteFile exists to prevent.
const (
	renameAttempts = 5
	renameBackoff  = 20 * time.Millisecond
)

// renameAtomic renames oldpath to newpath, retrying ONLY the Windows sharing-violation errnos.
//
// The retry is errno-gated and platform-gated on purpose: on POSIX a rename failure is always a real
// defect and must surface immediately (shouldRetryRename returns false there). Total budget is ~80ms,
// far inside RunSerializedConfigWrite's window, so a genuinely stuck handle still fails loudly rather
// than hanging the writer.
func renameAtomic(oldpath, newpath string) error {
	var err error
	for attempt := 0; attempt < renameAttempts; attempt++ {
		if err = os.Rename(oldpath, newpath); err == nil {
			return nil
		}
		if !shouldRetryRename(err) {
			return err
		}
		if attempt < renameAttempts-1 {
			time.Sleep(renameBackoff)
		}
	}
	return err
}
