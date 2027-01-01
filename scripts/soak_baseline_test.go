package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// WHY: the baseline is only reproducible if it works on a clean machine. It previously pinned
// "ollama/qwen3:14b" -- an external runtime this repository does not ship and which is not
// installed on every box that runs a soak. That satisfied the coherence validator while breaking
// the file's whole purpose: a soak that fails because ollama is missing is the phantom
// environment failure KOP-93 (#326) exists to eliminate.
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
// of it, reading its routes, endpoints, is_local flags and tiers from the drifting instance KOP-93 (#326)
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
	text := runHarness(t, script)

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
	text := runHarness(t, script)
	if !strings.Contains(text, "PARSED={'k': 'v', 'a': {'x': 1}}") {
		t.Errorf("a top-level key must parse at top level even when the file ends in a table; "+
			"appending at EOF puts it INSIDE that table, where nothing reads it.\ngot:\n%s", text)
	}
}

// THE SEED IS SELECTED BY DEFAULT, IN THE DEFAULT SERVER MODE — asserted by RUNNING the selection.
//
// This replaces two tests that read run-agent-behavior-soak.py as text and matched
// `SOAK_BASELINE = os.environ.get("SOAK_BASELINE", "seed")` and the ordering of two `if` branches.
// Those assertions were the same anti-pattern this codebase rejects everywhere else, and the cost
// was not hypothetical: they were GREEN throughout KOP-136 (#370), when the seed was selected exactly as they
// described and then partly discarded on the way to the daemon. String-matching the source proves
// the code says something, never that it does it.
//
// The baseline has been inert four times. Three were selection failures, which these tests would
// now catch by actually selecting; the fourth was not, which is why the end-state tests above exist
// alongside this one.
//
// The discriminator is a planted decoy: REAL_CONFIG is pointed at a config with an unmistakable
// primary. With the default environment — no SOAK_BASELINE, no SOAK_SERVER_MODE — the emitted
// config must be the seed's and never the decoy's. A regression that re-gates the seed behind a
// non-default mode fails here, because the decoy arrives instead.
func TestSoakDefaultEnvironmentSelectsTheSeedNotTheLiveConfig(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the harness")
	}
	const script = `
import importlib.util, pathlib, sys, tempfile, tomllib
spec = importlib.util.spec_from_file_location("soak", "scripts/run-agent-behavior-soak.py")
m = importlib.util.module_from_spec(spec); sys.modules["soak"] = m
try:
    spec.loader.exec_module(m)
except SystemExit:
    pass

tmp = pathlib.Path(tempfile.mkdtemp())
# A REALISTIC decoy: the canonical seed with only models.primary changed. A two-line stand-in
# made the harness raise before it ever reached the config, so the discriminator below never
# actually fired -- the test failed for the wrong reason under mutation, which is its own kind of
# green light. The decoy has to be something the harness can genuinely process.
decoy = tmp / "live.toml"
seed_text = pathlib.Path("testdata/soak/baseline.toml").read_text()
seed_primary = tomllib.loads(seed_text)["models"]["primary"]
# The decoy primary must still look like a LOCAL route, or enforce_release_soak_model_route
# rejects it and the harness raises before the discriminator is reached -- which is what a
# bare "DECOY-LIVE-CONFIG" did. Same provider prefix, unmistakable model name.
decoy_primary = seed_primary.rsplit("/", 1)[0] + "/DECOY-LIVE-CONFIG.gguf"
decoy.write_text(seed_text.replace(seed_primary, decoy_primary))
m.REAL_CONFIG = decoy               # stand in for the drifting live instance
src = tmp / "src"; src.mkdir()
iso = tmp / "iso"; iso.mkdir()

out = m.build_isolated_config("fresh", src, iso, "127.0.0.1", 18999)
parsed = tomllib.loads(pathlib.Path(out).read_text())
print("PRIMARY=%s" % parsed.get("models", {}).get("primary"))
print("BASELINE=%s" % m.SOAK_BASELINE)
print("MODE_DEFAULT=%s" % m.os.environ.get("SOAK_SERVER_MODE", "fresh"))
`
	// The default environment is the whole point: anything set here would test a configuration
	// nobody runs.
	text := runHarness(t, script)

	if strings.Contains(text, "DECOY-LIVE-CONFIG") {
		t.Fatalf("with the DEFAULT environment the soak copied the live config instead of the "+
			"canonical seed. That is how this baseline spent three separate releases inert.\n%s", text)
	}
	if !strings.Contains(text, "BASELINE=seed") {
		t.Errorf("SOAK_BASELINE must DEFAULT to the canonical seed; a baseline nobody opts into is "+
			"inert.\n%s", text)
	}
	if !strings.Contains(text, "MODE_DEFAULT=fresh") {
		t.Errorf("the default server mode changed; re-check that the seed still covers it.\n%s", text)
	}

	// And it must be the SEED specifically, not merely "not the decoy".
	seed, err := os.ReadFile(filepath.Join("..", "testdata", "soak", "baseline.toml"))
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	want := ""
	for _, line := range strings.Split(string(seed), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "primary") {
			_, v, _ := strings.Cut(line, "=")
			want = strings.Trim(strings.TrimSpace(v), `"`)
			break
		}
	}
	if want == "" {
		t.Fatal("the baseline no longer declares models.primary; this test cannot discriminate")
	}
	if !strings.Contains(text, "PRIMARY="+want) {
		t.Errorf("the emitted config's primary must be the seed's (%q); got:\n%s", want, text)
	}
}

// runHarness executes a snippet against the real soak harness and returns its output.
//
// It SKIPS only when this host cannot run the harness at all — no `uv` — and FAILS on anything else.
// The distinction is the whole point: an earlier version skipped on any non-zero exit, and a
// mutation that reintroduced a shipped regression (re-gating the seed behind `mode == "clone"`)
// made the harness raise, which the test then reported as a skip. A green run over a reintroduced
// defect is the exact class these tests exist to catch, so swallowing the harness's own failure is
// not a convenience, it is the bug.
func runHarness(t *testing.T, script string) string {
	t.Helper()
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skipf("uv is not installed on this host, so the harness cannot be driven: %v", err)
	}
	cmd := exec.Command("uv", "run", "python", "-c", script)
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the soak harness failed to run. That is a FAILURE, not a skip: the harness "+
			"raising is one of the outcomes this test is here to detect.\n%v\n%s", err, out)
	}
	return string(out)
}

// The baseline's own header must not contradict what the harness does. It did: the file said the
// seed was "opt-in during the introduction phase" with "the default remains the live instance",
// while SOAK_BASELINE had already defaulted to "seed". A reader consulting the canonical baseline
// -- the artifact KOP-93 (#326) exists to define -- came away with the reverse of what runs, which is the
// doc/code mismatch KOP-93 (#326) is about, inside KOP-93 (#326)'s own output.
func TestSoakBaselineHeaderDoesNotContradictTheDefault(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "soak", "baseline.toml"))
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	header := string(data)
	if i := strings.Index(header, "\n[agent]"); i > 0 {
		header = header[:i]
	}
	for _, claim := range []string{
		"the default remains the live instance",
		"Opt-in during the introduction phase",
		"then the default flips to seed",
	} {
		if strings.Contains(header, claim) {
			t.Errorf("the baseline header still claims %q, but SOAK_BASELINE defaults to \"seed\" and "+
				"this file IS what a soak clones from. A canonical artifact that describes the "+
				"opposite of what runs is worse than an undocumented one.", claim)
		}
	}
	src, err := os.ReadFile(filepath.Join("run-agent-behavior-soak.py"))
	if err != nil {
		t.Fatalf("read soak script: %v", err)
	}
	if !strings.Contains(string(src), `SOAK_BASELINE", "seed"`) {
		t.Fatal("SOAK_BASELINE no longer defaults to seed; the header's claim and this assertion " +
			"must be revisited together, or the file will start lying in the other direction")
	}
}
