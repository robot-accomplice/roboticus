// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseWikiLink(t *testing.T) {
	cases := []struct {
		raw     string
		target  string
		display string
		heading string
	}{
		{"[[Note]]", "Note", "Note", ""},
		{"[[Note|Custom]]", "Note", "Custom", ""},
		{"[[Note#Section]]", "Note", "Note", "Section"},
		{"[[Note#Section|Custom]]", "Note", "Custom", "Section"},
		{"[[]]", "", "", ""},
	}
	for _, tc := range cases {
		wl := ParseWikiLink(tc.raw)
		if wl.Target != tc.target {
			t.Errorf("ParseWikiLink(%q).Target = %q, want %q", tc.raw, wl.Target, tc.target)
		}
		if wl.Display != tc.display {
			t.Errorf("ParseWikiLink(%q).Display = %q, want %q", tc.raw, wl.Display, tc.display)
		}
		if wl.Heading != tc.heading {
			t.Errorf("ParseWikiLink(%q).Heading = %q, want %q", tc.raw, wl.Heading, tc.heading)
		}
	}
}

func TestTitleFromFilename(t *testing.T) {
	cases := []struct {
		name, want string
	}{
		{"My Note.md", "My Note"},
		{"simple.md", "simple"},
		{"no-extension", "no-extension"},
		{"dotted.file.name.md", "dotted.file.name"},
	}
	for _, tc := range cases {
		got := titleFromFilename(tc.name)
		if got != tc.want {
			t.Errorf("titleFromFilename(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseFrontmatter(t *testing.T) {
	content := `---
title: My Note
tags: projects
author: test
---
# Content here`

	fm := parseFrontmatter(content)
	if fm["title"] != "My Note" {
		t.Errorf("title = %q", fm["title"])
	}
	if fm["tags"] != "projects" {
		t.Errorf("tags = %q", fm["tags"])
	}
	if fm["author"] != "test" {
		t.Errorf("author = %q", fm["author"])
	}
}

func TestParseFrontmatter_NoFrontmatter(t *testing.T) {
	fm := parseFrontmatter("# Just a heading\nSome content")
	if len(fm) != 0 {
		t.Errorf("expected empty map for no frontmatter, got %d entries", len(fm))
	}
}

func TestExtractTags(t *testing.T) {
	content := "Some text #project and #todo and #project again"
	tags := extractTags(content)
	if len(tags) != 2 {
		t.Errorf("expected 2 unique tags, got %d: %v", len(tags), tags)
	}
	tagSet := make(map[string]bool)
	for _, tag := range tags {
		tagSet[tag] = true
	}
	if !tagSet["project"] || !tagSet["todo"] {
		t.Errorf("expected project and todo tags, got %v", tags)
	}
}

func TestExtractTags_NoTags(t *testing.T) {
	tags := extractTags("No tags here at all")
	if len(tags) != 0 {
		t.Errorf("expected 0 tags, got %d", len(tags))
	}
}

func TestExtractWikiLinkTargets(t *testing.T) {
	content := "See [[Note A]] and [[Note B#Section]] for details."
	targets := extractWikiLinkTargets(content)
	if len(targets) != 2 {
		t.Errorf("expected 2 targets, got %d: %v", len(targets), targets)
	}
}

func TestObsidianVault_ScanAndQuery(t *testing.T) {
	dir := t.TempDir()

	// Create test notes.
	_ = os.WriteFile(filepath.Join(dir, "Note A.md"), []byte(`---
title: Note Alpha
tags: project
---
# Note Alpha
Content of note A with #todo tag and link to [[Note B]].
`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Note B.md"), []byte(`# Note B
Content of note B with [[Note A]] backlink.
`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "ignore.txt"), []byte("not a note"), 0o644)

	// Create a hidden dir that should be skipped.
	_ = os.MkdirAll(filepath.Join(dir, ".obsidian"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, ".obsidian", "config.md"), []byte("# Config"), 0o644)

	vault := NewObsidianVault(ObsidianConfig{VaultPath: dir})
	if vault.Root() != dir {
		t.Errorf("Root() = %q, want %q", vault.Root(), dir)
	}

	if err := vault.Scan(); err != nil {
		t.Fatalf("Scan() error: %v", err)
	}

	if vault.NoteCount() != 2 {
		t.Errorf("NoteCount() = %d, want 2", vault.NoteCount())
	}

	// ResolveWikiLink.
	path, ok := vault.ResolveWikiLink("Note Alpha")
	if !ok {
		t.Error("should resolve 'Note Alpha'")
	}
	if path != "Note A.md" {
		t.Errorf("resolved path = %q, want 'Note A.md'", path)
	}

	// ResolveWikiLink with heading anchor.
	_, ok = vault.ResolveWikiLink("Note Alpha#section")
	if !ok {
		t.Error("should resolve 'Note Alpha#section' by stripping anchor")
	}

	// Unresolvable link.
	_, ok = vault.ResolveWikiLink("Nonexistent")
	if ok {
		t.Error("should not resolve nonexistent note")
	}

	// GetBacklinks.
	backlinks := vault.GetBacklinks("Note B")
	if len(backlinks) == 0 {
		t.Error("Note B should have backlinks from Note A")
	}

	// SearchNotes.
	results := vault.SearchNotes("Alpha", 10)
	if len(results) == 0 {
		t.Error("search for 'Alpha' should find Note A")
	}

	// SearchNotes with default limit.
	results = vault.SearchNotes("Content", 0)
	if len(results) == 0 {
		t.Error("search for 'Content' should find notes")
	}

	// ReadNote.
	note := vault.ReadNote("Note B.md")
	if note == nil {
		t.Error("ReadNote should find Note B.md")
	}

	// ReadNote nonexistent.
	if vault.ReadNote("nope.md") != nil {
		t.Error("ReadNote for nonexistent should return nil")
	}

	// ListAllTags.
	tags := vault.ListAllTags()
	if len(tags) == 0 {
		t.Error("should find tags in vault")
	}
}

func TestObsidianVault_EmptyRoot(t *testing.T) {
	vault := NewObsidianVault(ObsidianConfig{VaultPath: ""})
	if err := vault.Scan(); err != nil {
		t.Errorf("Scan on empty root should not error, got %v", err)
	}
	if vault.NoteCount() != 0 {
		t.Errorf("empty vault should have 0 notes, got %d", vault.NoteCount())
	}
}

func TestObsidianVault_IgnoreDirs(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "templates"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "templates", "template.md"), []byte("# Template"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "real.md"), []byte("# Real Note"), 0o644)

	vault := NewObsidianVault(ObsidianConfig{
		VaultPath:  dir,
		IgnoreDirs: []string{"templates"},
	})
	if err := vault.Scan(); err != nil {
		t.Fatalf("Scan error: %v", err)
	}
	if vault.NoteCount() != 1 {
		t.Errorf("NoteCount = %d, want 1 (templates should be ignored)", vault.NoteCount())
	}
}

// ---------------------------------------------------------------------------
// Knowledge graph tests (0%)
// ---------------------------------------------------------------------------

// A vault scan reads every note into memory, so one oversized file (an export, a pasted log) must be
// skipped rather than loaded whole. Smaller notes in the same vault still index.
func TestObsidianVault_ScanSkipsOversizedNote(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Small.md"), []byte("# Small\n#keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, maxObsidianNoteBytes+1)
	if err := os.WriteFile(filepath.Join(dir, "Huge.md"), big, 0o644); err != nil {
		t.Fatal(err)
	}

	v := NewObsidianVault(ObsidianConfig{VaultPath: dir})
	if err := v.Scan(); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if v.ReadNote("Huge.md") != nil {
		t.Fatal("note over maxObsidianNoteBytes was indexed; want it skipped")
	}
	if v.ReadNote("Small.md") == nil {
		t.Fatal("small note was not indexed")
	}
}
