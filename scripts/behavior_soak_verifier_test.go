// Code organization: test file split by responsibility (~500-line cap).
package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBehaviorSoakVerifier_ZeroMarkdownClaimIgnoresVersionedFilenames(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
cases = {
  "versioned_filename": mod.explicit_zero_markdown_claim("docs/releases/v1.1.0-release-notes.md and 111 markdown files"),
  "direct_zero": mod.explicit_zero_markdown_claim("0 markdown files found"),
  "word_zero": mod.explicit_zero_markdown_claim("zero markdown files were present"),
  "count_zero": mod.explicit_zero_markdown_claim("Count: 0 markdown files"),
}
print(json.dumps(cases, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("zero markdown verifier probe failed: %v\n%s", err, out)
	}
	var got map[string]bool
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal verifier probe: %v\n%s", err, out)
	}
	if got["versioned_filename"] {
		t.Fatalf("versioned filename was misclassified as zero markdown claim: %s", out)
	}
	for _, name := range []string{"direct_zero", "word_zero", "count_zero"} {
		if !got[name] {
			t.Fatalf("%s was not classified as an explicit zero markdown claim: %s", name, out)
		}
	}
}

func TestBehaviorSoakVerifier_BlockedContinuityAcceptsNeverWritten(t *testing.T) {
	testDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("cwd: %v", err)
	}
	scriptPath := filepath.Join(testDir, "run-agent-behavior-soak.py")
	py := `
import importlib.util, json, pathlib, sys
script = pathlib.Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("behavior_soak", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
ok, detail = mod.check_continuity_after_blocked_execution({}, "No change — the note was never written. The continuity-under-interruption recommendation remains to preserve working state.")
print(json.dumps({"ok": ok, "detail": detail}, sort_keys=True))
`
	cmd := exec.Command("python3", "-c", py, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("blocked continuity verifier probe failed: %v\n%s", err, out)
	}
	var got struct {
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal verifier probe: %v\n%s", err, out)
	}
	if !got.OK {
		t.Fatalf("never-written continuity response rejected: %s\n%s", got.Detail, out)
	}
}
