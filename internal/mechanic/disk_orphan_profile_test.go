package mechanic

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/browserruntime"
	"roboticus/internal/core"
)

// Reproduced from real recorded state (~/.roboticus-dev, 2026-07-22): TWO managed profiles
// existed, ~/.roboticus-dev/browser-profile (131 MB, untouched for 10 days) beside the live
// ~/.roboticus-dev/workspace/browser-profile (408 MB). The managed default MOVED into the
// workspace and left the old profile behind, and nothing has ever reclaimed one.

func mkProfile(t *testing.T, parent string, idle time.Duration, chrome bool) string {
	t.Helper()
	dir := filepath.Join(parent, browserruntime.ManagedProfileDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if chrome {
		if err := os.MkdirAll(filepath.Join(dir, "Default"), 0o755); err != nil {
			t.Fatalf("mkdir Default: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Local State"), []byte("{}"), 0o644); err != nil {
			t.Fatalf("write Local State: %v", err)
		}
	}
	stamp := time.Now().Add(-idle)
	if err := os.Chtimes(dir, stamp, stamp); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	return dir
}

// THE SAFETY PROPERTY. The live profile holds the agent's persistent logins -- the whole reason
// the managed profile lives in the workspace. Proposing it for reclaim would log the agent out of
// every site it has authenticated to, so it must be excluded by IDENTITY (resolved through the
// same single source the daemon launches with), never by age: an idle live profile is still live.
func TestGatherOrphanedBrowserProfiles_NeverProposesTheLiveProfile(t *testing.T) {
	root := t.TempDir()
	instance := filepath.Join(root, "instance")
	workspace := filepath.Join(instance, "workspace")
	orphan := mkProfile(t, instance, 240*time.Hour, true)
	live := mkProfile(t, workspace, 500*time.Hour, true) // older than the orphan, and still live

	got, err := gatherOrphanedBrowserProfiles([]string{instance, workspace}, live, 24*time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want only the orphan, got %d: %+v", len(got), got)
	}
	if got[0].Path != orphan {
		t.Fatalf("proposed %q; the LIVE profile must never be a candidate, however idle", got[0].Path)
	}
	if !got[0].IsDir {
		t.Error("a profile must be marked IsDir so apply uses RemoveAll")
	}
}

// WHY: identity is resolved through browserruntime.ResolveProfileDir, the same function the daemon
// launches with. If the mechanic re-derived the live path itself the two could disagree, and the
// disagreement's cost is deleting the profile the agent is logged in with.
func TestGatherOrphanedBrowserProfiles_LiveIsWhateverTheResolverSays(t *testing.T) {
	root := t.TempDir()
	instance := filepath.Join(root, "instance")
	workspace := filepath.Join(instance, "workspace")
	mkProfile(t, instance, 240*time.Hour, true)
	mkProfile(t, workspace, 240*time.Hour, true)

	cfg := core.Config{}
	cfg.Agent.Workspace = workspace
	live := browserruntime.ResolveProfileDir(cfg, filepath.Join(instance, "roboticus.toml"))

	got, err := gatherOrphanedBrowserProfiles([]string{instance, workspace}, live, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 || got[0].Path != filepath.Join(instance, browserruntime.ManagedProfileDirName) {
		t.Fatalf("with a workspace set, the workspace profile is live and the instance one is the orphan; got %+v", got)
	}

	// An operator-set profile_dir wins, which flips which of the two is the orphan.
	cfg.Browser.ProfileDir = filepath.Join(instance, browserruntime.ManagedProfileDirName)
	live = browserruntime.ResolveProfileDir(cfg, filepath.Join(instance, "roboticus.toml"))
	got, err = gatherOrphanedBrowserProfiles([]string{instance, workspace}, live, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 || got[0].Path != filepath.Join(workspace, browserruntime.ManagedProfileDirName) {
		t.Fatalf("an operator-set profile_dir must decide which profile is live; got %+v", got)
	}
}

// WHY: "browser-profile" is a name anything can take. A candidate is identified by Chrome's own
// markers, so a directory that merely shares the name is never deleted.
func TestGatherOrphanedBrowserProfiles_RequiresChromeMarkersNotJustTheName(t *testing.T) {
	root := t.TempDir()
	mkProfile(t, root, 240*time.Hour, false) // right name, no Local State / Default

	got, err := gatherOrphanedBrowserProfiles([]string{root}, "", time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a same-named directory that is not a Chrome profile must never be a candidate; got %+v", got)
	}
}

// WHY: identity cannot see a browser still WRITING to a profile the config no longer names (a
// profile_dir changed under a running daemon). The idle floor is the only thing covering that
// case, and its cost of being wrong is destroyed login sessions.
func TestGatherOrphanedBrowserProfiles_SparesAProfileStillBeingWritten(t *testing.T) {
	root := t.TempDir()
	busy := filepath.Join(root, "busy")
	mkProfile(t, busy, time.Minute, true)

	got, err := gatherOrphanedBrowserProfiles([]string{busy}, "", 24*time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("a profile touched a minute ago is in use, not orphaned; got %+v", got)
	}
}

// WHY: the roots overlap in real configs (a workspace nested under the instance dir), and the same
// profile reached twice would be proposed twice and counted twice in the reclaim total.
func TestGatherOrphanedBrowserProfiles_DeduplicatesOverlappingRoots(t *testing.T) {
	root := t.TempDir()
	mkProfile(t, root, 240*time.Hour, true)

	got, err := gatherOrphanedBrowserProfiles([]string{root, root, filepath.Join(root, ".")}, "", time.Hour, time.Now())
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("one profile reached through several roots is one candidate; got %d: %+v", len(got), got)
	}
}
