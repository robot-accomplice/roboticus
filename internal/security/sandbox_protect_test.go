package security

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// grantMap indexes a plan by path for assertions.
func grantMap(plan []pathGrant) map[string]bool {
	m := map[string]bool{}
	for _, g := range plan {
		m[g.Path] = g.ListOnly
	}
	return m
}

// protectTree builds root/{home/{keystore.enc,notes.txt,ws/f},other/g} with resolved paths.
func protectTree(t *testing.T) (root, home, keystore string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(root, "home")
	for _, d := range []string{filepath.Join(home, "ws"), filepath.Join(root, "other")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keystore = filepath.Join(home, "keystore.enc")
	for _, f := range []string{keystore, filepath.Join(home, "notes.txt"), filepath.Join(home, "ws", "f"), filepath.Join(root, "other", "g")} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, home, keystore
}

// Landlock only allows; it has no deny rule. To keep the keystore unreadable while the rest of
// the filesystem stays readable (decision 2026-12-01, option A), every directory on the path to
// a protected file gets listing only, and every other entry at each level gets the full grant.
func TestSplitAroundProtected_GrantsSiblingsAndListsAncestors(t *testing.T) {
	root, home, keystore := protectTree(t)
	plan, err := splitAroundProtected(root, []string{keystore})
	if err != nil {
		t.Fatal(err)
	}
	got := grantMap(plan)

	for _, ancestor := range []string{root, home} {
		listOnly, ok := got[ancestor]
		if !ok || !listOnly {
			t.Errorf("ancestor %s must be granted listing only; plan=%v", ancestor, plan)
		}
	}
	for _, sibling := range []string{filepath.Join(root, "other"), filepath.Join(home, "notes.txt"), filepath.Join(home, "ws")} {
		listOnly, ok := got[sibling]
		if !ok || listOnly {
			t.Errorf("sibling %s must get the full grant; plan=%v", sibling, plan)
		}
	}
	if _, ok := got[keystore]; ok {
		t.Errorf("the protected file itself was granted; plan=%v", plan)
	}
	// A full-granted sibling covers its subtree; listing its children would only bloat the ruleset.
	if _, ok := got[filepath.Join(home, "ws", "f")]; ok {
		t.Errorf("the plan descended into a full-granted sibling; plan=%v", plan)
	}
}

// A root with no protected file beneath it is granted whole, as before KOP-313.
func TestSplitAroundProtected_UnrelatedRootIsWhole(t *testing.T) {
	root, _, keystore := protectTree(t)
	other := filepath.Join(root, "other")
	plan, err := splitAroundProtected(other, []string{keystore})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan, []pathGrant{{Path: other}}) {
		t.Fatalf("plan = %v, want the whole root", plan)
	}
}

// Landlock rules follow symlinks when the path is opened. A sibling symlink that points at a
// protected file, or at a directory above one, would re-grant the keystore under another name.
func TestSplitAroundProtected_SkipsSymlinksIntoProtectedPaths(t *testing.T) {
	root, home, keystore := protectTree(t)
	toHome := filepath.Join(root, "home-link")
	toKey := filepath.Join(home, "key-link")
	toOther := filepath.Join(home, "other-link")
	for link, target := range map[string]string{toHome: home, toKey: keystore, toOther: filepath.Join(root, "other")} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := splitAroundProtected(root, []string{keystore})
	if err != nil {
		t.Fatal(err)
	}
	got := grantMap(plan)
	for _, link := range []string{toHome, toKey} {
		if _, ok := got[link]; ok {
			t.Errorf("symlink %s into a protected path was granted; plan=%v", link, plan)
		}
	}
	if _, ok := got[toOther]; !ok {
		t.Errorf("a symlink to an unprotected directory must still be granted; plan=%v", plan)
	}
}

// A protected root grants nothing: a writable root that IS the keystore must not re-open it.
func TestSplitAroundProtected_ProtectedRootGrantsNothing(t *testing.T) {
	_, _, keystore := protectTree(t)
	plan, err := splitAroundProtected(keystore, []string{keystore})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 0 {
		t.Fatalf("plan = %v, want empty", plan)
	}
}
