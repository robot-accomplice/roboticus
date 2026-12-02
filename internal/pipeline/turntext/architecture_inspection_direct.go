package turntext

import (
	"os"
	"path/filepath"
)

func LooksLikeProjectRoot(root string) bool {
	for _, marker := range []string{"go.mod", "docs", "ARCHITECTURE.md", "architecture_rules.md"} {
		if _, err := os.Stat(filepath.Join(root, marker)); err == nil {
			return true
		}
	}
	return false
}
