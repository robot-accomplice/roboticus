package appstate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --force deletes a whole directory tree, chosen only by the manifest's package name.
// core.InstanceDirExplicit states the rule: "I could not tell which instance this is" and
// "delete the contents of this instance" must never combine into a guess. A directory
// with no roboticus.toml was not written by this installer, so --force must refuse it rather
// than remove whatever the operator keeps there.
func TestInstallFromDir_ForceRefusesADirectoryThatIsNotAProfile(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	profilesRoot := filepath.Join(t.TempDir(), "profiles")

	notAProfile := filepath.Join(profilesRoot, "test-app")
	if err := os.MkdirAll(notAProfile, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(notAProfile, "operator-data.txt")
	if err := os.WriteFile(keep, []byte("do not delete"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot, Force: true})
	if err == nil {
		t.Fatal("install --force succeeded on a directory that is not a profile: it deleted a tree it did not write")
	}
	if !strings.Contains(err.Error(), "not a profile") {
		t.Errorf("error does not tell the operator why it refused: %v", err)
	}
	if _, statErr := os.Stat(keep); statErr != nil {
		t.Errorf("the refused install removed operator data anyway: %v", statErr)
	}
}

// The guard must not block the case --force exists for: replacing a real profile.
func TestInstallFromDir_ForceReplacesARealProfile(t *testing.T) {
	src := t.TempDir()
	writeFixtureApp(t, src)
	profilesRoot := filepath.Join(t.TempDir(), "profiles")

	if _, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot}); err != nil {
		t.Fatalf("first install: %v", err)
	}
	stale := filepath.Join(profilesRoot, "test-app", "stale.txt")
	if err := os.WriteFile(stale, []byte("from the old install"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := InstallFromDir(context.Background(), InstallOptions{SourceDir: src, ProfilesRoot: profilesRoot, Force: true}); err != nil {
		t.Fatalf("install --force over a real profile: %v", err)
	}
	if _, statErr := os.Stat(stale); statErr == nil {
		t.Error("--force left the previous profile's files in place, so the overwrite was not clean")
	}
}
