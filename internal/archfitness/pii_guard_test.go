package archfitness

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoPersonalOrClientIdentifiersInTrackedFiles prevents personal Telegram IDs,
// local OS usernames, and private client domains from entering tracked repository files.
func TestNoPersonalOrClientIdentifiersInTrackedFiles(t *testing.T) {
	t.Parallel()

	root := repoRoot()
	out, err := exec.Command("git", "-C", root, "ls-files").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}

	// Constructed from fragments so this guard file does not match its own literals.
	forbidden := []string{
		"80860" + "33392",
		"outrider" + ".ae",
		"kustum" + ".ae",
		"j" + "machen",
		`C:\Users\` + "jonat",
		`C:\\Users\\` + "jonat",
		"C:/Users/" + "jonat",
	}

	var violations []string
	for _, rel := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if rel == "" {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(root, rel))
		if rerr != nil {
			continue
		}
		text := string(data)
		for _, token := range forbidden {
			if strings.Contains(text, token) {
				violations = append(violations, rel+" contains forbidden personal/client identifier")
				break
			}
		}
	}
	if len(violations) > 0 {
		t.Errorf("personal/client identifiers found in tracked files:\n- %s", strings.Join(violations, "\n- "))
	}
}
