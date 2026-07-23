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

// THE FOURTH WAY THE BASELINE WAS INERT, and the first one no existing test could have caught.
//
// The three before it were all "is the seed SELECTED": a flag nothing set, then a branch gated on a
// non-default mode, then a model pin that could not be self-sufficient. Every test above answers
// that question, and all of them pass while this is broken -- because selection was never the
// problem here. The seed was selected, written, and then partly discarded on the way to the daemon.
//
// normalize_provider_sidecar_paths sets providers_file to the isolated copy. append_top_level_setting
// appended it at EOF, and baseline.toml's last table is [models.routing], so in TOML it parsed as
// models.routing.providers_file -- a key nothing reads. The daemon then took core.DefaultConfig's
// ProvidersFile, which is $HOME/.roboticus/providers.toml: the LIVE PRODUCTION pack. The harness
// copied the isolated providers.toml, keystore and machine-id into place, and the daemon ignored all
// of it, reading its routes, endpoints, is_local flags and tiers from the drifting instance #326
// exists to stop depending on.
//
// `config validate` does not object -- a stray key inside a table is silently tolerated -- which is
// why this was invisible to the validator AND to the preflight.
//
// So this test asserts the END STATE rather than the source text: what does the config the daemon
// would actually load say? A test that reads the Python and confirms the seed is chosen cannot tell
// the difference between a value that arrives and one that is swallowed en route.
func TestSoakIsolatedConfigPutsProvidersFileWhereTheDaemonReadsIt(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the harness")
	}
	const script = `
import importlib.util, pathlib, sys, tomllib
spec = importlib.util.spec_from_file_location("soak", "scripts/run-agent-behavior-soak.py")
m = importlib.util.module_from_spec(spec); sys.modules["soak"] = m
try:
    spec.loader.exec_module(m)
except SystemExit:
    pass
content = pathlib.Path("testdata/soak/baseline.toml").read_text()
out = m.normalize_provider_sidecar_paths(content, pathlib.Path("/tmp/SOAK_ISOLATED/.roboticus"))
parsed = tomllib.loads(out)
print("TOP=%s" % parsed.get("providers_file"))
print("NESTED=%s" % parsed.get("models", {}).get("routing", {}).get("providers_file"))
`
	cmd := exec.Command("uv", "run", "python", "-c", script)
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("cannot run the harness on this host: %v\n%s", err, out)
	}
	text := string(out)

	const want = "TOP=/tmp/SOAK_ISOLATED/.roboticus/providers.toml"
	if !strings.Contains(text, want) {
		t.Errorf("the isolated config must set providers_file at TOP LEVEL, where core.Config reads "+
			"it. Without it the daemon falls back to $HOME/.roboticus/providers.toml -- the live "+
			"production pack -- and the soak is not reproducible at all.\nwant %q in:\n%s", want, text)
	}
	if !strings.Contains(text, "NESTED=None") {
		t.Errorf("providers_file must NOT land under [models.routing]; nothing reads that key, and "+
			"its presence is what made the fallback silent.\ngot:\n%s", text)
	}
}

// The general form, because the defect was never about providers_file. Any top-level key inserted
// into a file that ends in a table was swallowed by that table, so pinning only the one key that
// exposed it would leave the next one to be found the same way.
func TestSoakTopLevelSettingIsInsertedBeforeTheFirstTable(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the harness")
	}
	const script = `
import importlib.util, sys, tomllib
spec = importlib.util.spec_from_file_location("soak", "scripts/run-agent-behavior-soak.py")
m = importlib.util.module_from_spec(spec); sys.modules["soak"] = m
try:
    spec.loader.exec_module(m)
except SystemExit:
    pass
out = m.append_top_level_setting("[a]\nx = 1\n", "k", "v")
print("PARSED=%s" % tomllib.loads(out))
`
	cmd := exec.Command("uv", "run", "python", "-c", script)
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("cannot run the harness on this host: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "PARSED={'k': 'v', 'a': {'x': 1}}") {
		t.Errorf("a top-level key must parse at top level even when the file ends in a table; "+
			"appending at EOF puts it INSIDE that table, where nothing reads it.\ngot:\n%s", out)
	}
}
