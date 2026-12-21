package mechanic

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// knownCoverageGapCount is the RATCHET. The mechanic must be all-seeing over the framework's
// health, and it is not yet, so this records exactly how far short it falls. The number may go
// DOWN when a gap is closed. It may not go up: a new subsystem shipping unwatched is the failure
// this whole registry exists to prevent, and letting the number drift upward would turn an honest
// backlog into a rubber stamp.
//
// Lowering it is the work. Raising it requires a deliberate edit and an operator conversation.
const knownCoverageGapCount = 0

// internalPackages enumerates the real subsystems under internal/ from the filesystem, so the
// registry is checked against REALITY rather than against a list someone remembered to update.
func internalPackages(t *testing.T) []string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
	entries, err := os.ReadDir(filepath.Join(dir, "internal"))
	if err != nil {
		t.Fatal(err)
	}
	var pkgs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			pkgs = append(pkgs, e.Name())
		}
	}
	sort.Strings(pkgs)
	return pkgs
}

// Every subsystem must be classified. An UNCLASSIFIED package is the failure this registry exists
// to catch: it is indistinguishable from a covered one at a glance, so a new subsystem can ship
// unwatched purely by nobody thinking about it. Being honestly recorded as a GAP passes; being
// silently absent does not.
func TestMechanicCoverage_EverySubsystemIsClassified(t *testing.T) {
	var unclassified []string
	for _, pkg := range internalPackages(t) {
		if _, ok := subsystemCoverage[pkg]; !ok {
			unclassified = append(unclassified, pkg)
		}
	}
	if len(unclassified) > 0 {
		t.Errorf("these internal/ subsystems are unclassified in subsystemCoverage:\n  %s\n\n"+
			"The mechanic must be able to see the whole framework, so every subsystem owes it either a\n"+
			"domain, an owner that watches its state, a stateless exemption, or an HONEST recorded gap\n"+
			"naming what can drift. An unclassified subsystem looks exactly like a covered one.",
			strings.Join(unclassified, ", "))
	}
}

// The registry must describe the CURRENT tree. A stale entry for a deleted package inflates the
// apparent coverage and, worse, can hide a gap: a package renamed rather than removed shows up as
// unclassified above while its old entry still claims to cover something.
func TestMechanicCoverage_NoStaleEntries(t *testing.T) {
	resolved := make(map[string]bool)
	for _, pkg := range internalPackages(t) {
		resolved[pkg] = true
	}
	var stale []string
	for name := range subsystemCoverage {
		if !resolved[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("subsystemCoverage names packages that no longer exist: %s", strings.Join(stale, ", "))
	}
}

// A gap entry must NAME what can drift. "Not covered" is a shrug; "a Chrome process outliving the
// daemon that launched it, still holding its profile and its CDP port" is a work item someone can
// pick up. The difference decides whether the backlog ever drains.
func TestMechanicCoverage_EveryGapNamesWhatCanDrift(t *testing.T) {
	// A LENGTH FLOOR IS NOT A STANDARD (KOP-114 (#348)). The previous version required 30 characters, which
	// "needs a domain eventually, tracked" satisfies while saying nothing. A reason exists so the
	// next reader can tell whether a gap is real and what closing it means; filler passes that bar
	// only because the bar measures the wrong thing.
	//
	// The requirement now is CONCRETENESS: name the thing that drifts. A gap reason must contain at
	// least one noun from the vocabulary of recorded state -- a row, a table, a queue, a process, an
	// artifact, a grant, a connection. That is checkable, it is what makes a gap actionable, and it
	// cannot be met by padding.
	// STEMS, not whole words: "entries" does not contain "entry", and the first version of this
	// check reported a perfectly concrete reason because of it.
	concrete := []string{
		"row", "table", "queue", "backlog", "process", "artifact", "file", "dir",
		"grant", "token", "connect", "session", "entr", "record", "profile",
		"receipt", "adapter", "server", "task", "bind", "port", "mailbox",
		"chat", "credential", "handle", "capture", "job", "schedul",
	}
	for name, reason := range CoverageGaps() {
		trimmed := strings.TrimSpace(reason)
		if len(trimmed) < 30 {
			t.Errorf("gap %q has no usable reason (%q): name WHAT can drift, or the entry is a shrug rather than queued work", name, reason)
			continue
		}
		lower := strings.ToLower(trimmed)
		named := false
		for _, noun := range concrete {
			if strings.Contains(lower, noun) {
				named = true
				break
			}
		}
		if !named {
			t.Errorf("gap %q describes no concrete drifting thing (%q).\n\n"+
				"Name what actually accumulates or goes stale -- the rows, the artifacts, the connection, the\n"+
				"grant. A reason that only asserts a gap exists cannot be acted on, and a length floor lets\n"+
				"filler through: that is what this check replaced.",
				name, reason)
		}
	}
}

// A covered entry must name its domain, and that domain must actually exist. A classification
// pointing at a domain nobody wrote is worse than an honest gap: it reads as coverage.
func TestMechanicCoverage_ClaimedDomainsAreReal(t *testing.T) {
	resolved := map[string]bool{}
	for _, d := range ReportableDomains() {
		resolved[d] = true
	}
	resolved[DomainDatabase] = true // auto-apply, excluded from ReportableDomains by design
	for name, e := range subsystemCoverage {
		if e.class != coverageDomain {
			continue
		}
		if e.domain == "" {
			t.Errorf("%q claims domain coverage but names no domain", name)
			continue
		}
		if !resolved[e.domain] {
			t.Errorf("%q claims coverage by domain %q, which does not exist", name, e.domain)
		}
	}
}

// THE RATCHET. Coverage may improve; it may not regress. A new subsystem shipping unwatched, or a
// covered one being downgraded to a gap, must force a deliberate edit here rather than sliding
// through review as one more line in a diff.
func TestMechanicCoverage_GapCountDoesNotGrow(t *testing.T) {
	gaps := CoverageGaps()
	if len(gaps) > knownCoverageGapCount {
		var names []string
		for n := range gaps {
			names = append(names, n)
		}
		sort.Strings(names)
		t.Errorf("mechanic coverage REGRESSED: %d gaps, ratchet allows %d.\n  %s\n\n"+
			"Close the new gap with a domain, or justify raising knownCoverageGapCount deliberately.",
			len(gaps), knownCoverageGapCount, strings.Join(names, ", "))
	}
	if len(gaps) < knownCoverageGapCount {
		t.Errorf("coverage IMPROVED to %d gaps (ratchet says %d): lower knownCoverageGapCount to %d so the gain is locked in and cannot silently regress",
			len(gaps), knownCoverageGapCount, len(gaps))
	}
}
