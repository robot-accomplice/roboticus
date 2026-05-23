package tools

import (
	"path/filepath"
	"testing"
)

func testPathInside(t *testing.T, root string, elems ...string) string {
	t.Helper()
	parts := append([]string{root}, elems...)
	return filepath.Join(parts...)
}

func testPathOutside(t *testing.T, root string, elems ...string) string {
	t.Helper()
	volume := filepath.VolumeName(root)
	base := string(filepath.Separator)
	if volume != "" {
		base = volume + string(filepath.Separator)
	}
	if len(elems) == 0 {
		elems = []string{"roboticus-outside"}
	}
	parts := append([]string{base}, elems...)
	return filepath.Join(parts...)
}
