package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The gate registry is the single source for every release gate's command. These two tests are
// what stop it becoming a fourth opinion alongside ci.yml, the justfile and the prose runbook.
//
// The cost of not having them is measured, not hypothetical: on 2026-08-01 the justfile ran
// `go test ./...` where ci.yml runs `go test -race`, so a data race in internal/proc sat green
// locally for the life of the test and red in CI, and reached a release candidate. A gate that
// is weaker than CI is not a weaker gate. It is a gate that always passes.

// runGates drives the registry, skipping when the toolchain to drive it is absent.
//
// The LookPath guard mirrors scripts/soak_baseline_test.go, which had the convention already;
// this test broke it. Without the guard these ran in `package main` at the repo root -- the
// package all three Test matrix jobs execute via `go test ./...` -- while nothing in .github/
// installs uv. So CI went red on every OS the moment the branch was pushed, and CI red = no
// go-live.
//
// Worse than red: CombinedOutput returns an EMPTY buffer when the binary is missing, so the
// failure read "a release gate has drifted from ci.yml:" with nothing after the colon. Six
// months on, that sends a reader diffing ci.yml against the registry for a defect that does
// not exist, because the real fault -- missing toolchain -- was swallowed into an empty %s.
// Distinguishing "could not run" from "drifted" is the point; a gate that cannot say which is
// worse than one that does not run.
func runGates(t *testing.T, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skipf("uv is not installed on this host, so the gate registry cannot be driven: %v", err)
	}
	out, err := exec.Command("uv", append([]string{"run", "python", "scripts/release_gates.py"}, args...)...).CombinedOutput()
	if err != nil && len(strings.TrimSpace(string(out))) == 0 {
		t.Fatalf("the gate registry produced NO output and failed to run (%v). This is a "+
			"toolchain or script failure, NOT a drifted gate -- do not go looking in ci.yml.", err)
	}
	return string(out), err
}

// TestReleaseGatesMatchCI fails when a CI-mirrored gate's command no longer appears in ci.yml
// or scripts/local-ci.sh. String equality is deliberate: the failure mode is a command that
// drifted by a flag, and that is exactly what string equality catches.
func TestReleaseGatesMatchCI(t *testing.T) {
	out, err := runGates(t, "--parity")
	if err != nil {
		t.Fatalf("a release gate has drifted from ci.yml or scripts/local-ci.sh:\n%s", out)
	}
}

// TestReleaseGatesMatchLocalCI fails when a CI-mirrored gate is missing or commented out in
// scripts/local-ci.sh, which is the gate that runs locally when GitHub Actions is unavailable (KOP-448).
func TestReleaseGatesMatchLocalCI(t *testing.T) {
	out, err := runGates(t, "--parity-local")
	if err != nil {
		t.Fatalf("a release gate has drifted from scripts/local-ci.sh:\n%s", out)
	}
}

// TestReleaseRunbookIsNotStale keeps the runbook generated rather than hand-maintained, the same
// way docs/CONFIG.md is already gated. A hand-copied runbook is how the gates came to live in
// four places that disagreed.
func TestReleaseRunbookIsNotStale(t *testing.T) {
	before, err := exec.Command("git", "diff", "--stat", "--", "docs/release-runbook.md").Output()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	if strings.TrimSpace(string(before)) != "" {
		t.Skip("docs/release-runbook.md already has uncommitted edits; cannot judge staleness")
	}
	if out, err := runGates(t, "--emit-runbook"); err != nil {
		t.Fatalf("regenerating the runbook failed:\n%s", out)
	}
	after, err := exec.Command("git", "diff", "--stat", "--", "docs/release-runbook.md").Output()
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	if strings.TrimSpace(string(after)) != "" {
		t.Fatalf("docs/release-runbook.md is stale against the gate registry. "+
			"Run `just gen-release-runbook` and commit.\n%s", after)
	}
}

// TestReleaseGateClosedVocabulary pins the two implementations of "which blocker statuses count
// as closed" to each other.
//
// There are two, and there has to be: release.yml enforces the gate in CI with jq, and
// scripts/release_gates.py mirrors it so the same gate is runnable locally without a tag. They
// were equal only by coincidence, nothing compared them, and both were equally wrong about the
// data -- 13 blockers across v1.1.0 and v1.2.0 are written "complete", which neither set knew, so
// both read them as OPEN. That never blocked a tag (the gate is scoped to the release being
// tagged) which is exactly why it went unnoticed: a gate that is wrong in the safe direction
// produces no symptom until the day it does.
func TestReleaseGateClosedVocabulary(t *testing.T) {
	yml, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	m := regexp.MustCompile(`IN\(((?:"[a-z-]+",?)+)\)`).FindSubmatch(yml)
	if m == nil {
		t.Fatal("could not find the blocker-status IN(...) list in release.yml: the gate was " +
			"rewritten and this parity test now checks nothing, which is worse than no test")
	}
	fromYML := map[string]bool{}
	for _, q := range regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(string(m[1]), -1) {
		fromYML[q[1]] = true
	}

	py, err := os.ReadFile("scripts/release_gates.py")
	if err != nil {
		t.Fatalf("read release_gates.py: %v", err)
	}
	pm := regexp.MustCompile(`CLOSED = \{([^}]*)\}`).FindSubmatch(py)
	if pm == nil {
		t.Fatal("could not find CLOSED in release_gates.py")
	}
	fromPY := map[string]bool{}
	for _, q := range regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(string(pm[1]), -1) {
		fromPY[q[1]] = true
	}

	if len(fromYML) == 0 || len(fromPY) == 0 {
		t.Fatalf("parsed an empty vocabulary (yml=%d py=%d); the test would pass vacuously",
			len(fromYML), len(fromPY))
	}
	for s := range fromYML {
		if !fromPY[s] {
			t.Errorf("release.yml accepts blocker status %q but release_gates.py does not: the "+
				"local gate would block a tag that CI would allow", s)
		}
	}
	for s := range fromPY {
		if !fromYML[s] {
			t.Errorf("release_gates.py accepts blocker status %q but release.yml does not: the "+
				"local gate would pass a release CI then rejects, which is the worse direction", s)
		}
	}

	// The statuses actually written on blockers must all be understood by the gate. This is the
	// half that matters: two implementations can agree perfectly and still both be wrong about
	// the data, which is precisely what happened.
	files, _ := filepath.Glob("docs/architext/data/releases/v*.json")
	seen := map[string]string{}
	for _, f := range files {
		var doc struct {
			Blockers []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"blockers"`
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if json.Unmarshal(b, &doc) != nil {
			continue
		}
		for _, bl := range doc.Blockers {
			st := bl.Status
			if st == "" {
				st = "open"
			}
			if !fromYML[st] && st != "open" {
				seen[st] = filepath.Base(f) + ":" + bl.ID
			}
		}
	}
	for st, where := range seen {
		t.Errorf("blocker status %q (%s) is in neither the closed vocabulary nor \"open\", so the "+
			"gate silently treats it as open: a typo and a deliberate status are indistinguishable",
			st, where)
	}
}

// Every TAG-phase gate must actually be enforced by release.yml, not merely registered.
//
// The registry's `ci` flag means "mirrored in ci.yml", so TestReleaseGatesMatchCI skips every
// tag-phase gate -- and release.yml was compared against nothing. The release-notes anchor gate
// shipped straight into that hole: its own commit message claimed it "runs as part of the release
// sequence rather than being something to remember", while `grep -c anchor release.yml` returned 0.
// It was registered, documented, runnable, and unenforced. A gate written to stop unenforced claims,
// asserted with an unenforced claim.
//
// Matching on the gate ID keeps this honest without pinning shell formatting: the ID is what the
// registry and the workflow both have to agree on, and a step that no longer names it is a step that
// no longer runs it.
func TestTagPhaseGatesAreEnforcedByReleaseWorkflow(t *testing.T) {
	rawYML, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	// Strip COMMENT lines before matching. The first version of this test matched the whole file
	// and so was satisfied by the explanatory comment above the step -- deleting the actual
	// enforcement left it green. A test that a comment can satisfy is not a test.
	var live []string
	for _, line := range strings.Split(string(rawYML), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		live = append(live, line)
	}
	yml := []byte(strings.Join(live, "\n"))

	py, err := os.ReadFile("scripts/release_gates.py")
	if err != nil {
		t.Fatalf("read release_gates.py: %v", err)
	}
	// Tag-phase gate ids, as declared in the registry.
	ids := regexp.MustCompile(`dict\(id="([a-z0-9-]+)", phase="tag"`).FindAllStringSubmatch(string(py), -1)
	if len(ids) == 0 {
		t.Fatal("found no tag-phase gates in release_gates.py: the registry was restructured and " +
			"this test now checks nothing, which is worse than no test")
	}
	// Gates release.yml enforces inline rather than by invoking the script. Each is enforced, just
	// not by name, so it is listed here deliberately instead of weakening the match for everything.
	enforcedInline := map[string]string{
		"changelog":              "CHANGELOG.md",
		"release-notes":          "=== Release soak suite scorecard ===",
		"soak-audit-heading":     "soak-suite-audit.md",
		"release-truth-blockers": "Open Release Truth blocker", // enforced by inline jq, not by id
	}
	for _, m := range ids {
		id := m[1]
		if marker, inline := enforcedInline[id]; inline {
			if !strings.Contains(string(yml), marker) {
				t.Errorf("tag gate %q is meant to be enforced inline by release.yml via %q, but that "+
					"marker is gone -- the gate is now unenforced", id, marker)
			}
			continue
		}
		if !strings.Contains(string(yml), id) {
			t.Errorf("tag gate %q is registered in release_gates.py but release.yml never names it, "+
				"so nothing enforces it at tag time. A gate that runs only when a human remembers is "+
				"the failure mode these gates exist to prevent.", id)
		}
	}

	// The anchor gate resolves every commit the notes cite and diffs anchor..HEAD, so it needs the
	// repository's history. actions/checkout fetches one commit by default. On 2026-10-16 the
	// v1.7.0 release run failed here with every cited SHA reported as "resolves to no git object":
	// the step had been added after v1.6.0 and had never run in a real release.
	anchorAt := -1
	for i, line := range live {
		if strings.Contains(line, "--check-release-notes-anchor") {
			anchorAt = i
			break
		}
	}
	if anchorAt < 0 {
		t.Fatal("release.yml no longer runs --check-release-notes-anchor")
	}
	checkoutAt := -1
	for i := anchorAt; i >= 0; i-- {
		if strings.Contains(live[i], "uses: actions/checkout") {
			checkoutAt = i
			break
		}
	}
	if checkoutAt < 0 {
		t.Fatal("release.yml runs the anchor gate with no checkout before it")
	}
	stepEnd := len(live)
	for i := checkoutAt + 1; i < len(live); i++ {
		if strings.HasPrefix(strings.TrimSpace(live[i]), "- name:") {
			stepEnd = i
			break
		}
	}
	if !strings.Contains(strings.Join(live[checkoutAt:stepEnd], "\n"), "fetch-depth: 0") {
		t.Errorf("the checkout before the release-notes anchor gate is shallow (no fetch-depth: 0), " +
			"so no cited commit resolves and the gate fails every release")
	}
}

// TestAnchorGateTreatsChangelogAsDocumentation pins which commits may follow the release-notes
// gate anchor. On 2026-10-07 the v1.7.0 tag waited on a full gate rerun (vet through
// embedder-soak, about 45 minutes) for a one-line release-date fix in CHANGELOG.md, because the
// gate counted CHANGELOG.md as code. A changelog edit cannot invalidate a build, test or soak
// measurement, the same as the docs/ and README files the gate already accepts. A code change
// after the anchor must still fail, or the gate stops defending the measured tree.
func TestAnchorGateTreatsChangelogAsDocumentation(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skipf("uv is not installed on this host, so the gate registry cannot be driven: %v", err)
	}
	script, err := filepath.Abs("scripts/release_gates.py")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, body string) {
		t.Helper()
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string) {
		git("add", "-A")
		git("commit", "-q", "-m", msg)
	}
	gate := func() (string, error) {
		cmd := exec.Command("uv", "run", "--no-project", "python", script,
			"--check-release-notes-anchor", "--version", "9.9.9")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	git("init", "-q")
	git("config", "user.email", "gate@test")
	git("config", "user.name", "gate test")
	write("main.go", "package main\n")
	write("CHANGELOG.md", "## [9.9.9] - 2026-01-01\n")
	commit("measured tree")
	anchor := git("rev-parse", "--short=8", "HEAD")
	write("docs/releases/v9.9.9-release-notes.md",
		"<!-- gate-anchor: "+anchor+" -->\n\n- **Measured green at `"+anchor+"`.**\n")
	commit("notes")

	write("CHANGELOG.md", "## [9.9.9] - 2026-01-02\n")
	commit("release date")
	if out, err := gate(); err != nil {
		t.Fatalf("a CHANGELOG.md-only change after the anchor must pass the gate, got %v:\n%s", err, out)
	}

	write("main.go", "package main\n\nfunc main() {}\n")
	commit("code")
	out, err := gate()
	if err == nil || !strings.Contains(out, "main.go") {
		t.Fatalf("a code change after the anchor must fail the gate and name the file, got err=%v:\n%s", err, out)
	}
}

// TestReleaseProcedurePreconditionsAreClassified ensures every numbered precondition in
// docs/testing/release-procedure.md explicitly declares whether it is CI-enforced or a human
// judgment gate, so prose cannot silently masquerade as a mechanical gate (KOP-21).
func TestReleaseProcedurePreconditionsAreClassified(t *testing.T) {
	raw, err := os.ReadFile("docs/testing/release-procedure.md")
	if err != nil {
		t.Fatalf("read release-procedure.md: %v", err)
	}
	text := string(raw)
	start := strings.Index(text, "## Preconditions")
	if start < 0 {
		t.Fatal("missing '## Preconditions' heading in docs/testing/release-procedure.md")
	}
	section := text[start+len("## Preconditions"):]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}

	itemRe := regexp.MustCompile(`(?m)^(\d+)\.\s+(.*)$`)
	matches := itemRe.FindAllStringSubmatch(section, -1)
	if len(matches) < 11 {
		t.Fatalf("expected at least 11 numbered preconditions, found %d", len(matches))
	}
	allowed := []string{
		"`[CI-enforced]`",
		"`[CI-enforced (artifact) + Human judgment]`",
		"`[Human judgment]`",
	}
	for _, m := range matches {
		num, rest := m[1], strings.TrimSpace(m[2])
		ok := false
		for _, tag := range allowed {
			if strings.HasPrefix(rest, tag) {
				ok = true
				break
			}
		}
		if !ok {
			t.Errorf("precondition %s lacks an explicit enforcement classification tag (%s): %q",
				num, strings.Join(allowed, " | "), rest)
		}
	}
}
