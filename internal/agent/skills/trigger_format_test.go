package skills

import (
	"os"
	"path/filepath"
	"testing"
)

// TestValidate_TriggersListShorthand proves both `triggers: [list]` and
// `triggers: {keywords: [...]}` are accepted (the 12 GM-pack skills used the list
// form and were silently dropped before the Trigger.UnmarshalYAML fix).
func TestValidate_TriggersListShorthand(t *testing.T) {
	dir := t.TempDir()
	list := filepath.Join(dir, "list.md")
	if err := os.WriteFile(list, []byte("---\nname: dice-rolling\ndescription: dice mechanics\ntriggers:\n  - \"roll dice\"\n  - \"advantage\"\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Validate(list); err != nil {
		t.Fatalf("list-form triggers should be valid, got: %v", err)
	}
	sk, err := NewLoader().loadFile(list)
	if err != nil {
		t.Fatalf("load list-form: %v", err)
	}
	if len(sk.Triggers()) != 2 || sk.Triggers()[0] != "roll dice" {
		t.Fatalf("list-form keywords not parsed: %v", sk.Triggers())
	}

	nested := filepath.Join(dir, "nested.md")
	if err := os.WriteFile(nested, []byte("---\nname: n\ndescription: d\ntriggers:\n  keywords:\n    - foo\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	sk2, err := NewLoader().loadFile(nested)
	if err != nil {
		t.Fatalf("nested-form should still load: %v", err)
	}
	if len(sk2.Triggers()) != 1 || sk2.Triggers()[0] != "foo" {
		t.Fatalf("nested-form keywords not parsed: %v", sk2.Triggers())
	}
}
