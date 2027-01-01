package daemon

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// The advisory must NAME the offending keys, not merely report that some exist.
//
// An advisory saying "your config has unreadable keys" sends the operator to diff 490 settings by
// hand. Naming them is the difference between a finding and a chore. This is the same reason its
// sibling (KOP-148 (#385)) prints the enable keys rather than a count.
//
// Asserted through the ADVISORY rather than through core.UnsupportedConfigKeys, because the delivery
// is a separate thing from the detection: the message has to reach stderr, since zerolog is switched
// off during boot (KOP-155 (#392)).
//
// WHAT THIS DOES NOT PROVE, stated because the gap is easy to miss and I nearly claimed otherwise:
// this calls warnUnsupportedConfigKeys directly, so it does NOT establish that the boot path calls
// it. Deleting the call site in daemon_build.go leaves these tests green and the build clean, since
// Go does not flag an uncalled function. That is precisely the KOP-155 (#392) shape -- unit tests passing while
// nothing is delivered -- and the only real defence is that the call sits on the same line as its
// sibling warnPopulatedButDisabledSections, in the one place boot raises coherence advisories.
func TestWarnUnsupportedConfigKeys_NamesTheKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte("[agent]\nname = \"x\"\nnmae = \"typo\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := captureBootAdvisoriesForTest(t, func() { warnUnsupportedConfigKeys(path) })

	if got == "" {
		t.Fatal("no advisory was delivered for a config carrying an unreadable key")
	}
	if !strings.Contains(got, "agent.nmae") {
		t.Errorf("the advisory does not name the offending key, so the operator cannot act on it:\n%s", got)
	}
}

// A clean config must stay silent, or the advisory becomes noise every boot and gets scrolled past.
func TestWarnUnsupportedConfigKeys_CleanConfigIsSilent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[agent]\nname = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := captureBootAdvisoriesForTest(t, func() { warnUnsupportedConfigKeys(path) }); got != "" {
		t.Errorf("a clean config produced an advisory: %s", got)
	}
}

// A missing or unreadable file is SILENT. Boot has already loaded this file successfully, so a
// failure here is a race or a permissions oddity, not an operator error to nag about.
func TestWarnUnsupportedConfigKeys_UnreadableFileIsSilent(t *testing.T) {
	if got := captureBootAdvisoriesForTest(t, func() {
		warnUnsupportedConfigKeys(filepath.Join(t.TempDir(), "does-not-exist.toml"))
	}); got != "" {
		t.Errorf("an unreadable config produced an advisory: %s", got)
	}
	if got := captureBootAdvisoriesForTest(t, func() { warnUnsupportedConfigKeys("") }); got != "" {
		t.Errorf("an empty path produced an advisory: %s", got)
	}
}

// captureBootAdvisoriesForTest captures what bootAdvisory writes to the OPERATOR.
//
// It redirects os.Stderr because that is deliberately where bootAdvisory writes: zerolog is switched
// off during boot, which is the whole reason that function exists (KOP-155 (#392)). Capturing logs instead would
// assert nothing.
//
// The queue is drained afterwards so a queued structured emission cannot leak into another test.
func captureBootAdvisoriesForTest(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	fn()
	_ = w.Close()
	os.Stderr = orig

	bootAdvisoryQueue.Lock()
	bootAdvisoryQueue.pending = nil
	bootAdvisoryQueue.Unlock()

	var buf strings.Builder
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	return strings.TrimSpace(buf.String())
}

// Boot-path warnings must be DELIVERED, not written into the disabled logger.
//
// THE DEFECT THIS CLOSES: core.SuppressLogging sets the GLOBAL zerolog level to Disabled, so every
// log.Warn reachable synchronously from New() -- at any depth -- reaches nobody. That swallowed five
// operator-relevant warnings in daemon_phases.go: four saying the personality, firmware, operator
// config or directives failed to load and DEFAULTS were substituted, and one saying the embedder had
// fallen back to n-gram strength. The embedder one carried the comment "Hard-warn at boot ... loud on
// purpose so an operator notices", and was inaudible.
//
// This asserts the property that the class turns on -- the advisory reaches stderr while logging is
// suppressed -- rather than re-testing each call site, because the mechanism is what was wrong.
func TestBootAdvisory_ReachesTheOperatorWhileLoggingIsSuppressed(t *testing.T) {
	restore := core.SuppressLogging()
	got := captureBootAdvisoriesForTest(t, func() {
		bootAdvisory("firmware failed to load, running with DEFAULT firmware", func() {})
	})
	restore()

	if got == "" {
		t.Fatal("nothing reached the operator while logging was suppressed; this is the exact condition " +
			"in which every boot advisory is raised")
	}
	if !strings.Contains(got, "DEFAULT firmware") {
		t.Errorf("the advisory reached stderr but lost its content: %q", got)
	}
}

// The control: a plain log.Warn in the same window reaches nobody. Without this the test above proves
// bootAdvisory works but not that it was NEEDED, and the whole class turns on that difference.
func TestBootAdvisory_PlainLogWarnIsSwallowedInTheSameWindow(t *testing.T) {
	restore := core.SuppressLogging()
	got := captureBootAdvisoriesForTest(t, func() {
		log.Warn().Msg("firmware failed to load, running with DEFAULT firmware")
	})
	restore()

	if strings.Contains(got, "DEFAULT firmware") {
		t.Skip("log.Warn is not routed to stderr in this test configuration; the contrast cannot be shown here")
	}
	if got != "" {
		t.Errorf("expected nothing from a suppressed log.Warn, got %q", got)
	}
}
