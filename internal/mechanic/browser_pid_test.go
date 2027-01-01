package mechanic

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"roboticus/internal/browser"
	"roboticus/internal/browserruntime"
	"roboticus/internal/core"
	"roboticus/internal/proc"
	"roboticus/internal/proc/procinspect"
)

// Recording the browser's PID at spawn turns "is a Chrome stranded?" from a port probe into a
// query over recorded state, and it is what stops the disk domain deleting a profile out from
// under a browser that is still running.

// browserOwnerHelperEnv gates the re-exec'd stand-in below.
const browserOwnerHelperEnv = "GO_MECHANIC_BROWSER_HELPER"

// The helper is launched with Chrome's own --user-data-dir=<path>, because that is the command
// line the production scan reads and a fixture that spells it differently stands for nothing.
// A Go test binary rejects flags it does not know: unregistered, this one made the helper exit 2
// before running a line, and the "live browser" every interlock test depends on was in truth a
// zombie from the instant it started. Registering it is what makes the helper actually live.
//
// It is never read. The value the scan cares about is in the process's ARGV, not in this variable.
var _ = flag.String("user-data-dir", "", "profile directory, for the re-exec'd browser stand-in")

// TestBrowserOwnerHelper is not a real test: it is re-exec'd (the standard os/exec test pattern,
// as in internal/proc) to stand in for a running Chrome. Its ARGV carries the profile directory,
// which is the whole point — see liveHelperPID.
func TestBrowserOwnerHelper(t *testing.T) {
	if os.Getenv(browserOwnerHelperEnv) == "" {
		return
	}
	// Stay alive until the parent lets go, by blocking on stdin rather than sleeping. The helper's
	// lifetime is then exactly its parent's, with no invented duration -- and nothing for the
	// flaky-guard to object to. A fixed sleep would also be a lie about the requirement: this
	// process has no timeout, it has an owner.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// managedProfilePath is the directory writeProfileWithOwner will create under parent. Tests need
// it BEFORE the owner record exists, because the helper process must be started first to obtain
// the PID that goes into that record.
func managedProfilePath(parent string) string {
	return filepath.Join(parent, browserruntime.ManagedProfileDirName)
}

// liveHelperPID starts a real child process whose COMMAND LINE names profileDir, standing in for a
// Chrome launched with --user-data-dir=<profileDir>.
//
// It re-execs the test binary rather than running `sleep`, and that is not incidental. Liveness is
// no longer decided by the recorded PID alone: PIDs are reused, so the production check
// corroborates the PID against the process's command line. A helper whose command line does not
// name the profile directory is CORRECTLY not recognised as that profile's owner, so a `sleep 60`
// fixture would silently stop standing for the thing these tests exist to protect.
func liveHelperPID(t *testing.T, profileDir string) int {
	t.Helper()
	cmd := exec.Command(browserNamedTestBinary(t), "-test.run=^TestBrowserOwnerHelper$", "--user-data-dir="+profileDir)
	cmd.Env = append(os.Environ(), browserOwnerHelperEnv+"=1")
	// The parent holds the write end; the helper blocks reading it. That pipe IS the child's
	// lifetime, so it cannot outlive this test even if the kill below is missed.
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
	pid := cmd.Process.Pid

	// cmd.Start() returns once the fork is under way, but every caller immediately runs a scan
	// that gates on proc.CommandLine naming this profile, and that only becomes true after the
	// child has EXEC'd. Measured on an idle host the window is 1.4-2.2ms, so this fixture has
	// always been racing it and usually winning; under full-suite parallel load it loses, and
	// TestCheckStrandedBrowsers_ReportsABrowserNothingWillEverAdopt reports "got []" for a
	// helper that is perfectly alive. Establish the precondition rather than assume it, which
	// is the same correction c387cc0c made for the zombie-reap guard.
	//
	// Polled, not slept: the exec window is host- and load-dependent, so any fixed wait is
	// either flaky or slow. The condition is the production predicate itself, so a pass here
	// means the scan can genuinely see the helper.
	observable := func() bool {
		cmdline, readable := procinspect.CommandLine(pid)
		return readable && browser.CommandLineNamesProfile(cmdline, profileDir)
	}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(10 * time.Second)
	for !observable() {
		select {
		case <-deadline:
			t.Fatalf("helper pid %d never became observable as a browser naming %s", pid, profileDir)
		case <-tick.C:
		}
	}
	return pid
}

// browserNamedTestBinary copies this test binary to a path whose NAME reads as a browser, and
// returns that path.
//
// The liveness scan narrows candidates by executable name before reading any command line, so that
// an unrelated process caught mid-exit cannot make absence unprovable. A helper called
// "mechanic.test" is therefore correctly ignored — which is right for production and useless as a
// stand-in. Renaming the copy is what makes the fixture actually resemble the thing it stands for,
// rather than widening the production check to accommodate the test.
func browserNamedTestBinary(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "chrome-test-helper")
	// A HARD LINK, not a copy. The test binary is ~19MB and this runs once per helper; copying it
	// took the package from ~5s to ~20s, which is the kind of cost that gets a useful test deleted
	// later. A link gives the same inode a browser-shaped name, which is all the scan reads.
	if err := os.Link(os.Args[0], dst); err == nil {
		return dst
	}
	// Different filesystem, or a platform without hard links: fall back to copying rather than
	// skipping, because the alternative is losing the coverage entirely.
	src, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Skipf("cannot read the test binary to build a browser-named helper: %v", err)
	}
	if err := os.WriteFile(dst, src, 0o755); err != nil {
		t.Skipf("cannot write a browser-named helper: %v", err)
	}
	return dst
}

// writeLegacyMarker writes the pre-PID bare-port marker and RESTORES the directory's mtime.
//
// The restore is load-bearing, not tidiness. Writing any file into the profile directory bumps that
// directory's own mtime to now, so the profile then fails the idle floor and is skipped before the
// liveness check is ever consulted — a test asserting "not reclaimed" would pass without exercising
// the interlock at all, and would keep passing with the interlock removed.
func writeLegacyMarker(t *testing.T, dir string, idle time.Duration) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, browser.OwnerMarkerName), []byte("9222"), 0o600); err != nil {
		t.Fatalf("write legacy marker: %v", err)
	}
	stamp := time.Now().Add(-idle)
	if err := os.Chtimes(dir, stamp, stamp); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
}

// deadPID returns a PID that has certainly exited: a helper started and reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Wait()
	return pid
}

func writeProfileWithOwner(t *testing.T, parent string, idle time.Duration, rec *browser.OwnerRecord) string {
	t.Helper()
	dir := filepath.Join(parent, browserruntime.ManagedProfileDirName)
	if err := os.MkdirAll(filepath.Join(dir, "Default"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Local State"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write Local State: %v", err)
	}
	if rec != nil {
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal owner record: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, browser.OwnerMarkerName), data, 0o600); err != nil {
			t.Fatalf("write owner marker: %v", err)
		}
	}
	stamp := time.Now().Add(-idle)
	if err := os.Chtimes(dir, stamp, stamp); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	return dir
}

// THE INTERLOCK, and a defect the identity and idle gates could not catch on their own. A Chrome
// whose daemon crashed keeps its profile OPEN while the directory itself sits untouched on disk,
// so it looks exactly like an abandoned profile: not the configured one, idle for days. Deleting
// it pulls the profile out from under a live process. The recorded PID is the evidence that says
// otherwise.
func TestGatherOrphanedBrowserProfiles_SkipsAProfileWhoseBrowserIsStillRunning(t *testing.T) {
	root := t.TempDir()
	dir := managedProfilePath(root)
	pid := liveHelperPID(t, dir)
	writeProfileWithOwner(t, root, 240*time.Hour, &browser.OwnerRecord{Port: 9222, PID: pid})

	got, skipped, err := gatherOrphanedBrowserProfiles([]string{root}, "", 24*time.Hour, time.Now(), browser.ProfileOwnerLiveness)
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a profile whose recorded browser (pid %d) is ALIVE must never be reclaimed; got %+v; skipped %+v", pid, got, skipped)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the profile must still be there: %v", err)
	}
}

// The mirror: once that process is gone, the profile really is abandoned and reclaim proceeds. A
// liveness interlock that never releases would silently disable the whole reclaim class.
func TestGatherOrphanedBrowserProfiles_ReclaimsOnceTheBrowserHasExited(t *testing.T) {
	root := t.TempDir()
	writeProfileWithOwner(t, root, 240*time.Hour, &browser.OwnerRecord{Port: 9222, PID: deadPID(t)})

	got, skipped, err := gatherOrphanedBrowserProfiles([]string{root}, "", 24*time.Hour, time.Now(), browser.ProfileOwnerLiveness)
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("with its browser gone the profile is abandoned and reclaimable; got %+v; skipped %+v", got, skipped)
	}
}

// THE DEFECT THIS PINS, and why it needs a behavioural test rather than a unit one.
//
// A legacy bare-port marker records NO pid, so the old bool interlock answered false — meaning "I
// cannot speak" — and this caller read false as "no live owner" and reclaimed. Every instance
// installed before the PID was recorded carries exactly that marker, and the idle floor cannot
// cover the gap because Chrome writes into nested subdirectories and never touches the profile
// directory's own mtime again. So a browser a user is logged into, running for days, was
// reclaimable. The unit test that stood here asserted the interlock "must not claim the profile is
// held" — true of the function, and blind to the deletion it authorised one call frame up.
//
// MUTATION PROOF: revert the caller to treat anything other than OwnerLive as reclaimable, or make
// ProfileOwnerLiveness answer OwnerGone when it cannot see the host, and this test fails.
func TestGatherOrphanedBrowserProfiles_LegacyMarkerWithALiveBrowserIsNotReclaimed(t *testing.T) {
	root := t.TempDir()
	dir := managedProfilePath(root)
	pid := liveHelperPID(t, dir)

	writeProfileWithOwner(t, root, 240*time.Hour, nil)
	// The legacy form: a bare port, no PID. The process is real and holds the profile regardless.
	writeLegacyMarker(t, dir, 240*time.Hour)

	got, skipped, err := gatherOrphanedBrowserProfiles([]string{root}, "", 24*time.Hour, time.Now(), browser.ProfileOwnerLiveness)
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a profile a LIVE browser (pid %d) still holds must never be reclaimed, marker format "+
			"notwithstanding: the record's silence is not the process's absence; got %+v; skipped %+v", pid, got, skipped)
	}
}

// The mirror, and the reason the fix is a third state rather than simply refusing to reclaim
// anything untraceable: once nothing on the host names the profile, a legacy marker is still
// reclaimable. Failing closed on the marker FORMAT would have retired orphan reclaim for every
// pre-upgrade instance — fixing the deletion by deleting the feature.
func TestGatherOrphanedBrowserProfiles_LegacyMarkerWithNoBrowserIsStillReclaimed(t *testing.T) {
	root := t.TempDir()
	dir := writeProfileWithOwner(t, root, 240*time.Hour, nil)
	writeLegacyMarker(t, dir, 240*time.Hour)

	got, skipped, err := gatherOrphanedBrowserProfiles([]string{root}, "", 24*time.Hour, time.Now(), browser.ProfileOwnerLiveness)
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("no live process names this profile, so it is genuinely abandoned and must still be "+
			"reclaimable; got %+v; skipped %+v", got, skipped)
	}
}

func browserCfg(t *testing.T, enabled bool, workspace string) *core.Config {
	t.Helper()
	cfg := core.DefaultConfig()
	cfg.Browser.Enabled = enabled
	cfg.Agent.Workspace = workspace
	return &cfg
}

// WHY THIS IS NOT JUST "a browser is running". Connect-or-launch ADOPTS a still-running browser on
// restart, and that is the feature preserving the agent's logged-in sessions. Reporting it would
// train the operator to kill the thing that makes restarts survivable.
func TestCheckStrandedBrowsers_ADoptableBrowserIsNotAFinding(t *testing.T) {
	root := t.TempDir()
	live := managedProfilePath(root)
	pid := liveHelperPID(t, live)
	writeProfileWithOwner(t, root, time.Minute, &browser.OwnerRecord{Port: 9222, PID: pid})

	d := capabilityDomain{cfg: browserCfg(t, true, root)}
	var report DomainReport
	var a CapabilityAnalysis
	d.checkStrandedBrowsers(&report, &a, live, []string{root})

	if len(report.Proposed) != 0 {
		t.Fatalf("a live browser on the LIVE profile is the adoption path working; got %+v", report.Proposed)
	}
	if a.BrowserPIDsChecked != 1 {
		t.Errorf("BrowserPIDsChecked = %d, want 1 (a PID was recorded and examined)", a.BrowserPIDsChecked)
	}
}

// THE FINDING: the browser is switched off, so no future start will ever look for this process. It
// holds the profile and its debugging port until someone notices.
func TestCheckStrandedBrowsers_ReportsABrowserNothingWillEverAdopt(t *testing.T) {
	root := t.TempDir()
	dir := managedProfilePath(root)
	pid := liveHelperPID(t, dir)
	writeProfileWithOwner(t, root, time.Minute, &browser.OwnerRecord{Port: 9222, PID: pid})

	d := capabilityDomain{cfg: browserCfg(t, false, root)}
	var report DomainReport
	var a CapabilityAnalysis
	d.checkStrandedBrowsers(&report, &a, dir, []string{root})

	if len(report.Proposed) != 1 {
		// This failed once under the all-packages race run and never alone. Record each input the
		// check skips on, read again now, so the next failure names the step that came back empty.
		cmdline, readable := procinspect.CommandLine(pid)
		rec, recOK := browser.ReadOwnerRecord(dir)
		t.Fatalf("a live browser with the browser disabled is stranded; got %+v\n"+
			"now: alive=%v cmdline_readable=%v names_profile=%v cmdline=%q owner_record=%+v owner_record_ok=%v BrowserPIDsChecked=%d",
			report.Proposed, proc.IsAlive(pid), readable, browser.CommandLineNamesProfile(cmdline, dir),
			cmdline, rec, recOK, a.BrowserPIDsChecked)
	}
	if len(a.StrandedBrowserPIDs) != 1 || a.StrandedBrowserPIDs[0] != pid {
		t.Errorf("the analysis must carry the exact pid %d; got %v", pid, a.StrandedBrowserPIDs)
	}
	// The remediation names ONE pid. Cleanup by port would name whatever holds a port, which is
	// the blind-kill this design exists to avoid.
	if !strings.Contains(report.Proposed[0].Summary, strconv.Itoa(pid)) {
		t.Errorf("the finding must name the exact pid so the operator can verify it; got %q", report.Proposed[0].Summary)
	}
}

// A recorded PID that has EXITED is the normal case: the daemon stopped and took its browser with
// it. Reporting a dead PID would be noise on every healthy instance.
func TestCheckStrandedBrowsers_ADeadPIDIsNotAFinding(t *testing.T) {
	root := t.TempDir()
	dir := writeProfileWithOwner(t, root, time.Minute, &browser.OwnerRecord{Port: 9222, PID: deadPID(t)})

	d := capabilityDomain{cfg: browserCfg(t, false, root)}
	var report DomainReport
	var a CapabilityAnalysis
	d.checkStrandedBrowsers(&report, &a, dir, []string{root})

	if len(report.Proposed) != 0 {
		t.Fatalf("an exited browser is the normal shutdown case, not a finding; got %+v", report.Proposed)
	}
	if a.BrowserPIDsChecked != 1 {
		t.Errorf("BrowserPIDsChecked = %d, want 1: the record WAS examined and found dead", a.BrowserPIDsChecked)
	}
}

// A legacy marker records no PID, so nothing here is traceable. BrowserPIDsChecked must stay 0 so
// the report says "no launch is traceable" rather than "no browser is stranded".
func TestCheckStrandedBrowsers_LegacyMarkerIsNotTraceable(t *testing.T) {
	root := t.TempDir()
	dir := writeProfileWithOwner(t, root, time.Minute, nil)
	if err := os.WriteFile(filepath.Join(dir, browser.OwnerMarkerName), []byte("9222"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	d := capabilityDomain{cfg: browserCfg(t, false, root)}
	var report DomainReport
	var a CapabilityAnalysis
	d.checkStrandedBrowsers(&report, &a, dir, []string{root})

	if len(report.Proposed) != 0 || a.BrowserPIDsChecked != 0 {
		t.Fatalf("a marker with no PID is untraceable, not clean; proposed=%+v checked=%d", report.Proposed, a.BrowserPIDsChecked)
	}
}
