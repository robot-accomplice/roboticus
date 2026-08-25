// path.go — path identity: one spelling to compare, or the set of spellings worth matching.
//
// Two different questions get conflated under "path comparison", and they have different
// answers:
//
//   - "Are these two paths the same file?" asked of two paths IN HAND is os.SameFile's job.
//     Nothing here replaces it; use it.
//   - "Does this path equal/match a spelling recorded earlier, or a substring of a string?"
//     Neither operand can be stat'ed against the other — one side is a string written down
//     before. That is what CanonicalPath and PathForms answer.
package osutil

import (
	"path/filepath"
	"strings"
)

// CanonicalPath returns the ONE spelling of p that identity comparisons should use: trimmed,
// made absolute, symlinks resolved, and — on Windows — 8.3 short names expanded to their long
// form (EvalSymlinks does not do that, so without it a recorded RUNNER~1 path never equals its
// runneradmin spelling).
//
// A comparison is only as canonical as its LEAST canonical side: every participant recording or
// comparing a given path must canonicalize through this function, or the normalization fixes
// nothing. That is why it lives here rather than beside whichever caller needed it first.
//
// A path that cannot be resolved is returned cleaned, never collapsed: the comparisons this
// feeds decide what is NOT safe to delete, so an unresolvable path must stay distinguishable
// rather than fall to "" and match some other failure.
func CanonicalPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	if long, ok := longPathForm(p); ok {
		p = long
	}
	return filepath.Clean(p)
}

// PathForms returns the distinct spellings of p worth matching against a STRING that names it —
// a process command line, a recorded config value — where the other side cannot be stat'ed or
// canonicalized because its boundaries inside the string are unknown. Matching one spelling
// would report a live holder of the path as absent whenever the two sides resolved differently,
// and the callers of this answer act destructively on absence.
//
// The equivalence classes covered: the path as given, made absolute, symlinks resolved, the
// macOS /private prefix stripped (macOS reaches /tmp and /var through symlinks into /private, so
// a path resolved before recording differs from one resolved after by exactly that prefix), and
// on Windows the 8.3-short and long spellings of every ancestor prefix, which mix freely within
// one path. Empty and duplicate forms are dropped so an unresolvable path cannot degrade into
// matching everything.
func PathForms(p string) []string {
	// A blank path has no forms, and must be refused BEFORE filepath.Abs below turns "" into the
	// working directory: one empty candidate inside a Contains check matches every string, and a
	// match-anything answer is the destructive direction.
	if strings.TrimSpace(p) == "" {
		return nil
	}
	var forms []string
	add := func(s string) {
		if strings.TrimSpace(s) == "" {
			return
		}
		for _, seen := range forms {
			if seen == s {
				return
			}
		}
		forms = append(forms, s)
	}
	add(strings.TrimSpace(p))
	if abs, err := filepath.Abs(p); err == nil {
		add(abs)
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			add(resolved)
		}
	}
	// Resolution only runs one way -- a path can be resolved, never un-resolved -- so a caller
	// that has ALREADY resolved before asking would otherwise fail to match a holder launched
	// with the unresolved spelling. Adding the stripped counterpart closes the direction
	// EvalSymlinks cannot.
	for _, f := range append([]string(nil), forms...) {
		if trimmed := strings.TrimPrefix(f, privateDirPrefix); trimmed != f {
			add(trimmed)
		}
	}
	for _, f := range append([]string(nil), forms...) {
		for _, alt := range dosPathForms(f) {
			add(alt)
		}
	}
	return forms
}

// volumeName is filepath.VolumeName, named here so path_windows.go reads platform-neutrally.
func volumeName(p string) string { return filepath.VolumeName(p) }

// privateDirPrefix is the macOS indirection: /var, /tmp and /etc are symlinks into /private, so
// the same directory has two absolute spellings and which one appears depends on who resolved it.
const privateDirPrefix = "/private"
