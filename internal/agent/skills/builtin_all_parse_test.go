package skills

import (
	"strings"
	"testing"
)

// TestLoadBuiltin_EveryEmbeddedSkillParses is the permanent guard against a
// SILENT-SKIP hole: LoadBuiltin logs a warning and drops a builtin whose
// frontmatter fails to parse (e.g. a YAML colon-space in the description), so a
// malformed shipped skill vanishes with no failure anywhere. The per-skill test
// only checks one known skill, which cannot catch a NEW builtin that never
// loaded. This asserts the whole embedded set: the count actually returned must
// equal the number of embedded .md files (nothing dropped), and every returned
// skill must have a name, at least one trigger, and a non-empty body. Adding a
// malformed builtin now fails CI instead of shipping an invisible no-op.
func TestLoadBuiltin_EveryEmbeddedSkillParses(t *testing.T) {
	entries, err := builtinSkillFS.ReadDir("builtin")
	if err != nil {
		t.Fatalf("read embedded builtin dir: %v", err)
	}
	var embedded int
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			embedded++
		}
	}
	if embedded == 0 {
		t.Fatal("no embedded builtin .md files found — the embed directive is broken")
	}

	loaded := LoadBuiltin()
	if len(loaded) != embedded {
		t.Fatalf("SILENT SKIP: %d embedded builtin .md files but LoadBuiltin returned %d — a builtin failed to parse and was dropped with only a log warning; fix its frontmatter",
			embedded, len(loaded))
	}

	for _, s := range loaded {
		if strings.TrimSpace(s.Name()) == "" {
			t.Errorf("%s: empty name (frontmatter misparsed)", s.SourcePath)
		}
		if len(s.Triggers()) == 0 {
			t.Errorf("%s: no triggers parsed", s.Name())
		}
		if strings.TrimSpace(s.Body) == "" {
			t.Errorf("%s: empty body", s.Name())
		}
	}
}
