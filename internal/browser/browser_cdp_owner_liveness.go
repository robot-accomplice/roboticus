// browser_cdp_owner_liveness.go — does a live Chrome still hold this profile directory?
//
// WHY THIS IS A THREE-VALUED ANSWER, stated plainly because a two-valued one caused the defect:
//
// The first version of this check was a bool. It returned false for a legacy bare-port marker --
// meaning "this check cannot speak", since such a marker records no PID -- and its caller in the
// disk reclaim path read that false as "no live owner" and deleted the profile. Every instance
// installed before the PID was recorded has exactly that marker, so the case was not an edge: it
// was the common one. The other guard, an idle floor on the profile directory's own mtime, cannot
// cover it either, because Chrome writes into nested subdirectories and never touches the top-level
// directory again after launch. A browser a user is logged into, running for a day, reads as idle.
//
// A bool cannot express "I do not know", so the unknown collapsed into the answer that authorises
// deletion. Naming the third state is the fix; OwnerUnknown is the ZERO VALUE so that the
// conservative answer is what any uninitialised or partially-failed path yields by default.
package browser

import (
	"path/filepath"
	"strings"

	"kopos/internal/proc"
)

// OwnerLiveness is the answer to "does a live Chrome hold this profile directory?".
type OwnerLiveness int

const (
	// OwnerUnknown means the question could not be answered. It is the zero value deliberately:
	// callers act destructively on this answer, and the default must be the one that does nothing.
	// It is NOT "no owner" -- treating it as such is the defect this type exists to prevent.
	OwnerUnknown OwnerLiveness = iota
	// OwnerLive means a running process's command line names this profile directory.
	OwnerLive
	// OwnerGone means the host was fully scanned and no live process names this directory. This is
	// the only value that authorises reclaiming the profile.
	OwnerGone
)

func (l OwnerLiveness) String() string {
	switch l {
	case OwnerLive:
		return "live"
	case OwnerGone:
		return "gone"
	default:
		return "unknown"
	}
}

// CommandLineNamesProfile reports whether a process's command line names profileDir — the
// corroboration that turns a recycled PID into a stranger and a matching one into ours.
//
// It accepts more than one spelling of the same directory ON PURPOSE. macOS reaches per-user and
// temporary directories through /var -> /private/var symlinks, so the path a browser was LAUNCHED
// with and the path a caller resolved before asking routinely differ by exactly that resolution.
// Matching a single spelling would report a live browser as absent, and in the reclaim path an
// absent browser is a deleted profile — so the asymmetry of the two mistakes decides the design.
func CommandLineNamesProfile(cmdline, profileDir string) bool {
	if strings.TrimSpace(cmdline) == "" {
		return false
	}
	for _, form := range profilePathForms(profileDir) {
		if strings.Contains(cmdline, form) {
			return true
		}
	}
	return false
}

// profilePathForms returns the distinct spellings of profileDir worth matching: as given, made
// absolute, with symlinks resolved, and (on Windows) the 8.3-short and long spellings of each.
// Empty and duplicate forms are dropped so an unresolvable path cannot degrade into matching
// everything.
func profilePathForms(profileDir string) []string {
	var forms []string
	add := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		for _, seen := range forms {
			if seen == p {
				return
			}
		}
		forms = append(forms, p)
	}
	add(strings.TrimSpace(profileDir))
	if abs, err := filepath.Abs(profileDir); err == nil {
		add(abs)
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			add(resolved)
		}
	}
	// Resolution only runs one way -- a path can be resolved, never un-resolved -- so a caller that
	// has ALREADY resolved before asking would otherwise fail to match a browser launched with the
	// unresolved spelling. On macOS that difference is the single fixed prefix below, and adding
	// its counterpart closes the direction EvalSymlinks cannot.
	//
	// Generating an extra candidate is safe in a way that omitting one is not, and the asymmetry is
	// the justification: a spurious form can only ever produce a false "live", which declines to
	// delete, whereas a missing form produces a false "gone", which deletes a profile a browser is
	// holding open. When the two mistakes cost that differently, err toward more candidates.
	for _, f := range append([]string(nil), forms...) {
		if trimmed := strings.TrimPrefix(f, privateDirPrefix); trimmed != f {
			add(trimmed)
		}
	}
	// Windows adds a second equivalence class the loop above cannot see: 8.3 short names
	// (RUNNER~1). Both the short and long spellings of every form are candidates for the same
	// reason as the /private strip -- a missing form is a false "gone", and a false "gone" deletes
	// a profile a browser is holding open.
	for _, f := range append([]string(nil), forms...) {
		for _, alt := range dosPathForms(f) {
			add(alt)
		}
	}
	return forms
}

// privateDirPrefix is the macOS indirection: /var, /tmp and /etc are symlinks into /private, so the
// same directory has two absolute spellings and which one appears depends on who resolved it.
const privateDirPrefix = "/private"

// browserExecutableMarkers are the substrings that identify a Chromium-family executable by name.
// They are matched case-insensitively against the process name only, never the path.
//
// The list is what a Chrome user-data-dir can actually be held open BY. It is not a security
// boundary and does not need to be exhaustive in the paranoid direction: a name it fails to admit
// costs a false "gone" only if that process is genuinely holding one of OUR managed profiles, which
// this framework launches itself.
var browserExecutableMarkers = []string{"chrome", "chromium", "brave", "edge", "thorium", "vivaldi", "opera"}

// couldHoldAProfile reports whether a process NAME could belong to something holding a Chrome
// user-data-dir.
//
// It exists to keep the liveness scan deterministic. Reading every process's command line meant an
// unrelated one caught mid-exit made absence unprovable, so the answer moved with system load and
// orphan reclaim quietly stopped working on a busy machine. Narrowing by name first means only
// browser-shaped processes can influence the verdict -- a `sleep` never gets a vote.
func couldHoldAProfile(procName string) bool {
	name := strings.ToLower(procName)
	for _, marker := range browserExecutableMarkers {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

// ProfileOwnerLiveness reports whether a live Chrome still holds profileDir.
//
// It answers from the command line of running processes rather than from the recorded PID alone.
// The OwnerRecord doc states why: PIDs are reused, so a live process bearing the recorded PID is
// not necessarily ours, but a live process whose command line names THIS profile directory is.
// ExecPath and ProfileDir were recorded at spawn for exactly this corroboration and nothing had
// ever read them.
func ProfileOwnerLiveness(profileDir string) OwnerLiveness {
	if strings.TrimSpace(profileDir) == "" {
		return OwnerUnknown
	}

	// The recorded PID first, when there is one: checking a single named process is cheaper than
	// scanning the host, and a positive answer here needs no scan at all.
	if rec, ok := ReadOwnerRecord(profileDir); ok && rec.PID > 0 && proc.IsAlive(rec.PID) {
		switch cmd, readable := proc.CommandLine(rec.PID); {
		case !readable:
			// The PID is alive but we cannot see what it is. That is precisely the case where
			// guessing is unsafe.
			return OwnerUnknown
		case CommandLineNamesProfile(cmd, profileDir):
			return OwnerLive
		}
		// The recorded PID is alive but belongs to something else -- it was reused. Our Chrome is
		// not at that number, which says nothing about whether it is running elsewhere, so fall
		// through to the host scan rather than concluding either way.
	}

	// No usable record, or a reused PID. Ask the host directly. This is what lets a legacy
	// bare-port marker still produce a real answer instead of a permanent unknown, which would
	// silently retire the reclaim path rather than fix it.
	found, complete := proc.AnyCommandLineMatches(couldHoldAProfile, func(cmd string) bool {
		return CommandLineNamesProfile(cmd, profileDir)
	})
	switch {
	case found:
		return OwnerLive
	case !complete:
		return OwnerUnknown
	default:
		return OwnerGone
	}
}
