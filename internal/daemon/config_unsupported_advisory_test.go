package daemon

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The advisory must NAME the offending keys, not merely report that some exist.
//
// An advisory saying "your config has unreadable keys" sends the operator to diff 490 settings by
// hand. Naming them is the difference between a finding and a chore. This is the same reason its
// sibling (#385) prints the enable keys rather than a count.
//
// Asserted through the ADVISORY rather than through core.UnsupportedConfigKeys, because the delivery
// is a separate thing from the detection: the message has to reach stderr, since zerolog is switched
// off during boot (#392).
//
// WHAT THIS DOES NOT PROVE, stated because the gap is easy to miss and I nearly claimed otherwise:
// this calls warnUnsupportedConfigKeys directly, so it does NOT establish that the boot path calls
// it. Deleting the call site in daemon_build.go leaves these tests green and the build clean, since
// Go does not flag an uncalled function. That is precisely the #392 shape -- unit tests passing while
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
// off during boot, which is the whole reason that function exists (#392). Capturing logs instead would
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
