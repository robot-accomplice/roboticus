package tools

import (
	"path/filepath"
	"testing"

	"roboticus/internal/testutil"
)

func testPathInside(t *testing.T, root string, elems ...string) string {
	t.Helper()
	parts := append([]string{root}, elems...)
	return filepath.Join(parts...)
}

func testPathOutside(t *testing.T, root string, elems ...string) string {
	t.Helper()
	return testutil.PathOutsideRoot(t, root, elems...)
}
