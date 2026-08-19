package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Soak working directories must live under the operator's home, never /tmp or TMPDIR.
//
// RECORDED, twice. 2026-08-14: a battery stage failed its release gate, correctly retained its
// state.db and server log, SAID SO in the log -- and roughly three hours later the OS had reclaimed
// the whole tree, taking an earlier run's evidence with it. 2026-08-19: a baseline-primary failure
// could not be root-caused at all, because the isolated instance root holding the daemon's boot log
// lived in TMPDIR via tempfile's default and was gone by the time anyone looked. Both times the
// evidence for an ABSOLUTE release gate sat somewhere with a cleanup policy of its own.
//
// The first fix moved only SOAK_FAILURE_DIR. That is the copy made AFTER a failure; the originals
// -- instance roots, backups, extraction scratch -- stayed in TMPDIR, which is where the evidence
// actually lives while a run is in flight. This ratchet covers the originals too, so the rule
// cannot be half-applied again.
func TestSoakScriptsDoNotWriteToTmp(t *testing.T) {
	// Patterns that put a WRITE somewhere disposable. mkdtemp/TemporaryDirectory with no dir=
	// argument silently defaults to TMPDIR, which is the trap that caused the 2026-08-19 loss --
	// it names no path, so it reads as harmless.
	offenders := []*regexp.Regexp{
		regexp.MustCompile(`(?m)^[^#\n]*=\s*"?/tmp/`),
		regexp.MustCompile(`(?m)^[^#\n]*\$\{TMPDIR`),
		regexp.MustCompile(`(?m)^[^#\n]*mkdtemp\(prefix="[^"]*"\)`),
		regexp.MustCompile(`(?m)^[^#\n]*TemporaryDirectory\(\)`),
		regexp.MustCompile(`(?m)^[^#\n]*TemporaryFile\(dir="/tmp`),
	}

	entries, err := os.ReadDir("scripts")
	if err != nil {
		t.Fatalf("read scripts dir: %v", err)
	}
	var violations []string
	scanned := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "run-") || (!strings.HasSuffix(name, ".py") && !strings.HasSuffix(name, ".sh")) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("scripts", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		scanned++
		for _, line := range strings.Split(string(raw), "\n") {
			for _, re := range offenders {
				if re.MatchString(line) {
					violations = append(violations, name+": "+strings.TrimSpace(line))
				}
			}
		}
	}
	if scanned == 0 {
		t.Fatal("scanned no soak runners; the ratchet would pass vacuously")
	}
	for _, v := range violations {
		t.Errorf("soak runner writes to a disposable location: %s\n"+
			"    Use the home-rooted work dir (SOAK_WORK_DIR, default ~/roboticus-tests/work). "+
			"Evidence for a release gate must not live where the OS can reclaim it.", v)
	}
}
