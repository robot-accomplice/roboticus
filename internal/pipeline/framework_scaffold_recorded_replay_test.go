package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSanitizeFrameworkMemoryScaffold_RecordedStateReplay replays the exact
// recorded-state RED rows (dev session_messages assistant content that begins
// with "[Memory Index") through the real sanitizer and asserts the
// answer-fidelity contract per row: either the residue is delivered with NO
// framework scaffold/record line surviving, or the row is detected as a dump and
// not delivered at all. This is the recorded-state proof that no row reaches the
// user carrying the leaked scaffold. The fixture dir is provided out-of-tree via
// SCAFFOLD_REPLAY_DIR; the test is skipped when unset so CI does not depend on a
// developer's local DB export.
func TestSanitizeFrameworkMemoryScaffold_RecordedStateReplay(t *testing.T) {
	dir := os.Getenv("SCAFFOLD_REPLAY_DIR")
	if dir == "" {
		t.Skip("SCAFFOLD_REPLAY_DIR not set; recorded-state replay fixtures unavailable")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read fixture dir: %v", err)
	}
	var checked int
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		content := strings.TrimRight(string(raw), "\n")
		cleaned, isDump := sanitizeFrameworkMemoryScaffold(content)
		checked++
		if isDump {
			if cleaned != "" {
				t.Errorf("%s: dump must yield empty deliverable, got %q", e.Name(), cleaned)
			}
			continue
		}
		for _, line := range strings.Split(cleaned, "\n") {
			if lineIsMemoryScaffold(line) || lineIsFrameworkContextSectionHeader(strings.TrimSpace(line)) {
				t.Errorf("%s: delivered residue still carries scaffold line %q", e.Name(), line)
				break
			}
		}
		if strings.HasPrefix(strings.TrimSpace(cleaned), memoryScaffoldHeaderPrefix) {
			t.Errorf("%s: delivered residue still starts with the index header", e.Name())
		}
	}
	if checked == 0 {
		t.Fatalf("no .txt fixtures found in %s", dir)
	}
	t.Logf("replayed %d recorded RED rows; all sanitized", checked)
}
