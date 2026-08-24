package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A release's "Known gaps" section is the one part of the notes an operator reads as CURRENT fact:
// it is the answer to "what is still broken in the thing I just installed". Release Truth
// (docs/architext/data/releases/v*.json) is the reviewed record of what shipped. Nothing compared
// them, and on 2026-08-14 they disagreed inside a single commit: the same diff that split
// internal/agent/loop.go under the file-size cap and retitled issue-464 to "SHIPPED" left the notes
// telling the reader loop.go was still over the cap and KOP-215 (#464) still open.
//
// That is not a cosmetic slip. The notes are also embedded verbatim into the product knowledge pack
// (internal/productknowledge/embedded/docs/releases/, held byte-identical by its own drift test), so
// a stale gap is read back to an operator who ASKS the agent what is unresolved -- the agent is
// meant to be an unerring expert on its own state, and a closed issue presented as open sends them
// to chase a phantom. The notes' issue references are the join key; this test enforces it.
//
// The set of statuses that count as CLOSED is parsed from scripts/release_gates.py rather than
// re-declared here, because that set is already pinned to release.yml by TestReleaseGateClosedVocabulary.
// A third hand-written copy is exactly how the first two came to be wrong about the data.
func TestReleaseNotesKnownGapsAreNotAlreadyClosed(t *testing.T) {
	closed := closedStatusVocabulary(t)

	notes, err := filepath.Glob("docs/releases/v*-release-notes.md")
	if err != nil || len(notes) == 0 {
		t.Fatalf("found no release-notes files to check (%v): this test would pass vacuously", err)
	}

	sectionRe := regexp.MustCompile(`(?s)\n## Known gaps\n(.*?)(?:\n## |$)`)
	issueRe := regexp.MustCompile(`#(\d+)\b`)
	versionRe := regexp.MustCompile(`v(\d+)\.(\d+)\.(\d+)-release-notes\.md$`)

	checked := 0
	for _, path := range notes {
		v := versionRe.FindStringSubmatch(filepath.Base(path))
		if v == nil {
			t.Errorf("%s does not name a version this test can resolve to a Release Truth file", path)
			continue
		}
		truthPath := fmt.Sprintf("docs/architext/data/releases/v%s-%s-%s.json", v[1], v[2], v[3])
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		section := sectionRe.FindSubmatch(body)
		if section == nil {
			// Releases before the section existed have nothing to reconcile.
			continue
		}
		raw, err := os.ReadFile(truthPath)
		if err != nil {
			// A notes file with gaps and no Release Truth record cannot be reconciled at all.
			t.Errorf("%s lists known gaps but %s does not exist, so nothing checks whether those "+
				"gaps are still open: %v", path, truthPath, err)
			continue
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse %s: %v", truthPath, err)
		}
		items := releaseTruthItems(doc)
		if len(items) == 0 {
			t.Fatalf("%s yielded no scope items: the schema moved and this test now checks nothing, "+
				"which is worse than no test", truthPath)
		}
		checked++

		// A gaps section that yields no issue reference reconciles nothing, and the loop below
		// would run zero times and report success. That is the third way this gate can pass
		// vacuously, alongside the two already guarded above, and it is the one a change to the
		// citation FORMAT would trigger: issue references were rewritten to carry their tracker
		// id on 2026-08-24, and had that rewrite dropped the "#nnn" the join key is parsed from,
		// this test would have gone quiet rather than red.
		refs := issueRe.FindAllSubmatch(section[1], -1)
		if len(refs) == 0 {
			t.Errorf("%s has a `## Known gaps` section that cites no issue in the form #nnn, so "+
				"nothing in it can be reconciled against %s. Either the gaps carry no issue "+
				"reference, or the citation format changed and this gate silently stopped "+
				"checking.", path, truthPath)
			continue
		}

		for _, m := range refs {
			issue := string(m[1])
			for _, it := range items {
				if !truthItemCitesIssue(it, issue) || !closed[strings.ToLower(it.status)] {
					continue
				}
				t.Errorf("%s lists #%s as a known gap, but Release Truth records %s (%s) with "+
					"status %q. One of the two is lying to the reader: close the gap in the notes "+
					"if the work shipped, or reopen the item / point the note at the part that "+
					"remains.", path, issue, it.id, truthPath, it.status)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no release-notes file had a `## Known gaps` section reconcilable against Release " +
			"Truth: the section was renamed and this gate now checks nothing")
	}
}

// truthItem is one Release Truth scope entry, flattened out of whatever list holds it.
type truthItem struct {
	id     string
	title  string
	status string
}

// truthItemCitesIssue reports whether this entry is the record for GitHub issue n. Release Truth
// names an issue two ways by convention -- an `issue-<n>-...` id, and a `(#<n>)` suffix on the
// title -- and both are matched so a rename of either does not silently unhook the check.
func truthItemCitesIssue(it truthItem, n string) bool {
	if it.id == "issue-"+n || strings.HasPrefix(it.id, "issue-"+n+"-") {
		return true
	}
	return regexp.MustCompile(`#` + n + `\b`).MatchString(it.title)
}

// releaseTruthItems walks the whole document rather than naming blockers/scope/bugFixes/features,
// so a new list added to the schema is covered on the day it appears instead of silently falling
// out of the gate.
func releaseTruthItems(node any) []truthItem {
	var out []truthItem
	switch v := node.(type) {
	case map[string]any:
		id, _ := v["id"].(string)
		status, _ := v["status"].(string)
		title, _ := v["title"].(string)
		if id != "" && status != "" {
			out = append(out, truthItem{id: id, title: title, status: status})
		}
		for _, child := range v {
			out = append(out, releaseTruthItems(child)...)
		}
	case []any:
		for _, child := range v {
			out = append(out, releaseTruthItems(child)...)
		}
	}
	return out
}

// closedStatusVocabulary reads the CLOSED set out of the gate registry, the same way
// TestReleaseGateClosedVocabulary does, so "closed" means one thing across every gate.
func closedStatusVocabulary(t *testing.T) map[string]bool {
	t.Helper()
	py, err := os.ReadFile("scripts/release_gates.py")
	if err != nil {
		t.Fatalf("read release_gates.py: %v", err)
	}
	m := regexp.MustCompile(`CLOSED = \{([^}]*)\}`).FindSubmatch(py)
	if m == nil {
		t.Fatal("could not find CLOSED in release_gates.py: the registry was restructured and this " +
			"test now checks nothing, which is worse than no test")
	}
	closed := map[string]bool{}
	for _, q := range regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(string(m[1]), -1) {
		closed[q[1]] = true
	}
	if len(closed) == 0 {
		t.Fatal("parsed an empty closed-status vocabulary: the gate would pass vacuously")
	}
	return closed
}
