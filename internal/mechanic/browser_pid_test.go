package mechanic

import (
	"encoding/json"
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
)

// Recording the browser's PID at spawn turns "is a Chrome stranded?" from a port probe into a
// query over recorded state, and it is what stops the disk domain deleting a profile out from
// under a browser that is still running.

// liveHelperPID starts a real, harmless child process and returns its PID. A REAL process is used
// rather than a made-up number because the thing under test is proc.IsAlive: a fabricated PID
// would test the fixture's arithmetic, not the liveness check.
func liveHelperPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return cmd.Process.Pid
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
	pid := liveHelperPID(t)
	dir := writeProfileWithOwner(t, root, 240*time.Hour, &browser.OwnerRecord{Port: 9222, PID: pid})

	got, err := gatherOrphanedBrowserProfiles([]string{root}, "", 24*time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a profile whose recorded browser (pid %d) is ALIVE must never be reclaimed; got %+v", pid, got)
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

	got, err := gatherOrphanedBrowserProfiles([]string{root}, "", 24*time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("with its browser gone the profile is abandoned and reclaimable; got %+v", got)
	}
}

// A legacy bare-port marker records NO pid. Unknown is not "no process", but it is also not proof
// of one — so the interlock must not claim the profile is held, or every pre-upgrade instance
// would have its orphan reclaim silently disabled forever.
func TestProfileHasLiveOwner_LegacyMarkerCannotSpeak(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, browserruntime.ManagedProfileDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, browser.OwnerMarkerName), []byte("9222"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if profileHasLiveOwner(dir) {
		t.Error("a marker with no PID records no process: the interlock must not claim the profile is held")
	}
	if profileHasLiveOwner(filepath.Join(root, "no-such-profile")) {
		t.Error("no marker at all is not evidence of a live browser")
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
	pid := liveHelperPID(t)
	live := writeProfileWithOwner(t, root, time.Minute, &browser.OwnerRecord{Port: 9222, PID: pid})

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
	pid := liveHelperPID(t)
	dir := writeProfileWithOwner(t, root, time.Minute, &browser.OwnerRecord{Port: 9222, PID: pid})

	d := capabilityDomain{cfg: browserCfg(t, false, root)}
	var report DomainReport
	var a CapabilityAnalysis
	d.checkStrandedBrowsers(&report, &a, dir, []string{root})

	if len(report.Proposed) != 1 {
		t.Fatalf("a live browser with the browser disabled is stranded; got %+v", report.Proposed)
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
