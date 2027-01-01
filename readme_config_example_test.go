package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// README.md is the product's front door, and its config block is the only complete
// roboticus.toml a new operator is shown. Nothing validated it, so it rotted three ways
// at once and the v1.7.0 ABORT premortem found all three:
//
//   - it pinned Qwen2.5-1.5B, the model THIS release retired as measured-unfit,
//   - it claimed "`roboticus setup` writes this for you" when setup writes the 3B floor,
//   - and it named a bundled-llama.cpp route with no [models.local_chat_host]
//     enable, which config validation REJECTS -- so an operator copying the
//     documented example got ErrConfig on first run.
//
// Prose cannot be trusted to stay true; run the real validator over it instead.
func TestREADMEConfigExampleIsAcceptedByTheRealValidator(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}

	block := extractPrimaryTOMLBlock(t, string(readme))
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(block), 0o600); err != nil {
		t.Fatalf("write example config: %v", err)
	}

	// LoadConfigFromFile runs the same validation chain a real start does.
	if _, err := core.LoadConfigFromFile(path); err != nil {
		t.Fatalf("the config example in README.md is rejected by the product's own validator: %v\n\n--- example ---\n%s", err, block)
	}
}

// The example must also name the model setup actually writes, or the README
// documents a default that does not exist.
func TestREADMEConfigExampleNamesTheModelSetupWrites(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	block := extractPrimaryTOMLBlock(t, string(readme))
	if !strings.Contains(block, core.BundledChatFloorGGUFFile) {
		t.Fatalf("README config example does not name %s, the packaged chat floor `roboticus setup` writes", core.BundledChatFloorGGUFFile)
	}
}

// extractPrimaryTOMLBlock returns the fenced toml block that contains [models],
// i.e. the full example config rather than a one-line snippet.
func extractPrimaryTOMLBlock(t *testing.T, readme string) string {
	t.Helper()
	fence := regexp.MustCompile("(?s)```toml\\n(.*?)```")
	for _, m := range fence.FindAllStringSubmatch(readme, -1) {
		if strings.Contains(m[1], "[models]") {
			return m[1]
		}
	}
	t.Fatal("no ```toml block containing [models] found in README.md; if the example moved, point this gate at it rather than deleting it")
	return ""
}
