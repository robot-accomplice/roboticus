package core

import (
	"os"
	"time"
)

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
