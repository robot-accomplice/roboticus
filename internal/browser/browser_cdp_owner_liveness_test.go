package browser

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const ownerLivenessHelperEnv = "GO_BROWSER_OWNER_HELPER"

// TestOwnerLivenessHelper is not a real test: it is re-exec'd to stand in for a running Chrome,
// carrying whatever argv the caller gives it.
func TestOwnerLivenessHelper(t *testing.T) {
	if os.Getenv(ownerLivenessHelperEnv) == "" {
		return
	}
	// Blocks until the parent closes the pipe or kills us. See the note in the mechanic helper:
	// this process has an owner, not a timeout, and a fixed sleep would misstate that.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// startHelper starts a live process with the given extra argument and returns its PID.
func startHelper(t *testing.T, arg string) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestOwnerLivenessHelper$", arg)
	cmd.Env = append(os.Environ(), ownerLivenessHelperEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Skipf("cannot open a helper stdin pipe on this host: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd.Process.Pid
}

func writeRecord(t *testing.T, dir string, rec OwnerRecord) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	data, err := rec.encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, cdpOwnerMarkerName), data, 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
}

// THE PID-REUSE CASE, which nothing checked before. The OwnerRecord doc has always said a live
// process bearing the recorded PID is not necessarily ours and that the command line is what makes
// the PID safe to act on — ExecPath and ProfileDir were recorded at spawn for exactly that — and no
// code performed the corroboration. A liveness answer of "live" here would authorise the mechanic
// to propose terminating an unrelated process that merely inherited the number.
func TestProfileOwnerLiveness_ALivePIDThatIsNotOursIsNotOurOwner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	// The helper is alive and its PID is recorded, but its command line names something else.
	pid := startHelper(t, "--user-data-dir=/somewhere/entirely/different")
	writeRecord(t, dir, OwnerRecord{Port: 9222, PID: pid, ProfileDir: dir})

	if got := ProfileOwnerLiveness(dir); got == OwnerLive {
		t.Fatalf("a live PID whose command line does not name this profile is a REUSED number, not "+
			"our browser; got %v", got)
	}
}

// The positive: the recorded PID is alive and its command line does name the profile. This is the
// path that must keep a live browser's profile off the reclaim list.
func TestProfileOwnerLiveness_ARecordedPIDNamingTheProfileIsLive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	pid := startHelper(t, "--user-data-dir="+dir)
	writeRecord(t, dir, OwnerRecord{Port: 9222, PID: pid, ProfileDir: dir})

	if got := ProfileOwnerLiveness(dir); got != OwnerLive {
		t.Fatalf("ProfileOwnerLiveness = %v, want live: the recorded process is running and its "+
			"command line names this profile", got)
	}
}

// An empty path can never be answered for, and the answer must be the conservative one. OwnerGone
// here would authorise deleting whatever the caller resolved that empty path to.
func TestProfileOwnerLiveness_UnanswerableIsUnknownNotGone(t *testing.T) {
	if got := ProfileOwnerLiveness("   "); got != OwnerUnknown {
		t.Fatalf("ProfileOwnerLiveness(blank) = %v, want unknown; unknown must never degrade into "+
			"gone, because gone is what authorises deletion", got)
	}
}

// WHY SPELLING TOLERANCE IS LOAD-BEARING: macOS reaches temp and per-user directories through
// /var -> /private/var symlinks, so the path a browser was LAUNCHED with and the path a caller
// resolved before asking routinely differ by exactly that resolution. Matching one spelling only
// would report a live browser as absent, and in the reclaim path absent means deleted.
func TestCommandLineNamesProfile_MatchesAcrossSymlinkSpellings(t *testing.T) {
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Skipf("cannot resolve %s: %v", dir, err)
	}
	if resolved == dir {
		t.Skip("this host does not reach temp directories through a symlink; nothing to distinguish")
	}
	// A browser launched with the RESOLVED path, asked about via the UNRESOLVED one.
	if !CommandLineNamesProfile("chrome --user-data-dir="+resolved, dir) {
		t.Errorf("a command line naming %q must match a query for %q: they are the same directory",
			resolved, dir)
	}
	// And the reverse.
	if !CommandLineNamesProfile("chrome --user-data-dir="+dir, resolved) {
		t.Errorf("a command line naming %q must match a query for %q", dir, resolved)
	}
}

// The negative that keeps the tolerance from becoming a match-anything: an unrelated directory is
// still unrelated, and a blank profile must never match.
func TestCommandLineNamesProfile_DoesNotMatchAnUnrelatedProfile(t *testing.T) {
	dir := t.TempDir()
	if CommandLineNamesProfile("chrome --user-data-dir=/some/other/profile", dir) {
		t.Error("an unrelated profile directory must not match")
	}
	if CommandLineNamesProfile("chrome --user-data-dir="+dir, "  ") {
		t.Error("a blank profile directory must match nothing, or every process becomes an owner")
	}
	if CommandLineNamesProfile("", dir) {
		t.Error("an empty command line names nothing")
	}
}
