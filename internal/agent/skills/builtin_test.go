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
