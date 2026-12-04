package browser

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const ownerLivenessHelperEnv = "GO_BROWSER_OWNER_HELPER"

// helperReadyMarker is printed by the helper once it is EXECUTING, which is the precondition every
// caller here depends on and none of them used to wait for. See startHelper.
const helperReadyMarker = "owner-helper-ready"

// TestOwnerLivenessHelper is not a real test: it is re-exec'd to stand in for a running Chrome,
// carrying whatever argv the caller gives it.
func TestOwnerLivenessHelper(t *testing.T) {
	if os.Getenv(ownerLivenessHelperEnv) == "" {
		return
	}
	// Announce that exec COMPLETED. Reaching this line proves it: the kernel publishes argv at
	// exec, and Go code cannot run before then. The parent must not proceed on cmd.Start alone.
	fmt.Println(helperReadyMarker)
	// Blocks until the parent closes the pipe or kills us. See the note in the mechanic helper:
	// this process has an owner, not a timeout, and a fixed sleep would misstate that.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// startHelper starts a live process with the given extra argument and returns its PID, once that
// process is genuinely executing.
//
// WHY THE HANDSHAKE IS LOAD-BEARING, and what it uncovered. These tests assert on a LIVE process
// whose command line names a profile, so "the helper is running" is their entire premise - and
// nothing verified it. It was false. The Chrome-shaped argument was passed without a "--"
// terminator, so the test binary's flag parser rejected it and the child exited immediately; the
// parent reaps only in t.Cleanup, so what every assertion then interrogated was a ZOMBIE that
// still carried the argv. The suite passed on a dead process.
//
// That also explains the intermittency this was found through (one failure under `go test ./...`,
// none running the package alone): whether a zombie's argv is still readable is a scheduling and
// reaping question, not a property of the code under test. And it made the PID-reuse case pass for
// entirely the wrong reason, since an unreadable argv also "does not name this profile" - that
// test would have kept passing if the corroboration it guards were deleted outright.
//
// Waiting for the marker is a deterministic handshake rather than a timed guess: it adds no
// time.Sleep (scripts/check-test-sleeps.sh) and does not poll the predicate under test, which
// would have made the wait tautological. A helper that dies before signalling closes the pipe, so
// the read ends in EOF and fails loudly instead of quietly testing a corpse.
func startHelper(t *testing.T, arg string) int {
	t.Helper()
	// The "--" is load-bearing: without it the test binary's flag parser rejects the Chrome-shaped
	// argument ("flag provided but not defined: -user-data-dir") and exits before running anything.
	// flag stops parsing at the terminator, so the argument still appears in argv for ps to read
	// while the helper actually runs. See the readiness note above for what that concealed.
	cmd := exec.Command(os.Args[0], "-test.run=^TestOwnerLivenessHelper$", "--", arg)
	cmd.Env = append(os.Environ(), ownerLivenessHelperEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Skipf("cannot open a helper stdin pipe on this host: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Skipf("cannot open a helper stdout pipe on this host: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) == helperReadyMarker {
			return cmd.Process.Pid
		}
	}
	t.Fatalf("helper exited before signalling readiness (scan err: %v); its argv was never "+
		"published, so any liveness answer would be about a process that never ran", scanner.Err())
	return 0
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

	if got, _ := ProfileOwnerLiveness(dir); got == OwnerLive {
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

	if got, _ := ProfileOwnerLiveness(dir); got != OwnerLive {
		t.Fatalf("ProfileOwnerLiveness = %v, want live: the recorded process is running and its "+
			"command line names this profile", got)
	}
}

// An empty path can never be answered for, and the answer must be the conservative one. OwnerGone
// here would authorise deleting whatever the caller resolved that empty path to.
func TestProfileOwnerLiveness_UnanswerableIsUnknownNotGone(t *testing.T) {
	if got, _ := ProfileOwnerLiveness("   "); got != OwnerUnknown {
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
