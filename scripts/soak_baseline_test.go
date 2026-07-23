package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The canonical soak baseline is the fix for #326 failure mode 5: test against a
// version-controlled reproducible starting point, not a drifting live instance. Two things have
// to hold for that to mean anything, and both had already failed once.

// WHY: the baseline shipped behind SOAK_BASELINE=seed and NOTHING ever set it -- not scripts, not
// the justfile, not CI -- so every soak kept running against the live config the issue exists to
// stop using. An opt-in fix for a default-path problem is not a fix, and the only way that stays
// true is if the default itself is asserted.
func TestSoakBaselineDefaultsToTheCanonicalSeed(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("run-agent-behavior-soak.py"))
	if err != nil {
		t.Fatalf("read soak script: %v", err)
	}
	const want = `SOAK_BASELINE = os.environ.get("SOAK_BASELINE", "seed")`
	if !strings.Contains(string(src), want) {
		t.Errorf("the soak baseline must DEFAULT to the canonical seed; expected %q.\n\n"+
			"A baseline nobody opts into is inert: that is exactly how this one spent its "+
			"introduction while every soak ran against the drifting live config.", want)
	}
}

// WHY: the baseline is only reproducible if it works on a clean machine. It previously pinned
// "ollama/qwen3:14b" -- an external runtime this repository does not ship and which is not
// installed on every box that runs a soak. That satisfied the coherence validator while breaking
// the file's whole purpose: a soak that fails because ollama is missing is the phantom
// environment failure #326 exists to eliminate.
//
// The bundled chat host has no such dependency: the runtime fetches and verifies its own pinned
// GGUF. This pins that property so the baseline cannot drift back onto external software.
func TestSoakBaselineDependsOnNoExternalRuntime(t *testing.T) {
	path := filepath.Join("..", "testdata", "soak", "baseline.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	text := string(data)

	primary := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "primary") {
			primary = line
			break
		}
	}
	if primary == "" {
		t.Fatal("baseline names no primary model")
	}
	// The framework provisions the bundled host itself; every other route needs software or a
	// network credential the repository cannot guarantee on a clean machine.
	if !strings.Contains(primary, "bundled-llama.cpp/") {
		t.Errorf("baseline primary must be the self-provisioning bundled chat host, got %q.\n\n"+
			"A baseline whose default route depends on software this repository does not ship "+
			"(ollama, a cloud provider) is not reproducible, and a soak that fails for its "+
			"absence is a phantom failure.", strings.TrimSpace(primary))
	}
	// A bundled primary with the host disabled is the exact v1.6.0 littlelamb failure.
	if !strings.Contains(text, "enable = true") {
		t.Error("baseline pins the bundled host but never enables it: that is the v1.6.0 " +
			"failure (600s timeout on a host that could never start)")
	}
	// Unpinned, the host serves a packaged floor model and reports success while serving
	// something else entirely.
	//
	// This asserts on the SETTING with a non-empty value, not on the word appearing anywhere:
	// the first version matched "sha256" in this file's own explanatory comment, so deleting the
	// actual pin left the test green. An assertion that a comment can satisfy tests the comment.
	if !hasNonEmptySetting(text, "sha256") {
		t.Error("baseline's GGUF must be pinned by a non-empty sha256 digest, or a seed run " +
			"cannot promise the same weights: an unpinned host silently serves its packaged floor model")
	}
	for _, key := range []string{"repo", "file"} {
		if !hasNonEmptySetting(text, key) {
			t.Errorf("baseline's GGUF must pin %q: a partial pin cannot resolve the same artifact twice", key)
		}
	}
}

// The baseline states its own invariant: it must pass the same coherence validation that guards
// real users. A baseline that cannot load is worse than none, because it fails at soak time.
func TestSoakBaselineValidatesAgainstTheRealValidator(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles and runs the CLI")
	}
	cmd := exec.Command("go", "run", ".", "--config",
		filepath.Join("testdata", "soak", "baseline.toml"), "--quiet", "config", "validate")
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the canonical baseline must pass config validate, got: %v\n%s", err, out)
	}
}

// hasNonEmptySetting reports whether the TOML assigns key a non-empty quoted value. It matches the
// ASSIGNMENT, never a mention: a key named in a comment is documentation, not configuration.
func hasNonEmptySetting(text, key string) bool {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || !strings.HasPrefix(trimmed, key) {
			continue
		}
		_, value, found := strings.Cut(trimmed, "=")
		if !found {
			continue
		}
		if strings.Trim(strings.TrimSpace(value), `"'`) != "" {
			return true
		}
	}
	return false
}

// WHY THIS EXISTS SEPARATELY FROM THE DEFAULT CHECK: the baseline has now been inert three times
// for three different reasons -- shipped behind a flag nothing set; then the flag defaulted on but
// the branch consuming it was gated on `mode == "clone"` while SOAK_SERVER_MODE defaults to
// "fresh", so the default suite still copied the live config.
//
// Asserting the flag's default proves nothing about whether the seed is REACHED. This asserts the
// consuming branch is not gated behind a non-default mode.
func TestSoakSeedAppliesToTheDefaultServerMode(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("run-agent-behavior-soak.py"))
	if err != nil {
		t.Fatalf("read soak script: %v", err)
	}
	text := string(src)

	// The default server mode. If this ever changes, the assertion below must be revisited
	// rather than silently describing a mode nobody runs.
	if !strings.Contains(text, `SOAK_SERVER_MODE", "fresh"`) {
		t.Fatal("default SOAK_SERVER_MODE changed: re-check that the seed branch still covers it")
	}
	// The config-selection branch must key on the BASELINE first, so the seed applies whatever
	// the server mode is. A `if mode == "clone":` wrapper around the seed is the exact regression
	// this catches.
	idx := strings.Index(text, "def build_isolated_config")
	if idx < 0 {
		t.Fatal("build_isolated_config not found")
	}
	body := text[idx:]
	if end := strings.Index(body, "\ndef "); end > 0 {
		body = body[:end]
	}
	seedAt := strings.Index(body, `if SOAK_BASELINE == "seed":`)
	cloneAt := strings.Index(body, `elif mode == "clone":`)
	if seedAt < 0 {
		t.Fatal("build_isolated_config no longer selects the canonical seed at all")
	}
	if cloneAt < 0 || cloneAt < seedAt {
		t.Error("the seed must be selected BEFORE any server-mode branch, or it applies only to " +
			"a non-default mode and the canonical baseline goes unused again -- which has now " +
			"happened three times")
	}
}
