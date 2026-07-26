package skills

import (
	"strings"
	"testing"
)

// TestLoadBuiltin_ShipsWebInteractionMethod proves the framework ships the web-interaction-method
// competency skill embedded in the binary — so every instance has it with no setup — and that it
// parses through the same instruction path as user skills (frontmatter, triggers, non-empty body).
func TestLoadBuiltin_ShipsWebInteractionMethod(t *testing.T) {
	builtins := LoadBuiltin()
	if len(builtins) == 0 {
		t.Fatal("no builtin skills embedded")
	}
	var web *Skill
	for _, s := range builtins {
		if s.Name() == "web-interaction-method" {
			web = s
		}
	}
	if web == nil {
		t.Fatal("web-interaction-method builtin skill is not shipped")
	}
	if web.Type != Instruction {
		t.Fatalf("type = %v, want Instruction", web.Type)
	}
	if len(web.Triggers()) < 3 {
		t.Fatalf("triggers not parsed: %v", web.Triggers())
	}
	if !strings.Contains(web.Body, "PRIMARY") || !strings.Contains(web.Body, "FALLBACK") {
		t.Fatal("builtin body missing the native-primary / fallback method guidance")
	}
	if !strings.HasPrefix(web.SourcePath, "builtin:") {
		t.Fatalf("builtin skill should record a builtin: source marker, got %q", web.SourcePath)
	}
}

// The PDF competency ships with the binary because the gap it closes is invisible until it bites:
// read_file on a PDF reports SUCCESS and returns binary, so an agent without this skill does not
// learn it needs a different approach until it has already wasted calls guessing. Observed on a live
// run, the agent spent roughly ten tool calls probing for pdftotext/mutool/fitz and attempting three
// package installs on the host, one of them with a force flag for a managed Python.
func TestLoadBuiltin_ShipsPDFToMarkdown(t *testing.T) {
	var pdf *Skill
	for _, s := range LoadBuiltin() {
		if s.Name() == "pdf-to-markdown" {
			pdf = s
		}
	}
	if pdf == nil {
		t.Fatal("pdf-to-markdown builtin skill is not shipped")
	}
	if pdf.Type != Instruction {
		t.Fatalf("type = %v, want Instruction", pdf.Type)
	}
	if len(pdf.Triggers()) < 3 {
		t.Fatalf("triggers not parsed: %v", pdf.Triggers())
	}
	// The extraction command must be present and must resolve its dependency into a throwaway
	// environment. A skill that taught the agent to install onto the host would encode the very
	// behaviour it exists to prevent.
	if !strings.Contains(pdf.Body, "uv run --with pypdf") {
		t.Fatal("builtin body missing the host-clean extraction command")
	}
	// The honest-failure path is half the value: a scanned PDF cannot be extracted by any library,
	// so the agent must recognise it and say so rather than retrying or guessing at the contents.
	if !strings.Contains(pdf.Body, "NO_TEXT_LAYER") {
		t.Fatal("builtin body missing the scanned/image-only PDF failure path")
	}
	if !strings.HasPrefix(pdf.SourcePath, "builtin:") {
		t.Fatalf("builtin skill should record a builtin: source marker, got %q", pdf.SourcePath)
	}
}
