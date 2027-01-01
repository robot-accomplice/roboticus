package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The config domain must SURFACE unsupported keys, and must not comment them without confirmation.
//
// THE GAP THIS CLOSES: the detector (KOP-91 (#324)) shipped with no caller, which is indistinguishable from
// not shipping it. This drives the real configDomain rather than core.CommentOutUnsupportedKeys, so
// deleting the wiring fails here even though the core unit tests stay green.
func TestConfigDomain_ProposesUnsupportedKeysWithoutWriting(t *testing.T) {
	const original = "[agent]\nname = \"duncan\"\nnmae = \"typo\"\n"
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(original), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	report, err := configDomain{path: path}.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}

	var found bool
	for _, a := range report.Proposed {
		if strings.Contains(a.Summary, "agent.nmae") {
			found = true
			if !strings.Contains(a.Reversal, "commented out, not deleted") {
				t.Errorf("the proposal does not tell the operator the line is preserved: %q", a.Reversal)
			}
		}
	}
	if !found {
		t.Errorf("the domain did not surface the unsupported key; the detector is not wired: %+v", report.Proposed)
	}

	// A propose pass must never mutate the operator's config.
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Errorf("the PROPOSE pass modified the config:\n%s", got)
	}
}

// The confirmed apply comments the key and reports having done so.
func TestConfigDomain_ConfirmedApplyCommentsTheKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[agent]\nname = \"duncan\"\nnmae = \"typo\"\n"), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	report, err := configDomain{path: path}.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("Repair(apply): %v", err)
	}

	var reported bool
	for _, a := range report.Applied {
		if strings.Contains(a.Summary, "agent.nmae") {
			reported = true
		}
	}
	if !reported {
		t.Errorf("the apply did not report commenting the key: %+v", report.Applied)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "# nmae") {
		t.Errorf("the key was not commented out:\n%s", out)
	}
	if !strings.Contains(string(out), "typo") {
		t.Error("the operator's value was destroyed rather than preserved behind a comment")
	}
}

// A deprecated key that the loader still carries is described as REPLACED, not as having no effect.
//
// THE DEFECT THIS CLOSES: agent.tool_result_context_bytes still sets the tool-result limit (the loader
// converts it), but the proposal said "no such setting, so it has no effect" and the commented line
// carried the same marker. An operator reading either would think the value never mattered. Every
// text the operator sees must name the replacement instead.
func TestConfigDomain_DeprecatedKeyIsDescribedAsReplaced(t *testing.T) {
	const replacement = "agent.tool_result_context_tokens"
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[agent]\ntool_result_context_bytes = 8000\n"), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	proposed, err := configDomain{path: path}.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("Repair(propose): %v", err)
	}
	applied, err := configDomain{path: path}.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("Repair(apply): %v", err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	texts := map[string]string{"file": string(out)}
	for _, a := range proposed.Proposed {
		if strings.Contains(a.Summary, "tool_result_context_bytes") {
			texts["proposal"] = a.Summary
		}
	}
	for _, a := range applied.Applied {
		if strings.Contains(a.Summary, "tool_result_context_bytes") {
			texts["applied"] = a.Summary
		}
	}
	for _, where := range []string{"proposal", "applied", "file"} {
		text, ok := texts[where]
		if !ok {
			t.Errorf("no %s text mentions the deprecated key", where)
			continue
		}
		if !strings.Contains(text, replacement) {
			t.Errorf("%s text does not name the replacement %s: %q", where, replacement, text)
		}
		if strings.Contains(text, "no such setting") {
			t.Errorf("%s text says the carried key has no such setting: %q", where, text)
		}
	}
}
