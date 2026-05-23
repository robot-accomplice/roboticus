//go:build windows

// umask_windows_test.go provides a compile-time counterpart to the Unix
// umask helper. POSIX mode tests skip on Windows before this helper is used.
package db

import "testing"

func setUmaskForTest(t *testing.T, mask int) int {
	t.Helper()
	return mask
}
