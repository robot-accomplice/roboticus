package osutil

import (
	"path/filepath"
	"runtime"
	"testing"
)

// CanonicalPath is the identity side of the contract: two spellings of the same directory must
// canonicalize to one string, or every recorded-vs-live comparison re-opens the mismatch class
// this package exists to close.
func TestCanonicalPath_ResolvesToOneSpelling(t *testing.T) {
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Skipf("cannot resolve %s: %v", dir, err)
	}
	if CanonicalPath(dir) != CanonicalPath(resolved) {
		t.Errorf("the given and resolved spellings of one directory canonicalize differently: %q vs %q",
			CanonicalPath(dir), CanonicalPath(resolved))
	}
	if got := CanonicalPath(dir); !filepath.IsAbs(got) {
		t.Errorf("CanonicalPath(%q) = %q, want an absolute path", dir, got)
	}
}

// An unresolvable path must stay distinguishable: the comparisons this feeds decide what is NOT
// safe to delete, so collapsing a failure to "" would let one failure alias another.
func TestCanonicalPath_UnresolvableStaysDistinguishable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if got := CanonicalPath(missing); got == "" {
		t.Error("CanonicalPath of a missing path collapsed to \"\", where it would alias every other failure")
	}
	if CanonicalPath("") != "" {
		t.Error("CanonicalPath(\"\") must be \"\", the one input with nothing to distinguish")
	}
}

// PathForms is the string-matching side: the spelling a path was RECORDED under and the
// spelling it is ASKED about routinely differ, so the candidate set must cover both directions.
func TestPathForms_CoversResolvedAndUnresolved(t *testing.T) {
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Skipf("cannot resolve %s: %v", dir, err)
	}
	forms := PathForms(dir)
	if !contains(forms, dir) {
		t.Errorf("PathForms(%q) does not contain the path as given", dir)
	}
	if !contains(forms, resolved) {
		t.Errorf("PathForms(%q) does not contain the resolved spelling %q", dir, resolved)
	}
}

// The macOS case the /private strip exists for: a query that arrives already resolved must
// still match a holder launched with the unresolved spelling.
func TestPathForms_ResolvedQueryStillNamesTheUnresolvedSpelling(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the /private indirection is a macOS fixture")
	}
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved == dir {
		t.Skip("temp dir is not reached through /var on this host")
	}
	forms := PathForms(resolved)
	if !contains(forms, dir) {
		t.Errorf("PathForms(resolved %q) does not contain the unresolved spelling %q", resolved, dir)
	}
}

// An empty or blank path must produce no forms: one empty candidate inside a Contains check
// matches every string, and a match-anything answer is the destructive direction.
func TestPathForms_BlankMatchesNothing(t *testing.T) {
	for _, p := range []string{"", "  "} {
		if forms := PathForms(p); len(forms) != 0 {
			t.Errorf("PathForms(%q) = %v, want no forms: a blank path must match nothing", p, forms)
		}
	}
}

func contains(forms []string, want string) bool {
	for _, f := range forms {
		if f == want {
			return true
		}
	}
	return false
}
